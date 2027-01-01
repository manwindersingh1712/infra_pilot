package runtime

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Container states as InspectContainers reports them.
const (
	ContainerRunning    = "running"
	ContainerRestarting = "restarting"
	ContainerExited     = "exited"
	ContainerMissing    = "missing"
)

// ObservedContainer is what a container does right now. ExitCode is set for
// "exited" and "restarting" only. Restarts is how often docker's restart
// policy has started it again.
type ObservedContainer struct {
	State    string
	ExitCode *int
	Restarts int
}

const (
	inspectBatch = 100
	// inspectSplitTimeout bounds the calls that search a failed batch for the
	// container that made it fail.
	inspectSplitTimeout = 3 * time.Second
	// createdGrace: a container created this recently may be about to start.
	createdGrace  = time.Minute
	inspectFormat = `{{.Id}} {{.State.Status}} {{.State.ExitCode}} {{.Created}} {{.RestartCount}}`
)

var (
	fullContainerIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	noContainerRE     = regexp.MustCompile(`(?i)no such (?:object|container): ([0-9a-f]{64})\b`)
	errInspectDown    = errors.New("docker inspect: the daemon does not answer")
)

// InspectContainers reads the state of containers by full id, up to 100 per
// docker call. An id is "missing" only when the daemon said so. An error means
// the daemon stopped answering (or ctx ended) and nothing was observed.
// skipped lists the ids docker could not read while the daemon answered (a
// wedged container, a malformed id). A container created less than a minute
// ago and not started is in neither answer.
func (d Docker) InspectContainers(ctx context.Context, ids []string) (got map[string]ObservedContainer, skipped []string, err error) {
	got = make(map[string]ObservedContainer, len(ids))
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if fullContainerIDRE.MatchString(id) {
			valid = append(valid, id)
		} else {
			skipped = append(skipped, id)
		}
	}
	type batch struct {
		ids     []string
		timeout time.Duration
	}
	var queue []batch
	for len(valid) > 0 {
		n := min(inspectBatch, len(valid))
		queue = append(queue, batch{valid[:n], stateTimeout})
		valid = valid[n:]
	}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		b := queue[0]
		queue = queue[1:]
		left, err := d.inspectBatch(ctx, b.ids, b.timeout, got)
		if len(left) == 0 {
			continue
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, ctxErr
		}
		if err == nil { // answered, but not in the expected form
			skipped = append(skipped, left...)
			continue
		}
		if len(left) == len(b.ids) { // no answer about any of them
			if pingErr := d.ping(ctx); pingErr != nil {
				return nil, nil, errors.Join(errInspectDown, pingErr)
			}
			if len(left) == 1 {
				skipped = append(skipped, left[0])
				continue
			}
		}
		// One container can fail the whole call, and the kept stderr cannot
		// name many missing ids: ask again in halves. Each call either answers
		// about some ids or is half as long, so this ends.
		half := (len(left) + 1) / 2
		queue = append(queue, batch{left[:half], inspectSplitTimeout})
		if half < len(left) {
			queue = append(queue, batch{left[half:], inspectSplitTimeout})
		}
	}
	return got, skipped, nil
}

// inspectBatch runs one docker inspect, adds its answers to got and returns
// the ids it did not answer, with the call's error.
func (d Docker) inspectBatch(ctx context.Context, ids []string, timeout time.Duration, got map[string]ObservedContainer) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := d.R.Run(ctx, "", "docker", append([]string{"inspect", "--type", "container", "-f", inspectFormat}, ids...)...)
	answered := make(map[string]bool, len(ids))
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		code, convErr := strconv.Atoi(f[2])
		restarts, countErr := strconv.Atoi(f[4])
		if convErr != nil || countErr != nil {
			continue
		}
		answered[f[0]] = true
		switch f[1] {
		case "running":
			got[f[0]] = ObservedContainer{State: ContainerRunning, Restarts: restarts}
			continue
		case "restarting":
			got[f[0]] = ObservedContainer{State: ContainerRestarting, ExitCode: &code, Restarts: restarts}
			continue
		case "created":
			if at, perr := time.Parse(time.RFC3339Nano, f[3]); perr == nil && time.Since(at) < createdGrace {
				continue
			}
		}
		// exited, paused, dead, removing, or created and never started.
		got[f[0]] = ObservedContainer{State: ContainerExited, ExitCode: &code, Restarts: restarts}
	}
	var xe *ExitError
	if errors.As(err, &xe) {
		for _, m := range noContainerRE.FindAllStringSubmatch(xe.Stderr, -1) {
			if !answered[m[1]] {
				answered[m[1]] = true
				got[m[1]] = ObservedContainer{State: ContainerMissing}
			}
		}
	}
	var left []string
	for _, id := range ids {
		if !answered[id] {
			left = append(left, id)
		}
	}
	return left, err
}

// ping reports whether the docker daemon answers.
func (d Docker) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, inspectSplitTimeout)
	defer cancel()
	_, err := d.R.Run(ctx, "", "docker", "version", "-f", "{{.Server.Version}}")
	return err
}
