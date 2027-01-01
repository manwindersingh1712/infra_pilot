package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/runtime"
)

// inspectRunner fakes `docker inspect` over many ids and `docker version`.
type inspectRunner struct {
	lines map[string]string // id -> "<status> <exit> <created> <restarts>"; absent = no such container
	bad   map[string]bool   // ids that fail every call they are part of
	down  bool
	dieAt int // the daemon goes down at this inspect call (1-based)
	calls [][]string
}

var errDaemon = runtime.NewExitError(1, "Cannot connect to the Docker daemon at unix:///x. Is the docker daemon running?", "docker inspect: exit status 1: Cannot connect to the Docker daemon")

func (r *inspectRunner) Run(_ context.Context, _, name string, args ...string) (string, error) {
	if name != "docker" {
		return "", fmt.Errorf("unexpected %s", name)
	}
	if args[0] == "version" {
		if r.down {
			return "", errDaemon
		}
		return "29.0.0\n", nil
	}
	ids := args[5:] // inspect --type container -f <format>
	r.calls = append(r.calls, ids)
	if r.dieAt > 0 && len(r.calls) >= r.dieAt {
		r.down = true
	}
	if r.down {
		return "", errDaemon
	}
	var out, missing []string
	for _, id := range ids {
		if r.bad[id] {
			return "", runtime.NewExitError(-1, "", "docker inspect: context deadline exceeded")
		}
		if l, ok := r.lines[id]; ok {
			out = append(out, id+" "+l)
		} else {
			missing = append(missing, "Error response from daemon: No such container: "+id)
		}
	}
	if missing == nil {
		return strings.Join(out, "\n") + "\n", nil
	}
	// ExecRunner keeps the last 2000 bytes of stderr and drops the cut line.
	st := strings.Join(missing, "\n")
	if len(st) > 2000 {
		st = st[len(st)-2000:]
		st = "[stderr truncated]\n" + st[strings.IndexByte(st, '\n')+1:]
	}
	return strings.Join(out, "\n") + "\n", runtime.NewExitError(1, st, "docker inspect: exit status 1: "+st)
}

func cid(n int) string { return fmt.Sprintf("%064x", n+1) }

const oldCreated = "2020-01-01T00:00:00.5Z"

func TestInspectContainersBatches200(t *testing.T) {
	r := &inspectRunner{lines: map[string]string{}}
	var ids []string
	for i := range 200 {
		ids = append(ids, cid(i))
		r.lines[cid(i)] = "running 0 " + oldCreated + " 0"
	}
	got, skipped, err := runtime.Docker{R: r}.InspectContainers(t.Context(), ids)
	if err != nil || len(got) != 200 || len(skipped) != 0 {
		t.Fatalf("got %d skipped %v err %v", len(got), skipped, err)
	}
	if len(r.calls) != 2 || len(r.calls[0]) != 100 || len(r.calls[1]) != 100 {
		t.Fatalf("%d calls", len(r.calls))
	}
}

func TestInspectContainersManyMissing(t *testing.T) {
	// More missing ids than the kept stderr tail can name.
	r := &inspectRunner{lines: map[string]string{}}
	var ids []string
	for i := range 200 {
		ids = append(ids, cid(i))
		if i%4 == 0 {
			r.lines[cid(i)] = "running 0 " + oldCreated + " 0"
		}
	}
	got, skipped, err := runtime.Docker{R: r}.InspectContainers(t.Context(), ids)
	if err != nil || len(got) != 200 || len(skipped) != 0 {
		t.Fatalf("got %d skipped %v err %v", len(got), skipped, err)
	}
	for i := range 200 {
		want := runtime.ContainerMissing
		if i%4 == 0 {
			want = runtime.ContainerRunning
		}
		if got[cid(i)].State != want {
			t.Fatalf("%d: %+v", i, got[cid(i)])
		}
	}
}

func TestInspectContainersStates(t *testing.T) {
	fresh := time.Now().UTC().Format(time.RFC3339Nano)
	for _, c := range []struct {
		line, state string
		code        int // -1: nil
		skip        bool
	}{
		{line: "running 0 " + oldCreated + " 7", state: "running", code: -1},
		{line: "restarting 1 " + oldCreated + " 7", state: "restarting", code: 1},
		{line: "exited 0 " + oldCreated + " 7", state: "exited", code: 0},
		{line: "exited 137 " + fresh + " 7", state: "exited", code: 137},
		{line: "paused 0 " + oldCreated + " 7", state: "exited", code: 0},
		{line: "dead 2 " + oldCreated + " 7", state: "exited", code: 2},
		{line: "created 0 " + oldCreated + " 7", state: "exited", code: 0},
		{line: "created 0 " + fresh + " 7"}, // not started yet: no observation
		{line: "exited x " + oldCreated + " 7", skip: true},
	} {
		r := &inspectRunner{lines: map[string]string{cid(1): c.line}}
		got, skipped, err := runtime.Docker{R: r}.InspectContainers(t.Context(), []string{cid(1)})
		if err != nil || (len(skipped) == 1) != c.skip {
			t.Fatalf("%q: skipped %v err %v", c.line, skipped, err)
		}
		o, ok := got[cid(1)]
		if ok != (c.state != "") || o.State != c.state {
			t.Fatalf("%q: %+v %v", c.line, o, ok)
		}
		if ok && o.Restarts != 7 {
			t.Fatalf("%q: restarts %d", c.line, o.Restarts)
		}
		if (o.ExitCode == nil) != (c.code == -1 || !ok) || (o.ExitCode != nil && *o.ExitCode != c.code) {
			t.Fatalf("%q: exit code %v", c.line, o.ExitCode)
		}
	}
}

func TestInspectContainersDaemonDown(t *testing.T) {
	for _, r := range []*inspectRunner{{down: true}, {dieAt: 2, lines: map[string]string{}}} {
		var ids []string
		for i := range 150 {
			ids = append(ids, cid(i))
		}
		if got, _, err := (runtime.Docker{R: r}).InspectContainers(t.Context(), ids); err == nil || got != nil {
			t.Fatalf("got %d err %v; want nothing and an error", len(got), err)
		}
		if len(r.calls) > 2 {
			t.Fatalf("%d calls to a daemon that is down", len(r.calls))
		}
	}
}

func TestInspectContainersOneBadContainer(t *testing.T) {
	r := &inspectRunner{lines: map[string]string{}, bad: map[string]bool{cid(42): true}}
	ids := []string{"-rf", "cp-x; rm"} // never reach docker
	for i := range 100 {
		ids = append(ids, cid(i))
		r.lines[cid(i)] = "running 0 " + oldCreated + " 0"
	}
	got, skipped, err := runtime.Docker{R: r}.InspectContainers(t.Context(), ids)
	if err != nil || len(got) != 99 || len(skipped) != 3 {
		t.Fatalf("got %d skipped %v err %v", len(got), skipped, err)
	}
	if _, ok := got[cid(42)]; ok {
		t.Fatal("the bad container was observed")
	}
	for _, c := range r.calls {
		for _, id := range c {
			if !strings.HasPrefix(id, "0") {
				t.Fatalf("argument %q", id)
			}
		}
	}
}

func TestInspectContainersCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := &inspectRunner{lines: map[string]string{cid(1): "running 0 " + oldCreated + " 0"}}
	if _, _, err := (runtime.Docker{R: r}).InspectContainers(ctx, []string{cid(1)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}
