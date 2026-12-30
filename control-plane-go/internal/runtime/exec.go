// Package runtime runs external commands (git, docker) and manages
// containers, networks, volumes, nginx routes and container log streaming.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// waitDelay bounds how long Run waits for stdout/stderr to close after the
// process exits or is killed (a grandchild can keep the pipes open).
const waitDelay = 5 * time.Second

// Runner executes a command and returns its stdout. Tests use testutil.FakeRunner.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) (string, error)
}

// EnvRunner is a Runner that can also add variables to a command's
// environment. Values travel only in the environment, never in the argv.
type EnvRunner interface {
	Runner
	RunEnv(ctx context.Context, dir string, env map[string]string, name string, args ...string) (string, error)
}

// ExecRunner runs commands without a shell. git gets an allow-listed
// environment (gitEnv); every other command gets the allow-listed base env
// (baseEnv), plus RunEnv's variables. Nothing else from the worker's
// environment (DATABASE_URL, ENV_ENCRYPTION_KEY, JWT_SECRET,
// RAILPACK_GITHUB_TOKEN, ...) reaches an exec'd command (CTO-2).
type ExecRunner struct{}

// basePassEnv are the parent variables every non-git command may see: what
// it needs to find programs, temp space, locale, a proxy, CA certificates and
// HOME, plus the operator's Docker client settings (buildx keeps the
// cp-builder instance under the docker config dir, $HOME/.docker by default).
var basePassEnv = []string{
	"PATH", "TMPDIR", "LANG", "LC_ALL", "HOME",
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "BUILDX_CONFIG",
}

// baseEnv keeps the parent entries named in basePassEnv, in parent order.
func baseEnv(parent []string) []string {
	return passEnv(parent, basePassEnv)
}

// passEnv keeps the parent entries whose name is in allowed.
func passEnv(parent, allowed []string) []string {
	var env []string
	for _, kv := range parent {
		k, _, ok := strings.Cut(kv, "=")
		if ok && slices.Contains(allowed, k) {
			env = append(env, kv)
		}
	}
	return env
}

// gitPassEnv are the parent variables git may see: what it needs to find
// programs, temp space and CA certificates. No proxy variable (Task 6a
// SEC-2/STAFF-1): through a proxy the proxy resolves the repo host and the
// http.curloptResolve pin no longer applies. Proxied egress, if ever needed,
// belongs to a filtering proxy that refuses private ranges itself (FS-6
// egress firewall). Everything else, notably
// GIT_ASKPASS, SSH_ASKPASS, GIT_SSH*, GIT_CONFIG_*, GIT_DIR, GIT_WORK_TREE,
// HOME and the IDE's VSCODE_* hooks, is dropped (PROD-F2).
var gitPassEnv = []string{
	"PATH", "TMPDIR", "LANG", "LC_ALL",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
}

