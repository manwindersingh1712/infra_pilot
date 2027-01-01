package observe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

type fakeStore struct {
	live   []store.LiveContainer
	rounds int
	writes []string
	refuse map[string]bool // rows no longer live with that container
	fail   map[string]bool
}

func (f *fakeStore) ListLiveContainers(context.Context) ([]store.LiveContainer, error) {
	return append([]store.LiveContainer(nil), f.live...), nil
}

func (f *fakeStore) SetContainerState(_ context.Context, id, containerID, state string, code *int) (bool, error) {
	if f.fail[id] {
		return false, errors.New("db down")
	}
	if f.refuse[id] {
		return false, nil
	}
	w := id + " " + containerID + " " + state
	if code != nil {
		w += fmt.Sprintf(" %d", *code)
	}
	f.writes = append(f.writes, w)
	for i := range f.live {
		if f.live[i].DeploymentID == id {
			f.live[i].State, f.live[i].ExitCode = &state, code
		}
	}
	return true, nil
}

func (f *fakeStore) RecordContainerRound(context.Context) error { f.rounds++; return nil }

type fakeDocker struct {
	got     map[string]runtime.ObservedContainer
	skipped []string
	err     error
}

func (f *fakeDocker) InspectContainers(context.Context, []string) (map[string]runtime.ObservedContainer, []string, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.got, f.skipped, nil
}

type gauge struct{ n int }

func (g *gauge) SetServicesNotRunning(n int) { g.n = n }

func ptr[T any](v T) *T { return &v }

func setup(n int) (*fakeStore, *fakeDocker, *gauge, *Observer, *bytes.Buffer) {
	st, dk, g, buf := &fakeStore{}, &fakeDocker{got: map[string]runtime.ObservedContainer{}}, &gauge{}, &bytes.Buffer{}
	for i := range n {
		st.live = append(st.live, store.LiveContainer{DeploymentID: fmt.Sprintf("d%d", i), ServiceID: fmt.Sprintf("s%d", i), ContainerID: fmt.Sprintf("c%d", i)})
		dk.got[fmt.Sprintf("c%d", i)] = runtime.ObservedContainer{State: runtime.ContainerRunning}
	}
	return st, dk, g, &Observer{Store: st, Docker: dk, Metrics: g, Log: slog.New(slog.NewTextHandler(buf, nil))}, buf
}

func wantWrites(t *testing.T, st *fakeStore, want ...string) {
	t.Helper()
	if fmt.Sprint(st.writes) != fmt.Sprint(want) {
		t.Fatalf("writes %v, want %v", st.writes, want)
	}
}

func TestRunningAtOnceAndOnlyOnChange(t *testing.T) {
	st, _, _, o, buf := setup(1)
	for range 3 {
		o.Round(t.Context())
	}
	wantWrites(t, st, "d0 c0 running")
	if st.rounds != 3 || strings.Count(buf.String(), "container state changed") != 1 {
		t.Fatalf("rounds %d log %s", st.rounds, buf)
	}
}

func TestExitedNeedsTwoAgreeingRounds(t *testing.T) {
	st, dk, g, o, _ := setup(2)
	o.Round(t.Context())
	st.writes = nil
	exited := runtime.ObservedContainer{State: runtime.ContainerExited, ExitCode: ptr(1)}
	missing := runtime.ObservedContainer{State: runtime.ContainerMissing}
	running := runtime.ObservedContainer{State: runtime.ContainerRunning}
	// Flicker: down once, up again, down with another state: nothing stored.
	for _, s := range []runtime.ObservedContainer{exited, running, exited, missing} {
		dk.got["c0"] = s
		o.Round(t.Context())
	}
	wantWrites(t, st)
	// An outage between two agreeing rounds neither counts nor resets.
	dk.err = errors.New("daemon down")
	o.Round(t.Context())
	dk.err = nil
	wantWrites(t, st)
	o.Round(t.Context())
	wantWrites(t, st, "d0 c0 missing")
	if g.n != 1 {
		t.Fatalf("gauge %d", g.n)
	}
	dk.got["c0"] = runtime.ObservedContainer{State: runtime.ContainerRestarting, ExitCode: ptr(3)}
	o.Round(t.Context())
	wantWrites(t, st, "d0 c0 missing", "d0 c0 restarting 3")
}

