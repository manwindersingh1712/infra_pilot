package testutil

import (
	"context"
	"io"
	"maps"
	"strings"
	"sync"

	"infrapilot/internal/gitsrc"
)

// Call is one command recorded by FakeRunner. Env is what RunEnv added to the
// command's environment (nil for Run); String never prints it, so values
// (build secrets, tokens) never reach a test's command list.
type Call struct {
	Dir  string
	Name string
	Args []string
	Env  map[string]string
	// Stream is set for RunStream calls, and for RunGit calls with an out.
	Stream bool
	// GitAuth is set for RunGit calls with credentials. Their value is never
	// recorded, and Env stays nil.
	GitAuth bool
}

func (c Call) String() string { return strings.TrimSpace(c.Name + " " + strings.Join(c.Args, " ")) }

// FakeRunner records commands instead of executing them. It has Run, RunEnv,
// RunStream and RunGit; callers pick one by type assertion, so never embed it (or
// runtime.ExecRunner) in a test runner that overrides only some of them: the
// promoted methods bypass the override (Plan 4 Task 7 STAFF-3). Intercept
// through Handle (Call.Stream says which method ran) or wrap without
// embedding and forward all four.
type FakeRunner struct {
	mu    sync.Mutex
	calls []Call
	// Handle, if set, decides each call's stdout and error. Run may be called
	// from several goroutines, so Handle may be called concurrently and must
	// be safe for that.
	Handle func(c Call) (string, error)
}

func (f *FakeRunner) Run(_ context.Context, dir, name string, args ...string) (string, error) {
	return f.record(Call{Dir: dir, Name: name, Args: append([]string(nil), args...)})
}

// RunEnv records the call with a copy of env (an empty, non-nil map when env
// is empty, so a test can tell RunEnv from Run).
func (f *FakeRunner) RunEnv(_ context.Context, dir string, env map[string]string, name string, args ...string) (string, error) {
	e := maps.Clone(env)
	if e == nil {
		e = map[string]string{}
	}
	return f.record(Call{Dir: dir, Name: name, Args: append([]string(nil), args...), Env: e})
}

// RunStream records the call (Stream set; Env a copy of env, nil for nil)
// and writes Handle's stdout to out, so a test can feed a step's output.
func (f *FakeRunner) RunStream(_ context.Context, dir string, env map[string]string, out io.Writer, name string, args ...string) error {
	o, err := f.record(Call{Dir: dir, Name: name, Args: append([]string(nil), args...), Env: maps.Clone(env), Stream: true})
	if o != "" {
		_, _ = io.WriteString(out, o)
	}
	return err
}

// RunGit records a git call and whether it had credentials, and writes
// Handle's stdout to out.
func (f *FakeRunner) RunGit(_ context.Context, dir string, auth *gitsrc.GitAuth, out io.Writer, args ...string) error {
	o, err := f.record(Call{Dir: dir, Name: "git", Args: append([]string(nil), args...), Stream: out != nil, GitAuth: auth != nil})
	if o != "" && out != nil {
		_, _ = io.WriteString(out, o)
	}
	return err
}

func (f *FakeRunner) record(c Call) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	if f.Handle != nil {
		return f.Handle(c)
	}
	return "", nil
}

// Commands returns every recorded call as "name arg1 arg2".
func (f *FakeRunner) Commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.String()
	}
	return out
}

// Calls returns a copy of every recorded call, env included.
func (f *FakeRunner) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Call, len(f.calls))
	for i, c := range f.calls {
		c.Args = append([]string(nil), c.Args...)
		c.Env = maps.Clone(c.Env)
		out[i] = c
	}
	return out
}