// gitEnv builds git's environment from the parent's. HOME and XDG_CONFIG_HOME
// point at home, an empty private directory, so neither the operator's git
// config nor ~/.netrc (read by git's libcurl) can supply credentials. System
// and global config are off and git never prompts.
func gitEnv(parent []string, home string) []string {
	return append(passEnv(parent, gitPassEnv), "HOME="+home, "XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
}

// gitHome is created once per process: an empty 0700 directory.
var gitHome = sync.OnceValues(func() (string, error) { return os.MkdirTemp("", "cp-git-home-") })

func (ExecRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if name == "git" {
		home, err := gitHome()
		if err != nil {
			return "", fmt.Errorf("git: create empty HOME: %w", err)
		}
		cmd.Env = gitEnv(os.Environ(), home)
	} else {
		cmd.Env = baseEnv(os.Environ())
	}
	return run(ctx, cmd, name, args)
}

// errRunEnvGit: git keeps its own allow-listed env (PROD-F2).
var errRunEnvGit = errors.New("RunEnv: git must use Run")

// RunEnv runs a non-git command with the base env plus env (sorted by name;
// a name in env replaces the base value). Errors name a refused variable,
// never a value.
func (ExecRunner) RunEnv(ctx context.Context, dir string, env map[string]string, name string, args ...string) (string, error) {
	if name == "git" {
		return "", errRunEnvGit
	}
	extra := make([]string, 0, len(env))
	for _, k := range sortedKeys(env) {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			return "", fmt.Errorf("RunEnv: invalid variable name %q", k)
		}
		extra = append(extra, k+"="+env[k])
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// os/exec keeps the last entry of a duplicated name, so env wins.
	cmd.Env = append(baseEnv(os.Environ()), extra...)
	return run(ctx, cmd, name, args)
}

// run is Run's and RunEnv's shared tail: bounded buffers, WaitDelay and the
// error shape "<name> <subcommand>: <cause>: <stderr tail>".
func run(ctx context.Context, cmd *exec.Cmd, name string, args []string) (string, error) {
	cmd.WaitDelay = waitDelay
	// SEC-1: bounded buffers, so a flood of output (a tenant build) cannot OOM the worker.
	stdout := &headBuffer{max: maxStdout}
	stderr := &tailBuffer{max: maxStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			// Callers (Temporal activities) need errors.Is(err, context.Canceled).
			err = fmt.Errorf("%w (%w)", ctxErr, err)
		}
		return stdout.result(), fmt.Errorf("%s %s: %w: %s",
			name, firstArg(args), err, tail(strings.TrimSpace(stderr.String()), 2000))
	}
	return stdout.result(), nil
}

// firstArg names the subcommand in errors without echoing every argument
// (arguments can contain paths and other details we don't want in logs).
// Leading "-c k=v" pairs (git config) are skipped.
func firstArg(args []string) string {
	i := 0
	for i+1 < len(args) && args[i] == "-c" { // git -c k=v pairs
		i += 2
	}
	if i < len(args) {
		return args[i]
	}
	if len(args) == 1 {
		return args[0]
	}
	return ""
}

// stderrCutNote replaces the dropped start of a stderr tail.
const stderrCutNote = "[stderr truncated]"

// tail keeps the last n bytes of s. When it cuts, the first kept line is
// incomplete and is dropped as well (Plan 4 Task 6 SEC-R2-1): a value printed
// across the cut would otherwise leave a suffix no scrubber form matches.
// With no newline in the window, only the note is left.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	w := s[len(s)-n:]
	i := strings.IndexByte(w, '\n')
	if i < 0 {
		return stderrCutNote
	}
	return stderrCutNote + "\n" + w[i+1:]
}

const (
	maxStdout = 1 << 20  // keep the first 1 MiB of stdout
	maxStderr = 64 << 10 // keep the last 64 KiB of stderr
)

// truncatedNote ends stdout that was cut at maxStdout.
const truncatedNote = "\n[output truncated]\n"

// headBuffer keeps the first max bytes written and drops the rest. Write
// never fails, so the command is not killed by a short write.
type headBuffer struct {
	buf       []byte
	max       int
	truncated bool
}

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := h.max - len(h.buf); room > 0 {
		h.buf = append(h.buf, p[:min(room, len(p))]...)
		if len(p) > room {
			h.truncated = true
		}
	} else if len(p) > 0 {
		h.truncated = true
	}
	return len(p), nil
}

func (h *headBuffer) String() string { return string(h.buf) }

// result returns the kept output; truncated output ends with truncatedNote
// and stays within max bytes.
func (h *headBuffer) result() string {
	if !h.truncated {
		return string(h.buf)
	}
	keep := max(h.max-len(truncatedNote), 0)
	return string(h.buf[:min(keep, len(h.buf))]) + truncatedNote
}

// tailBuffer keeps the last max bytes written.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		return n, nil
	}
	if over := len(t.buf) + len(p) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	t.buf = append(t.buf, p...)
	return n, nil
}

func (t *tailBuffer) String() string { return string(t.buf) }