func TestDaemonDownIsNotARound(t *testing.T) {
	st, dk, _, o, buf := setup(2)
	dk.err = errors.New("daemon down")
	for range 3 {
		o.Round(t.Context())
	}
	wantWrites(t, st)
	if st.rounds != 0 || strings.Count(buf.String(), "level=WARN") != 1 {
		t.Fatalf("rounds %d log %s", st.rounds, buf)
	}
	dk.err = nil
	o.Round(t.Context())
	if st.rounds != 1 {
		t.Fatalf("rounds %d", st.rounds)
	}
}

func TestRedeployBetweenRoundsStartsOver(t *testing.T) {
	st, dk, _, o, _ := setup(1)
	dk.got["c0"] = runtime.ObservedContainer{State: runtime.ContainerMissing}
	o.Round(t.Context())
	// Same row, other container: the first round's answer was about c0.
	st.live[0].ContainerID = "c9"
	dk.got["c9"] = runtime.ObservedContainer{State: runtime.ContainerMissing}
	o.Round(t.Context())
	wantWrites(t, st)
	// The row is retired during the round: the store refuses, nothing is logged.
	st.refuse = map[string]bool{"d0": true}
	o.Round(t.Context())
	wantWrites(t, st)
	if st.live = nil; st.rounds != 3 {
		t.Fatalf("rounds %d", st.rounds)
	}
	o.Round(t.Context())
	if len(o.pending) != 0 || st.rounds != 4 {
		t.Fatalf("pending %v rounds %d", o.pending, st.rounds)
	}
}

func TestOneBadContainerDoesNotStopOthers(t *testing.T) {
	st, dk, _, o, _ := setup(3)
	delete(dk.got, "c1")
	dk.skipped = []string{"c1"}
	o.Round(t.Context())
	wantWrites(t, st, "d0 c0 running", "d2 c2 running")
	if st.rounds != 1 {
		t.Fatalf("rounds %d", st.rounds)
	}
	// No container could be read: not a completed round.
	dk.got, dk.skipped = nil, []string{"c0", "c1", "c2"}
	o.Round(t.Context())
	if st.rounds != 1 {
		t.Fatalf("rounds %d", st.rounds)
	}
}

func TestFailedWriteIsNotACompletedRound(t *testing.T) {
	st, _, _, o, _ := setup(2)
	st.fail = map[string]bool{"d0": true}
	o.Round(t.Context())
	wantWrites(t, st, "d1 c1 running")
	if st.rounds != 0 {
		t.Fatalf("rounds %d", st.rounds)
	}
}

// An app that survives 12 s looks "running" in every round; its restart count
// gives the loop away.
func TestSlowCrashLoopIsRestarting(t *testing.T) {
	st, dk, g, o, _ := setup(1)
	round := func(state string, code *int, restarts int) {
		dk.got["c0"] = runtime.ObservedContainer{State: state, ExitCode: code, Restarts: restarts}
		o.Round(t.Context())
	}
	running, restarting := runtime.ContainerRunning, runtime.ContainerRestarting
	round(running, nil, 5) // restarts from before the first look do not count
	round(running, nil, 6) // one restart is not a loop
	wantWrites(t, st, "d0 c0 running")
	round(running, nil, 7)
	round(restarting, ptr(1), 8) // caught in the act: the exit code is known
	round(running, nil, 9)       // and kept
	wantWrites(t, st, "d0 c0 running", "d0 c0 restarting", "d0 c0 restarting 1")
	if g.n != 1 {
		t.Fatalf("gauge %d", g.n)
	}
	// It stays up: running again once the restarts are old enough.
	for range loopRounds {
		round(running, nil, 9)
	}
	wantWrites(t, st, "d0 c0 running", "d0 c0 restarting", "d0 c0 restarting 1", "d0 c0 running")
	// A new container starts from nothing.
	st.live[0].ContainerID = "c9"
	dk.got["c9"] = runtime.ObservedContainer{State: running, Restarts: 50}
	o.Round(t.Context())
	if len(st.writes) != 4 || len(o.restarts) != 1 {
		t.Fatalf("writes %v restarts %v", st.writes, o.restarts)
	}
}
