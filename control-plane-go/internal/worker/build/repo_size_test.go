package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// FS-2: a checkout over MAX_REPO_BYTES fails the build before buildx runs.
func TestBuildAndPushRejectsOversizedRepo(t *testing.T) {
	r := cloneRunner(func(repo string) {
		_ = os.WriteFile(filepath.Join(repo, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
		_ = os.MkdirAll(filepath.Join(repo, "a", "b"), 0o750)
		_ = os.WriteFile(filepath.Join(repo, "a", "b", "blob"), make([]byte, 100), 0o600)
	})
	b := newBuilder(r)
	b.MaxRepoBytes = 64
	s := sizeSpec(t)
	err := b.BuildAndPush(context.Background(), s)
	var tooLarge *RepoTooLargeError
	if !errors.As(err, &tooLarge) || err.Error() != "repository checkout is larger than 64 bytes" {
		t.Fatalf("err = %v", err)
	}
	if ranDocker(r) {
		t.Fatalf("docker ran for an oversized repo:\n%s", strings.Join(r.Commands(), "\n"))
	}
	if _, err := os.Stat(s.WorkDir); !os.IsNotExist(err) {
		t.Fatal("work dir should be removed")
	}
}

// Symlinks are attacker-controlled: one pointing at a large file or directory
// outside the checkout must be neither followed nor counted.
func TestRepoSizeDoesNotFollowSymlinks(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "huge"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	r := cloneRunner(func(repo string) {
		_ = os.WriteFile(filepath.Join(repo, "Dockerfile"), []byte("FROM scratch\n"), 0o600)
		_ = os.Symlink(filepath.Join(outside, "huge"), filepath.Join(repo, "link-file"))
		_ = os.Symlink(outside, filepath.Join(repo, "link-dir"))
	})
	b := newBuilder(r)
	b.MaxRepoBytes = 1024
	if err := b.BuildAndPush(context.Background(), sizeSpec(t)); err != nil {
		t.Fatalf("symlinked content must not count: %v", err)
	}
	if !ranDocker(r) {
		t.Fatal("build should have run")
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
	if err := checkRepoSize(repo, 100); err != nil {
		t.Fatalf("exactly at the cap must pass: %v", err)
	}
	if err := checkRepoSize(repo, 99); err == nil {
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
