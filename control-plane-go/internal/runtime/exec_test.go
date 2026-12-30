package runtime

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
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
	_, err := ExecRunner{}.Run(context.Background(), "", "sh", "-c", "head -c 8388608 /dev/zero >&2; echo >&2; echo LAST >&2; exit 1")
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
	if tail("ab", 3) != "ab" || tail("abc", 3) != "abc" {
		t.Fatal("tail")
	}
	// SEC-R2-1: a cut drops the partial first line, so a value straddling
	// the cut leaves no fragment the scrubber cannot match.
	if got := tail("line1 SECRETVALUE-123\nline2\nline3", 18); got != "[stderr truncated]\nline2\nline3" {
		t.Fatalf("tail cut = %q", got)
	}
	if got := tail("abcdef", 3); got != "[stderr truncated]" {
		t.Fatalf("tail without a newline = %q", got)
	}
}

// SEC-R2-1 end to end: a value printed across the 2000-byte cut does not
// reach the error even in part.
func TestExecRunnerStderrTailDropsPartialFirstLine(t *testing.T) {
	// 1990 bytes after the value's line, so the cut falls inside it.
	script := "printf 'x%.0s' $(seq 1 3000) >&2; printf '\\nprefix S3CRETVALUEabcdefghij0123456789\\n' >&2; " +
		"printf 'y%.0s' $(seq 1 1990) >&2; printf '\\nLAST\\n' >&2; exit 1"
	_, err := ExecRunner{}.Run(context.Background(), "", "sh", "-c", script)
	if err == nil || !strings.Contains(err.Error(), "LAST") || !strings.Contains(err.Error(), "[stderr truncated]") {
		t.Fatalf("err = %v", err)
	}
	for _, frag := range []string{"0123456789", "S3CRET", "prefix"} {
		if strings.Contains(err.Error(), frag) {
			t.Fatalf("fragment %q of the cut line left: %q", frag, err.Error()[:120])
		}
	}
}

// PROD-F2: git gets an allow-listed environment. An IDE terminal's
// GIT_ASKPASS made the dev worker ask the IDE for the operator's GitHub
// credentials while cloning a tenant URL.
func TestGitEnvIsAllowListed(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin:/bin", "HOME=/Users/dev", "TMPDIR=/tmp/x", "HTTPS_PROXY=http://proxy:3128", "no_proxy=localhost",
		// Task 6a SEC-2/STAFF-1: a proxy would resolve the repo host itself and
		// bypass the address pin, so git gets none of the proxy variables.
		"https_proxy=http://p", "HTTP_PROXY=http://p", "http_proxy=http://p", "ALL_PROXY=socks5h://p", "all_proxy=socks5h://p", "NO_PROXY=x",
		"GIT_ASKPASS=/Applications/Cursor.app/askpass.sh", "SSH_ASKPASS=/usr/bin/ssh-askpass", "GIT_SSH=/bin/ssh",
		"GIT_SSH_COMMAND=ssh -i key", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=store",
		"GIT_DIR=/elsewhere/.git", "GIT_WORK_TREE=/elsewhere", "XDG_CONFIG_HOME=/Users/dev/.config", "VSCODE_GIT_IPC_HANDLE=/tmp/s",
		"DATABASE_URL=postgres://secret", "GIT_TERMINAL_PROMPT=1",
	}
	got := gitEnv(parent, "/tmp/cp-git-home")
	want := []string{
		"PATH=/usr/bin:/bin", "TMPDIR=/tmp/x",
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

// CTO-2: every non-git command gets an allow-listed base env.
func TestBaseEnvIsAllowListed(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin:/bin", "TMPDIR=/tmp/x", "LANG=C.UTF-8", "LC_ALL=C", "HOME=/root",
		"HTTPS_PROXY=http://p:3128", "https_proxy=http://p:3128", "HTTP_PROXY=http://p", "http_proxy=http://p",
		"NO_PROXY=localhost", "no_proxy=localhost", "ALL_PROXY=socks://p", "all_proxy=socks://p",
		"SSL_CERT_FILE=/etc/ssl/c.pem", "SSL_CERT_DIR=/etc/ssl/certs",
		"DOCKER_HOST=unix:///run/d.sock", "DOCKER_CONFIG=/cfg", "DOCKER_CONTEXT=ctx", "DOCKER_CERT_PATH=/certs",
		"DOCKER_TLS_VERIFY=1", "BUILDX_CONFIG=/bx",
		"DATABASE_URL=postgres://secret", "ENV_ENCRYPTION_KEY=k", "JWT_SECRET=j", "CLICKHOUSE_PASSWORD=c",
		"RAILPACK_GITHUB_TOKEN=ghp_x", "GITHUB_TOKEN=ghp_y", "RAILPACK_VERBOSE=1", "GIT_ASKPASS=/x",
		"LD_PRELOAD=/evil.so", "BUILDKIT_HOST=tcp://x", "DOCKER_DEFAULT_PLATFORM=linux/arm64", "noequals",
	}
	got := baseEnv(parent)
	want := parent[:21]
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("baseEnv:\n%s", strings.Join(got, "\n"))
	}
}

