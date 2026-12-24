package runtime

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecRunnerReturnsStdout(t *testing.T) {
	out, err := ExecRunner{}.Run(context.Background(), "", "sh", "-c", "echo hello")
	if err != nil || out != "hello\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestExecRunnerErrorIncludesStderr(t *testing.T) {
	_, err := ExecRunner{}.Run(context.Background(), "", "sh", "-c", "echo boom >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("err = %v", err)
	}
}

func TestExecRunnerUsesDir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := ExecRunner{}.Run(context.Background(), dir, "pwd")
	if err != nil || strings.TrimSpace(out) != dir {
		t.Fatalf("out=%q err=%v want %s", out, err, dir)
	}
}

// STAFF-2 / SEC-4 (T16): a cancelled command reports ctx.Err(), and a
// grandchild that keeps stdout open cannot hold Run past WaitDelay.
func TestExecRunnerCancelWrapsContextErrorAndDoesNotHang(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for WaitDelay")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	// The background sleep inherits stdout and survives the kill of sh.
	_, err := ExecRunner{}.Run(ctx, "", "sh", "-c", "sleep 30 & exec sleep 30")
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want it to wrap context.DeadlineExceeded", err)
	}
	if elapsed > waitDelay+5*time.Second {
		t.Fatalf("Run took %v; WaitDelay is not applied", elapsed)
	}
}

// SEC-1 (T16): a command that floods stdout/stderr cannot grow the worker's
// memory without bound, and the cap itself is not an error.
func TestExecRunnerCapsStdout(t *testing.T) {
	out, err := ExecRunner{}.Run(context.Background(), "", "head", "-c", "8388608", "/dev/zero")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(out) > maxStdout {
		t.Fatalf("stdout = %d bytes, cap %d", len(out), maxStdout)
	}
	if !strings.HasSuffix(out, truncatedNote) {
		t.Fatal("truncated stdout must end with the truncation note")
	}
}

func TestExecRunnerKeepsStderrTail(t *testing.T) {
	_, err := ExecRunner{}.Run(context.Background(), "", "sh", "-c", "head -c 8388608 /dev/zero >&2; echo LAST >&2; exit 1")
	if err == nil || !strings.Contains(err.Error(), "LAST") || len(err.Error()) > 2300 {
		t.Fatalf("err len %d: want the stderr tail containing LAST", len(err.Error()))
	}
}

func TestCappedWriters(t *testing.T) {
	h := &headBuffer{max: 10}
	for _, p := range []string{"abcdef", "ghijkl", "mn"} {
		if n, err := h.Write([]byte(p)); n != len(p) || err != nil {
			t.Fatalf("head write n=%d err=%v", n, err)
		}
	}
	if h.String() != "abcdefghij" || !h.truncated {
		t.Fatalf("head = %q truncated=%v", h.String(), h.truncated)
	}
	tb := &tailBuffer{max: 5}
	for _, p := range []string{"abc", "defghij", "kl"} {
		if n, err := tb.Write([]byte(p)); n != len(p) || err != nil {
			t.Fatalf("tail write n=%d err=%v", n, err)
		}
	}
	if tb.String() != "hijkl" {
		t.Fatalf("tail = %q", tb.String())
	}
}

func TestFirstArgAndTail(t *testing.T) {
	if firstArg(nil) != "" || firstArg([]string{"build", "-t"}) != "build" {
		t.Fatal("firstArg")
	}
	git := []string{"-c", "protocol.allow=never", "-c", "credential.helper=", "clone", "--depth", "1"}
	if firstArg(git) != "clone" {
		t.Fatalf("firstArg skips -c pairs, got %q", firstArg(git))
	}
	if firstArg([]string{"-c", "a=b"}) != "" || firstArg([]string{"-c"}) != "-c" {
		t.Fatal("firstArg on dangling -c")
	}
	if tail("abcdef", 3) != "def" || tail("ab", 3) != "ab" {
		t.Fatal("tail")
	}
}

// PROD-F2: git gets an allow-listed environment. An IDE terminal's
// GIT_ASKPASS made the dev worker ask the IDE for the operator's GitHub
// credentials while cloning a tenant URL.
func TestGitEnvIsAllowListed(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin:/bin", "HOME=/Users/dev", "TMPDIR=/tmp/x", "HTTPS_PROXY=http://proxy:3128", "no_proxy=localhost",
		"GIT_ASKPASS=/Applications/Cursor.app/askpass.sh", "SSH_ASKPASS=/usr/bin/ssh-askpass", "GIT_SSH=/bin/ssh",
		"GIT_SSH_COMMAND=ssh -i key", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=store",
		"GIT_DIR=/elsewhere/.git", "GIT_WORK_TREE=/elsewhere", "XDG_CONFIG_HOME=/Users/dev/.config", "VSCODE_GIT_IPC_HANDLE=/tmp/s",
		"DATABASE_URL=postgres://secret", "GIT_TERMINAL_PROMPT=1",
	}
	got := gitEnv(parent, "/tmp/cp-git-home")
	want := []string{
		"PATH=/usr/bin:/bin", "TMPDIR=/tmp/x", "HTTPS_PROXY=http://proxy:3128", "no_proxy=localhost",
		"HOME=/tmp/cp-git-home", "XDG_CONFIG_HOME=/tmp/cp-git-home",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("gitEnv:\n%s", strings.Join(got, "\n"))
	}
}

// End to end: the git process ExecRunner starts does not see the askpass
// variables or the operator's HOME, even when this process has them.
func TestExecRunnerGitDoesNotInheritAskPass(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_ASKPASS", "/evil/askpass")
	t.Setenv("SSH_ASKPASS", "/evil/ssh-askpass")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("HOME", "/operator/home")
	// An alias starting with ! prints the environment git runs with.
	out, err := ExecRunner{}.Run(context.Background(), "", "git", "-c", "alias.showenv=!env", "showenv")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=", "HOME=/operator/home"} {
		if strings.Contains(out, bad) {
			t.Fatalf("git saw %s:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "GIT_TERMINAL_PROMPT=0") || !strings.Contains(out, "GIT_CONFIG_GLOBAL=/dev/null") {
		t.Fatalf("git env missing the safe settings:\n%s", out)
	}
}

// Other commands (docker needs DOCKER_HOST, DOCKER_CONFIG) still inherit.
func TestExecRunnerNonGitInheritsEnv(t *testing.T) {
	t.Setenv("CP_EXEC_TEST_MARKER", "kept")
	out, err := ExecRunner{}.Run(context.Background(), "", "env")
	if err != nil || !strings.Contains(out, "CP_EXEC_TEST_MARKER=kept") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}
