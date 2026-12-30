package build

import (
	"context"
	"io"

	"infrapilot/internal/runtime"
)

// fullRunner is what Builder can use: Run, RunEnv and RunStream.
type fullRunner interface {
	runtime.EnvRunner
	runtime.StreamRunner
}

// hookRunner wraps a runner WITHOUT embedding it (Task 7 STAFF-3): Builder
// picks Run, RunEnv or RunStream by type assertion, so a wrapper that embeds
// a runner and overrides only some methods is silently bypassed. Every
// method calls hook first; a hook that returns handled=true answers the
// call itself.
type hookRunner struct {
	inner fullRunner
	hook  func(ctx context.Context, name string, args []string) (handled bool, out string, err error)
}

func (h hookRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	if ok, out, err := h.hook(ctx, name, args); ok {
		return out, err
	}
	return h.inner.Run(ctx, dir, name, args...)
}

func (h hookRunner) RunEnv(ctx context.Context, dir string, env map[string]string, name string, args ...string) (string, error) {
	if ok, out, err := h.hook(ctx, name, args); ok {
		return out, err
	}
	return h.inner.RunEnv(ctx, dir, env, name, args...)
}

func (h hookRunner) RunStream(ctx context.Context, dir string, env map[string]string, w io.Writer, name string, args ...string) error {
	if ok, out, err := h.hook(ctx, name, args); ok {
		_, _ = io.WriteString(w, out)
		return err
	}
	return h.inner.RunStream(ctx, dir, env, w, name, args...)
}

var _ fullRunner = hookRunner{}

// isBuildxArgs reports a `docker buildx build` call.
func isBuildxArgs(name string, args []string) bool {
	return name == "docker" && len(args) > 1 && args[0] == "buildx" && args[1] == "build"
}
