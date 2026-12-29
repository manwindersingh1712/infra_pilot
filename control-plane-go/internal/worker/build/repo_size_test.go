package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/testutil"
)

// cloneRunner simulates a clone that runs setup in the new repo dir and
// records whether any docker command ran.
func cloneRunner(setup func(repo string)) *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Name == "git" && gitSub(c.Args) == "clone" {
			dir := c.Args[len(c.Args)-1]
			_ = os.MkdirAll(dir, 0o750)
			setup(dir)
		}
		return "", nil
	}}
}

func ranDocker(r *testutil.FakeRunner) bool {
	for _, c := range r.Commands() {
		if strings.HasPrefix(c, "docker ") {
			return true
		}
	}
	return false
}

func sizeSpec(t *testing.T) Spec {
	return Spec{RepoURL: "https://example.com/r.git", Branch: "main", CommitSha: "main",
		ImageTag: "img:main", WorkDir: filepath.Join(t.TempDir(), "w"), ServiceType: "docker"}
}

// guardTypes cover both BuildAndPush branches: the legacy generated
// Dockerfile (nodejs, its own checkRepoTree) and Detect (docker, app), whose
// walk runs inside Detect (STAFF-7).
var guardTypes = []string{"nodejs", "docker", "app"}

// FS-2: a checkout over MAX_REPO_BYTES fails the build before buildx runs.
func TestBuildAndPushRejectsOversizedRepo(t *testing.T) {
	for _, typ := range guardTypes {
		r := cloneRunner(func(repo string) {
			_ = os.WriteFile(filepath.Join(repo, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
			_ = os.MkdirAll(filepath.Join(repo, "a", "b"), 0o750)
			_ = os.WriteFile(filepath.Join(repo, "a", "b", "blob"), make([]byte, 100), 0o600)
		})
		b := newBuilder(r)
		b.MaxRepoBytes = 64
		s := sizeSpec(t)
		s.ServiceType = typ
		err := pushErr(b, context.Background(), s)
		var tooLarge *RepoTooLargeError
		if !errors.As(err, &tooLarge) || err.Error() != "repository checkout is larger than 64 bytes" {
			t.Fatalf("%s: err = %v", typ, err)
		}
		if ranDocker(r) {
			t.Fatalf("%s: docker ran for an oversized repo:\n%s", typ, strings.Join(r.Commands(), "\n"))
		}
		if _, err := os.Stat(s.WorkDir); !os.IsNotExist(err) {
			t.Fatalf("%s: work dir should be removed", typ)
		}
	}
}

// Symlinks are attacker-controlled: one pointing at a large directory inside
// the checkout must be neither followed nor counted twice.
func TestRepoSizeDoesNotFollowSymlinks(t *testing.T) {
	r := cloneRunner(func(repo string) {
		_ = os.WriteFile(filepath.Join(repo, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
		_ = os.MkdirAll(filepath.Join(repo, "big"), 0o750)
		_ = os.WriteFile(filepath.Join(repo, "big", "blob"), make([]byte, 600), 0o600)
		_ = os.Symlink("big/blob", filepath.Join(repo, "link-file"))
		_ = os.Symlink("big", filepath.Join(repo, "link-dir"))
	})
	b := newBuilder(r)
	b.MaxRepoBytes = 1024
	if err := pushErr(b, context.Background(), sizeSpec(t)); err != nil {
		t.Fatalf("symlinked content must not count: %v", err)
	}
	if !ranDocker(r) {
		t.Fatal("build should have run")
	}
}

// CTO-7: Railpack reads repo files with a plain os.ReadFile on the worker
// host, so a symlink out of the checkout (absolute, or lexically escaping)
// fails the build before any docker or railpack command, for every builder.
func TestBuildAndPushRefusesEscapingSymlinks(t *testing.T) {
	outside := t.TempDir()
	layouts := [][][2]string{ // {target, name} links
		{{filepath.Join(outside, "huge"), "link"}},
		{{outside, "link"}},
		{{"../../etc/passwd", "link"}},
		{{"/etc/hostname", "link"}},
		// SEC-1/VER-1: lexically inside, really outside.
		{{".", "s"}, {"s/s/../../victim/.nvmrc", ".nvmrc"}},
		{{"../../..", "a/b/c/s"}, {"a/b/c/s/../outside", "Procfile"}},
	}
	for _, typ := range guardTypes {
		for _, links := range layouts {
			r := cloneRunner(func(repo string) {
				_ = os.WriteFile(filepath.Join(repo, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
				for _, l := range links {
					_ = os.MkdirAll(filepath.Dir(filepath.Join(repo, l[1])), 0o750)
					_ = os.Symlink(l[0], filepath.Join(repo, l[1]))
				}
			})
			s := sizeSpec(t)
			s.ServiceType = typ
			err := pushErr(newBuilder(r), context.Background(), s)
			if !errors.Is(err, ErrSymlinkEscape) || !errors.Is(err, gitsrc.ErrInvalid) {
				t.Fatalf("%s %q: err = %v", typ, links, err)
			}
			for _, l := range links {
				if strings.Contains(err.Error(), l[0]) {
					t.Fatalf("error names the target: %v", err)
				}
			}
			if ranDocker(r) {
				t.Fatalf("%s: docker ran:\n%s", typ, strings.Join(r.Commands(), "\n"))
			}
		}
	}
}

func TestEscapesRepo(t *testing.T) {
	for _, tc := range []struct {
		link, target string
		escapes      bool
	}{
		{"a", "b", false},
		{"a", "./b/../c", false},
		{"d/a", "../b", false},
		{"d/e/a", "../../b", false},
		{"a", "..", true},
		{"a", "../x", true},
		{"d/a", "../../x", true},
		{"d/a", "../d/../../x", true},
		{"a", "/etc/passwd", true},
		{"a", "/", true},
		{"a", `\\server\share`, true},
		{"a", "", false},
	} {
		if got := escapesRepo(tc.link, tc.target); got != tc.escapes {
			t.Errorf("%s -> %s: escapes = %v", tc.link, tc.target, got)
		}
	}
}

func TestCheckRepoSizeBoundary(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "d"), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"x", "d/y"} {
		if err := os.WriteFile(filepath.Join(repo, f), make([]byte, 50), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkRepoTree(repo, 100); err != nil {
		t.Fatalf("exactly at the cap must pass: %v", err)
	}
	if err := checkRepoTree(repo, 99); err == nil {
		t.Fatal("one byte over the cap must fail")
	}
}

func TestRepoTooLargeMessageAndDefault(t *testing.T) {
	if got := (&RepoTooLargeError{Limit: 500 << 20}).Error(); got != "repository checkout is larger than 500 MiB" {
		t.Fatalf("message = %q", got)
	}
	if (Builder{}).maxRepoBytes() != 500<<20 || DefaultMaxRepoBytes != 500<<20 {
		t.Fatal("default cap is 500 MiB")
	}
}
