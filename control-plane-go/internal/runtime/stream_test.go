package runtime

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuf is a concurrency-safe bytes.Buffer for RunStream's out.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// STAFF-12: the exit code and the stderr tail are structured, found with
// errors.As, and the message keeps its "<name> <sub>: <cause>: <tail>" shape.
func TestExecRunnerErrorIsExitError(t *testing.T) {
	_, err := ExecRunner{}.Run(context.Background(), "", "sh", "-c", "echo boom >&2; exit 3")
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err %v (%T) is not an *ExitError", err, err)
	}
	if ee.Code != 3 || ee.Stderr != "boom" || ee.ExitCode() != 3 {
		t.Fatalf("ExitError = %+v", ee)
	}
	if err.Error() != "sh : exit status 3: boom" {
		t.Fatalf("message = %q", err.Error())
	}
}

// A command that never started has Code -1.
func TestExecRunnerStartFailureExitCode(t *testing.T) {
	_, err := ExecRunner{}.Run(context.Background(), "", "/nonexistent/cp-no-such-binary")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != -1 {
		t.Fatalf("err = %v", err)
	}
}

// A cancelled command still matches context.Canceled through ExitError.
func TestExitErrorKeepsContextCause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ExecRunner{}.Run(ctx, "", "sleep", "5")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// RunStream sends stdout and stderr to out as they come, keeps the stderr
// tail for the error, and has Run's error shape.
func TestExecRunnerRunStream(t *testing.T) {
	var out lockedBuf
	err := ExecRunner{}.RunStream(context.Background(), "", nil, &out, "sh", "-c", "echo one; echo two >&2; exit 4")
	if !strings.Contains(out.String(), "one\n") || !strings.Contains(out.String(), "two\n") {
		t.Fatalf("out = %q", out.String())
	}
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 4 || ee.Stderr != "two" {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "sh : exit status 4: two" {
		t.Fatalf("message = %q", err.Error())
	}
}

// SEC-2 (Task 6): RunStream gives a non-git command the base env plus the
// given variables, and nothing else of the worker's env.
func TestExecRunnerRunStreamUsesBaseEnv(t *testing.T) {
	setWorkerEnv(t)
	var out lockedBuf
	if err := (ExecRunner{}).RunStream(context.Background(), "", map[string]string{"CP_BUILD_SECRET_0": "s3ntinel-VALUE-9f"}, &out, "env"); err != nil {
		t.Fatal(err)
	}
	checkChildEnv(t, out.String())
	if !strings.Contains(out.String(), "CP_BUILD_SECRET_0=s3ntinel-VALUE-9f") {
		t.Fatalf("child lacks the given var:\n%s", out.String())
	}
}

// git streams with its own allow-listed env and takes no extra variables;
// a bad variable name is refused without echoing the value.
func TestExecRunnerRunStreamRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd string
		env map[string]string
	}{
		"git with env": {"git", map[string]string{"X": "s3ntinel-VALUE-9f"}},
		"empty key":    {"env", map[string]string{"": "s3ntinel-VALUE-9f"}},
		"key with =":   {"env", map[string]string{"A=B": "s3ntinel-VALUE-9f"}},
	} {
		t.Run(name, func(t *testing.T) {
			var out lockedBuf
			err := ExecRunner{}.RunStream(context.Background(), "", tc.env, &out, tc.cmd, "--version")
			if err == nil || strings.Contains(err.Error(), "s3ntinel") || out.String() != "" {
				t.Fatalf("err = %v out = %q", err, out.String())
			}
		})
	}
}

// git without variables streams with gitEnv: no askpass, no HOME of the worker.
func TestExecRunnerRunStreamGitEnv(t *testing.T) {
	t.Setenv("GIT_ASKPASS", "/cp-test/askpass")
	var out lockedBuf
	if err := (ExecRunner{}).RunStream(context.Background(), "", nil, &out, "git", "--version"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "git version") {
		t.Fatalf("out = %q", out.String())
	}
}

func TestExecRunnerImplementsStreamRunner(t *testing.T) {
	var _ StreamRunner = ExecRunner{}
}

// failWriter fails every write.
type failWriter struct{ n int }

func (f *failWriter) Write(p []byte) (int, error) { f.n++; return 0, errors.New("sink down") }

// Task 7 STAFF-7: a failing out does not stop the command; the result is the
// command's own.
func TestExecRunnerRunStreamFailingOut(t *testing.T) {
	w := &failWriter{}
	err := ExecRunner{}.RunStream(context.Background(), "", nil, w, "sh", "-c", "echo a; echo b; exit 0")
	if err != nil || w.n == 0 {
		t.Fatalf("err = %v writes = %d", err, w.n)
	}
	err = ExecRunner{}.RunStream(context.Background(), "", nil, w, "sh", "-c", "echo boom >&2; exit 5")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 5 || ee.Stderr != "boom" {
		t.Fatalf("err = %v", err)
	}
}

// STAFF-7: RunStream applies WaitDelay when a grandchild keeps the pipes open.
func TestExecRunnerRunStreamCancelDoesNotHang(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for WaitDelay")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	var out lockedBuf
	err := ExecRunner{}.RunStream(ctx, "", nil, &out, "sh", "-c", "sleep 30 & exec sleep 30")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > waitDelay+5*time.Second {
		t.Fatalf("RunStream took %v; WaitDelay is not applied", elapsed)
	}
}
