package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// ErrRunOnceTimeout is RunOnce's error when the command ran longer than its
// timeout; the container was removed.
var ErrRunOnceTimeout = errors.New("one-shot container timed out")

// oneShotCleanupTimeout bounds the docker rm after a one-shot container.
const oneShotCleanupTimeout = 30 * time.Second

// LabelOneShot marks every short-lived helper container: "true" on a
// pre-deploy container (RunOnce), "probe" on an HTTP probe. LabelStack
// carries Docker.Stack on RunOnce's containers, so SweepOneShots removes only
// this installation's leftovers (round 2, R2-2). Probes are not swept: with
// --init, timeout 8 and --rm they end and vanish by themselves.
const (
	LabelOneShot = "cp.oneshot"
	LabelStack   = "cp.stack"
)

// oneShotInspectTimeout bounds the exit-code read after a failed start.
const oneShotInspectTimeout = 10 * time.Second

// RunOnce runs a one-shot container to completion (Plan 4 Task 10: the
// pre-deploy command) and returns its exit code. It is Run's container
// without --restart, published ports, volumes or network aliases (an alias
// would make the service name resolve to it): the same name and label rules
// (plus LabelOneShot), limits, --cap-drop ALL with the spec's CapAdd,
// no-new-privileges, the spec's network and an env file (values never in the
// argv; the file is deleted once the container is created). cmd replaces the
// image's entrypoint and command: cmd[0] is passed as --entrypoint and the
// rest follow the image, so an image ENTRYPOINT cannot swallow the command.
//
// Docker's own steps and the container are kept apart (fix round 1,
// STAFF-1/SEC-2/SEC-4): `docker create` and `docker start` (their errors are
// docker's own text, returned to the caller, never streamed), then
// `docker logs -f` streams the container's stdout and stderr to out (the
// runner must be a StreamRunner), then `docker wait` reads the exit code,
// which is therefore always the command's own, 125 included. One residual
// (R2-4): RunStream merges the docker CLI's stderr into out, so a failure
// message of `docker logs` itself ("No such container", a logging driver
// that cannot be read) can reach out; it holds no variable value. A start
// the daemon refuses because the entrypoint is missing or not executable (an
// image without sh) is the command's 127/126, read from the container's
// state (R2-1). The container is removed at the end in every case (outside
// ctx, bounded).
//
// Result: (code, nil) once the container ran (0 is success; 126 and 127 are
// the command's "cannot run"/"not found", 137 a kill, usually out of memory).
// A docker failure is (-1, err). When timeout passes or ctx ends, RunOnce
// returns ErrRunOnceTimeout or ctx's error. No error ever holds the
// container's output.
func (d Docker) RunOnce(ctx context.Context, s RunSpec, cmd []string, timeout time.Duration, out io.Writer) (code int, err error) {
	sr, ok := d.R.(StreamRunner)
	if !ok {
		return -1, errors.New("run once: the runner cannot stream output")
	}
	if timeout <= 0 {
		return -1, errors.New("run once: a timeout is required")
	}
	if err := s.validate(); err != nil {
		return -1, err
	}
	switch {
	case len(cmd) == 0 || cmd[0] == "" || strings.HasPrefix(cmd[0], "-"):
		return -1, fmt.Errorf("%w: run once needs a command", ErrInvalidSpec)
	case len(s.Aliases) > 0 || s.PublishPort > 0 || s.Volume != "":
		return -1, fmt.Errorf("%w: a one-shot container takes no alias, published port or volume", ErrInvalidSpec)
	}
	// A one-shot never mounts a named volume, so it always goes with its
	// anonymous ones (`rm -f -v`, GATE-STAFF-2: an image's VOLUME would
	// otherwise leave one orphan volume per deploy).
	if err := d.RemoveWithVolumes(ctx, s.Name); err != nil { // a leftover of an earlier attempt
		return -1, err
	}
	envFile, err := writeEnvFile(s.Env)
	if err != nil {
		return -1, err
	}
	args := []string{"create", "--name", s.Name, "--network", s.Network}
	args = append(args, d.limitArgs()...)
	args = append(args, "--cap-drop", "ALL")
	for _, c := range s.CapAdd {
		args = append(args, "--cap-add", c)
	}
	args = append(args, "--security-opt", "no-new-privileges")
	labels := tenantLabelOverrides() // SEC-6: compose labels emptied; cp.oneshot and cp.stack get their real values
	labels[LabelOneShot] = "true"
	if d.Stack != "" {
		labels[LabelStack] = d.Stack
	}
	for k, v := range s.Labels {
		labels[k] = v
	}
	for _, k := range sortedKeys(labels) {
		args = append(args, "--label", k+"="+labels[k])
	}
	if envFile != "" {
		args = append(args, "--env-file", envFile)
	}
	args = append(args, "--entrypoint", cmd[0], s.Image)
	args = append(args, cmd[1:]...)
	// create pulls a missing image itself: in the image's client context.
	_, cerr := d.run(ctx, d.Clients.Context(s.Image, s.Tenant), args...)
	if envFile != "" {
		_ = os.Remove(envFile) // docker read it at create
	}
	// From here on the container may exist: remove it however this ends.
	defer func() {
		rmCtx, rmCancel := context.WithTimeout(context.WithoutCancel(ctx), oneShotCleanupTimeout)
		defer rmCancel()
		if rmErr := d.RemoveWithVolumes(rmCtx, s.Name); rmErr != nil && err != nil {
			err = errors.Join(err, rmErr)
		}
	}()
	if cerr != nil {
		return -1, fmt.Errorf("docker create: %w", cerr) // docker's own text: nothing ran yet
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ended := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w after %s", ErrRunOnceTimeout, timeout)
	}
	if _, err := d.R.Run(runCtx, "", "docker", "start", s.Name); err != nil {
		if runCtx.Err() != nil {
			return -1, ended()
		}
		// An entrypoint the daemon cannot find or execute (no sh in the
		// image) fails here, not in the container: its state holds 127/126,
		// the command's own codes (R2-1).
		if code, ok := d.createdExitCode(ctx, s.Name); ok {
			return code, nil
		}
		return -1, fmt.Errorf("docker start: %w", err) // the daemon's text, never streamed to out
	}
	// Its error is ignored: its stderr tail is the container's stderr, and
	// the exit code comes from docker wait.
	_ = sr.RunStream(runCtx, "", nil, out, "docker", "logs", "-f", s.Name)
	if runCtx.Err() != nil {
		return -1, ended()
	}
	res, err := d.R.Run(runCtx, "", "docker", "wait", s.Name)
	if err != nil {
		if runCtx.Err() != nil {
			return -1, ended()
		}
		return -1, fmt.Errorf("docker wait: %w", err)
	}
	n, perr := strconv.Atoi(strings.TrimSpace(res))
	if perr != nil || n < 0 {
		return -1, fmt.Errorf("docker wait: unexpected exit code %.20q", strings.TrimSpace(res))
	}
	return n, nil
}