// workerSecrets are worker variables no exec'd command may see (CTO-2).
var workerSecrets = []string{"DATABASE_URL", "ENV_ENCRYPTION_KEY", "JWT_SECRET", "CLICKHOUSE_PASSWORD", "RAILPACK_GITHUB_TOKEN"}

func setWorkerEnv(t *testing.T) {
	t.Helper()
	for _, k := range workerSecrets {
		t.Setenv(k, "worker-secret-"+k)
	}
	t.Setenv("DOCKER_CONFIG", "/cp-test/docker-config")
	t.Setenv("CP_EXEC_TEST_MARKER", "dropped")
}

func checkChildEnv(t *testing.T, out string) {
	t.Helper()
	for _, k := range append(slices.Clone(workerSecrets), "CP_EXEC_TEST_MARKER") {
		if strings.Contains(out, k+"=") {
			t.Fatalf("child saw %s:\n%s", k, out)
		}
	}
	if !strings.Contains(out, "\nPATH=") && !strings.HasPrefix(out, "PATH=") {
		t.Fatalf("child lost PATH:\n%s", out)
	}
	if !strings.Contains(out, "DOCKER_CONFIG=/cp-test/docker-config") {
		t.Fatalf("child lost DOCKER_CONFIG:\n%s", out)
	}
}

// End to end with the real ExecRunner: Run gives a non-git command only the
// base env.
func TestExecRunnerRunUsesBaseEnv(t *testing.T) {
	setWorkerEnv(t)
	out, err := ExecRunner{}.Run(context.Background(), "", "env")
	if err != nil {
		t.Fatal(err)
	}
	checkChildEnv(t, out)
}

// RunEnv adds the given variables on top of the base env, and nothing else.
func TestExecRunnerRunEnvAddsOnlyTheGivenVars(t *testing.T) {
	setWorkerEnv(t)
	out, err := ExecRunner{}.RunEnv(context.Background(), "", map[string]string{
		"CP_BUILD_SECRET_0": "s3ntinel-VALUE-9f", "GITHUB_TOKEN": "ghp_prepare",
	}, "env")
	if err != nil {
		t.Fatal(err)
	}
	checkChildEnv(t, out)
	for _, kv := range []string{"CP_BUILD_SECRET_0=s3ntinel-VALUE-9f", "GITHUB_TOKEN=ghp_prepare"} {
		if !strings.Contains(out, kv) {
			t.Fatalf("child lacks %s:\n%s", kv, out)
		}
	}
}

// A given variable wins over the base env's value of the same name.
func TestExecRunnerRunEnvOverridesBase(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", "/base")
	out, err := ExecRunner{}.RunEnv(context.Background(), "", map[string]string{"DOCKER_CONFIG": "/given"}, "env")
	if err != nil || !strings.Contains(out, "DOCKER_CONFIG=/given") || strings.Contains(out, "DOCKER_CONFIG=/base") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

// git keeps its own allow-listed env (PROD-F2): RunEnv refuses it, and a
// name that would split or smuggle an env entry is refused without echoing
// any value.
func TestExecRunnerRunEnvRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd string
		env map[string]string
	}{
		"git":        {"git", nil},
		"empty key":  {"env", map[string]string{"": "s3ntinel-VALUE-9f"}},
		"key with =": {"env", map[string]string{"A=B": "s3ntinel-VALUE-9f"}},
		"key NUL":    {"env", map[string]string{"A\x00B": "s3ntinel-VALUE-9f"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ExecRunner{}.RunEnv(context.Background(), "", tc.env, tc.cmd, "--version")
			if err == nil || strings.Contains(err.Error(), "s3ntinel") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// RunEnv errors have Run's shape: name, subcommand, cause, stderr tail.
func TestExecRunnerRunEnvErrorShape(t *testing.T) {
	_, err := ExecRunner{}.RunEnv(context.Background(), "", map[string]string{"X": "1"}, "sh", "-c", "echo boom >&2; exit 3")
	_, want := ExecRunner{}.Run(context.Background(), "", "sh", "-c", "echo boom >&2; exit 3")
	if err == nil || want == nil || err.Error() != want.Error() || !strings.Contains(err.Error(), "exit status 3: boom") {
		t.Fatalf("err = %v, Run's = %v", err, want)
	}
}

func TestExecRunnerImplementsEnvRunner(t *testing.T) {
	var _ EnvRunner = ExecRunner{}
}
