// Package observe records whether the containers of live deployments still
// run. It only watches: it never restarts, stops or removes a container and
// never changes a route or a deployment's status.
package observe

import (
	"context"
	"log/slog"
	"time"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

const (
	// Interval is the time between two rounds.
	Interval = 15 * time.Second
	// roundTimeout stays below the 2 minutes after which the API hides the
	// states (store.containerStateCols).
	roundTimeout = time.Minute
	// A running container that docker's restart policy started at least
	// loopRestarts times again during the last loopRounds rounds is in a crash
	// loop: "restarting" itself lasts a moment only once the app survives about
	// 10 seconds, so a round rarely sees it. One single restart is not a loop.
	loopRounds   = 4
	loopRestarts = 2
)

// Store is the part of internal/store a round needs.
type Store interface {
	ListLiveContainers(ctx context.Context) ([]store.LiveContainer, error)
	SetContainerState(ctx context.Context, id, containerID, state string, exitCode *int) (bool, error)
	RecordContainerRound(ctx context.Context) error
}

// Docker is the part of runtime.Docker a round needs.
type Docker interface {
	InspectContainers(ctx context.Context, ids []string) (map[string]runtime.ObservedContainer, []string, error)
}

// Metrics takes the number of services whose newest live container is known
// not to run.
type Metrics interface{ SetServicesNotRunning(n int) }

// Observer runs rounds; not safe for concurrent use.
type Observer struct {
	Store   Store
	Docker  Docker
	Metrics Metrics
	Log     *slog.Logger

	pending map[string]string // deployment and container id -> "exited" or "missing" seen in the last round
	// restart counts of the last loopRounds+1 rounds, oldest first, by
	// deployment and container id; lost with the worker.
	restarts map[string][]int
	failing  bool // the last round failed (logged once per outage)
	skipped  int  // unreadable containers in the last round
}

// Round observes every live container once. Every state is written only when
// it differs from the stored one; "exited" and "missing" only when the round
// before saw the same, so a restart policy or a redeploy in progress does not
// flicker. A round the daemon or the database did not finish is not recorded.
func (o *Observer) Round(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	err := o.round(rctx)
	switch {
	case ctx.Err() != nil: // shutting down
	case err != nil && !o.failing:
		o.failing = true
		o.Log.Warn("container status: round failed; states are not updated until one completes", "err", err)
	case err == nil && o.failing:
		o.failing = false
		o.Log.Info("container status: rounds complete again")
	}
}

func (o *Observer) round(ctx context.Context) error {
	live, err := o.Store.ListLiveContainers(ctx)
	if err != nil {
		return err
	}
	var got map[string]runtime.ObservedContainer
	var skipped []string
	if len(live) > 0 {
		ids := make([]string, len(live))
		for i, c := range live {
			ids[i] = c.ContainerID
		}
		if got, skipped, err = o.Docker.InspectContainers(ctx, ids); err != nil {
			return err
		}
	}
	if len(skipped) != o.skipped {
		o.skipped = len(skipped)
		if len(skipped) > 0 {
			o.Log.Warn("container status: containers docker could not read", "count", len(skipped))
		}
	}

	pending := map[string]string{}
	restarts := map[string][]int{}
	notRunning := map[string]bool{} // by service; live is oldest first, so the newest decides
	var writeErr error
	for _, c := range live {
		state := c.State
		key := c.DeploymentID + " " + c.ContainerID
		seen, ok := got[c.ContainerID]
		if !ok && len(o.restarts[key]) > 0 {
			restarts[key] = o.restarts[key]
		}
		if ok {
			restarts[key] = lastCounts(o.restarts[key], seen.Restarts)
			if seen.State == runtime.ContainerRunning && looping(restarts[key]) {
				seen.State = runtime.ContainerRestarting
				if c.State != nil && *c.State == seen.State {
					seen.ExitCode = c.ExitCode // docker shows none while it runs
				}
			}
			stored, err := o.record(ctx, c, seen, pending)
			if err != nil {
				writeErr = err // the other containers still get their state
			} else if stored {
				state = &seen.State
			}
		}
		notRunning[c.ServiceID] = state != nil && *state != runtime.ContainerRunning
	}
	o.pending, o.restarts = pending, restarts
	if writeErr != nil {
		return writeErr
	}
	n := 0
	for _, down := range notRunning {
		if down {
			n++
		}
	}
	o.Metrics.SetServicesNotRunning(n)
	if len(live) > 0 && len(skipped) == len(live) {
		return nil // nothing was observed, so the round does not count
	}
	return o.Store.RecordContainerRound(ctx)
}

// record stores what was seen of c when it is a change, and reports whether
// it did. An "exited" or "missing" seen for the first time goes to pending.
func (o *Observer) record(ctx context.Context, c store.LiveContainer, seen runtime.ObservedContainer, pending map[string]string) (bool, error) {
	if c.State != nil && *c.State == seen.State && equal(c.ExitCode, seen.ExitCode) {
		return false, nil
	}
	if seen.State == runtime.ContainerExited || seen.State == runtime.ContainerMissing {
		key := c.DeploymentID + " " + c.ContainerID
		pending[key] = seen.State
		if o.pending[key] != seen.State {
			return false, nil
		}
	}
	changed, err := o.Store.SetContainerState(ctx, c.DeploymentID, c.ContainerID, seen.State, seen.ExitCode)
	if err != nil || !changed {
		return false, err
	}
	from := "unknown"
	if c.State != nil {
		from = *c.State
	}
	attrs := []any{"deploymentId", c.DeploymentID, "serviceId", c.ServiceID, "from", from, "to", seen.State}
	if seen.ExitCode != nil {
		attrs = append(attrs, "exitCode", *seen.ExitCode)
	}
	o.Log.Info("container state changed", attrs...)
	return true, nil
}

// lastCounts adds a round's restart count, keeping what looping needs.
func lastCounts(counts []int, n int) []int {
	counts = append(append([]int(nil), counts...), n)
	return counts[max(0, len(counts)-loopRounds-1):]
}

// looping compares the newest count with the oldest one kept.
func looping(counts []int) bool {
	return counts[len(counts)-1]-counts[0] >= loopRestarts
}

func equal(a, b *int) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