// createdExitCode reads the exit code of a container whose start failed:
// 126 or 127 (entrypoint not executable / not found) is the command's; any
// other value or a failed read is not.
func (d Docker) createdExitCode(ctx context.Context, name string) (int, bool) {
	ictx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oneShotInspectTimeout)
	defer cancel()
	out, err := d.R.Run(ictx, "", "docker", "inspect", "-f", "{{.State.ExitCode}}", name)
	if err != nil {
		return 0, false
	}
	code, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || (code != 126 && code != 127) {
		return 0, false
	}
	return code, true
}

// SweepOneShots removes the pre-deploy containers (LabelOneShot "true") of
// this installation (LabelStack = Docker.Stack) that a dead or restarted
// worker left behind (fix round 1, STAFF-2/SEC-3; scoped in round 2, R2-2,
// because dev, smoke and throwaway stacks share one Docker daemon). The
// worker calls it at startup, before it takes tasks; one worker runs per
// installation, so none of them is in use then. Without a Stack it removes
// nothing.
func (d Docker) SweepOneShots(ctx context.Context) (int, error) {
	if d.Stack == "" {
		return 0, errors.New("sweep: no stack label configured")
	}
	if err := checkName("stack", d.Stack); err != nil {
		return 0, err
	}
	out, err := d.R.Run(ctx, "", "docker", "ps", "-a", "-q", "--filter", "label="+LabelOneShot+"=true", "--filter", "label="+LabelStack+"="+d.Stack)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range strings.Fields(out) {
		if !containerIDRE.MatchString(id) {
			return n, fmt.Errorf("docker ps returned an unexpected container id %q", id)
		}
		if _, err := d.R.Run(ctx, "", "docker", "rm", "-f", "-v", id); err != nil && !errContains(err, "no such container") { // GATE-STAFF-2
			return n, err
		}
		n++
	}
	return n, nil
}

// envFilePrefix is writeEnvFile's temp file prefix.
const envFilePrefix = "cp-env-"

// SweepEnvFiles deletes env files (cp-env-*, plaintext variable values,
// 0600) older than maxAge from dir (the worker's temp dir): files a killed
// worker could not delete. Only regular files are removed, never through a
// symlink. It returns how many it removed.
func SweepEnvFiles(dir string, maxAge time.Duration) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	n := 0
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), envFilePrefix) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.Remove(dir + string(os.PathSeparator) + e.Name()); err == nil {
			n++
		}
	}
	return n, nil
}
