package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Plan 4 Task 9: a busybox "app" listening on 3000 is seen from a probe
// container in its network namespace; its 127.0.0.1:9229 listener is listed
// apart as loopback, Docker's embedded DNS (127.0.0.11) not at all. Probe tells a closed or
// loopback-only port (ErrNoAnswer) from an open one. Skipped under -short and
// without docker or busybox:1.36.
func TestDockerIntegrationListeningPorts(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs docker")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "image", "inspect", "busybox:1.36").Run(); err != nil {
		t.Skip("busybox:1.36 not present locally (this test never pulls)")
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	name, network := "cp-it-listen-"+suffix, "cp-it-net-"+suffix
	t.Cleanup(func() {
		for _, args := range [][]string{{"rm", "-f", "-v", name}, {"network", "rm", network}} {
			if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
				t.Logf("cleanup docker %v: %v: %s", args, err, out)
			}
		}
	})
	d := Docker{R: ExecRunner{}, Limits: Limits{Memory: "64m", CPUs: "0.5", Pids: 64}, ProbeImage: "busybox:1.36"}
	if err := d.EnsureNetwork(ctx, network); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Run(ctx, RunSpec{
		Image: "busybox:1.36", Name: name, Network: network, Labels: map[string]string{"cp.test": "integration"},
		Cmd: []string{"sh", "-c", "nc -lk -p 3000 -e true & nc -lk -p 9229 -s 127.0.0.1 -e true & wait"},
	}); err != nil {
		t.Fatal(err)
	}

	var l Listening
	var err error
	for range 20 {
		if l, err = d.ListeningPorts(ctx, name); err == nil && len(l.Ports) > 0 && len(l.Loopback) > 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	// The DNS listener (127.0.0.11) is in neither list; 9229 only as loopback.
	if err != nil || fmt.Sprint(l.Ports) != "[3000]" || fmt.Sprint(l.Loopback) != "[127.0.0.1:9229]" {
		t.Fatalf("listening=%+v err=%v", l, err)
	}
	if err := d.Probe(ctx, network, name, 3000); err != nil {
		t.Fatalf("probe 3000: %v", err)
	}
	for _, p := range []int{8080, 9229} { // closed; loopback only
		if err := d.Probe(ctx, network, name, p); !errors.Is(err, ErrNoAnswer) {
			t.Fatalf("probe %d: want ErrNoAnswer, got %v", p, err)
		}
	}
	if _, err := d.ListeningPorts(ctx, "cp-it-missing-"+suffix); err == nil {
		t.Fatal("a missing container must be an error")
	}

	// R2-2: a crash-looping container (the --restart policy runArgs sets) shows
	// a growing RestartCount or Restarting; a missing one does not exist.
	crash := "cp-it-crash-" + suffix
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", crash).Run() })
	if _, err := d.Run(ctx, RunSpec{
		Image: "busybox:1.36", Name: crash, Network: network, Labels: map[string]string{"cp.test": "integration"},
		Cmd: []string{"sh", "-c", "echo crash-marker >&2; sleep 1; exit 3"},
	}); err != nil {
		t.Fatal(err)
	}
	var st ContainerState
	for range 30 {
		if st, err = d.State(ctx, crash); err == nil && (st.RestartCount >= 2 || st.Restarting) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil || !st.Exists || (st.RestartCount < 2 && !st.Restarting) {
		t.Fatalf("crash loop state %+v err %v", st, err)
	}
	// Tail reads what a container printed even while it is down.
	if out, err := exec.Command("docker", "update", "--restart=no", crash).CombinedOutput(); err != nil { // #nosec G204 -- test-owned container
		t.Fatalf("docker update: %v\n%s", err, out)
	}
	for range 30 {
		if st, err = d.State(ctx, crash); err == nil && !st.Running && !st.Restarting {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil || st.Running || st.ExitCode != 3 {
		t.Fatalf("stopped state %+v err %v", st, err)
	}
	sink := &memorySink{}
	n, err := NewStreamer(ctx, sink, slog.New(slog.DiscardHandler)).Tail(ctx, "d1", crash)
	if got := sink.all(); err != nil || n < 1 || len(got) != n || got[0].Source != "stderr" || got[0].Message != "crash-marker" {
		t.Fatalf("tail n=%d err=%v %+v", n, err, got)
	}
	if st, err := d.State(ctx, "cp-it-missing-"+suffix); err != nil || st.Exists {
		t.Fatalf("missing: %+v %v", st, err)
	}
}

// STAFF-4 (T16): a real-Docker check of the managed volume layout. mongo:7
// declares VOLUME /data/db and /data/configdb; the deploy must mount our named
// volume at /data/db and tmpfs at /data/configdb so Docker creates no
// anonymous volumes (STAFF-1). Skipped under -short and without docker.
func TestDockerIntegrationMongoVolumeLayout(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs docker")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "info").Run(); err != nil {
		t.Skip("docker daemon not reachable")
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	name, network, volume := "cp-it-mongo-"+suffix, "cp-it-net-"+suffix, "cp-it-vol-"+suffix
	t.Cleanup(func() {
		// Best-effort cleanup; -v also drops anonymous volumes if a regression made any.
		for _, args := range [][]string{
			{"rm", "-f", "-v", name}, {"volume", "rm", "-f", volume}, {"network", "rm", network},
		} {
			if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
				t.Logf("cleanup docker %v: %v: %s", args, err, out)
			}
		}
	})

	d := Docker{R: ExecRunner{}, Limits: Limits{Memory: "512m", CPUs: "1", Pids: 512}, ProbeImage: "busybox:1.36"}
	if err := d.Pull(ctx, "mongo:7"); err != nil {
		t.Fatal(err)
	}
	if err := d.EnsureNetwork(ctx, network); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateVolume(ctx, volume); err != nil {
		t.Fatal(err)
	}
	if !d.VolumeExists(ctx, volume) {
		t.Fatal("volume should exist after CreateVolume")
	}
	id, err := d.Run(ctx, RunSpec{
		Image: "mongo:7", Name: name, Network: network, Aliases: []string{"svc-" + suffix},
		Labels: map[string]string{"cp.test": "integration"}, ContainerPort: 27017,
		Volume: volume, VolumeTarget: "/data/db", Tmpfs: []string{"/data/configdb"},
		CapAdd: []string{"CHOWN", "SETUID", "SETGID"}, // the mongo entrypoint chowns, then drops to mongodb with gosu
	})
	if err != nil {
		t.Fatal(err)
	}

	out, err := ExecRunner{}.Run(ctx, "", "docker", "inspect", "-f", "{{json .Mounts}}", id)
	if err != nil {
		t.Fatal(err)
	}
	var mounts []struct{ Type, Name, Destination string }
	if err := json.Unmarshal([]byte(out), &mounts); err != nil {
		t.Fatalf("parse mounts %q: %v", out, err)
	}
	var dataDB bool
	for _, m := range mounts {
		if m.Type == "volume" && m.Name != volume {
			t.Errorf("anonymous volume %s at %s: the mount layout is shadowed", m.Name, m.Destination)
		}
		if m.Destination == "/data/db" && m.Name == volume {
			dataDB = true
		}
	}
	if !dataDB {
		t.Fatalf("named volume not mounted at /data/db: %s", strings.TrimSpace(out))
	}

	// Probe until mongod listens (startup takes a few seconds).
	var probeErr error
	for range 30 {
		if probeErr = d.Probe(ctx, network, name, 27017); probeErr == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if probeErr != nil {
		t.Fatalf("probe: %v", probeErr)
	}
	if running, err := d.IsRunning(ctx, name); err != nil || !running {
		t.Fatalf("running=%v err=%v", running, err)
	}
	if err := d.Remove(ctx, name); err != nil {
		t.Fatal(err)
	}
	// VER-1 on the real daemon: a missing container is "not running", not an error.
	if running, err := d.IsRunning(ctx, name); err != nil || running {
		t.Fatalf("after remove: running=%v err=%v", running, err)
	}
	if err := d.Remove(ctx, name); err != nil {
		t.Fatalf("removing a missing container: %v", err)
	}
}

// Plan 4 Task 10 fix round 1, on real Docker:
//   - RunOnce: the output is streamed, a command's exit 125 is its own code
//     and its stderr never reaches the error (STAFF-1/SEC-2); docker's own
//     failure (a missing network) is an error and streams nothing (SEC-4);
//     the container and the env file are gone afterwards.
//   - HTTPProbe: 200 passes, 404 is an HTTPStatusError, a port with nothing
//     is ErrNoAnswer, and an app that drips header lines is cut off by the
//     in-container timeout and leaves no probe container (SEC-1).
//
// Skipped under -short and without docker or busybox:1.36.
func TestDockerIntegrationRunOnceAndHTTPProbe(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: needs docker")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "image", "inspect", "busybox:1.36").Run(); err != nil {
		t.Skip("busybox:1.36 not present locally (this test never pulls)")
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	network, once, srv := "cp-it-net1-"+suffix, "cp-it-once-"+suffix, "cp-it-http-"+suffix
	t.Cleanup(func() {
		for _, args := range [][]string{{"rm", "-f", "-v", once}, {"rm", "-f", "-v", srv}, {"network", "rm", network}} {
			_ = exec.Command("docker", args...).Run()
		}
	})
	d := Docker{R: ExecRunner{}, Limits: Limits{Memory: "64m", CPUs: "0.5", Pids: 64}, ProbeImage: "busybox:1.36"}
	if err := d.EnsureNetwork(ctx, network); err != nil {
		t.Fatal(err)
	}

	const sentinel = "tenant-stderr-SENTINEL"
	var out strings.Builder
	code, err := d.RunOnce(ctx, RunSpec{Image: "busybox:1.36", Name: once, Network: network, Env: map[string]string{"X": "from-env"}},
		[]string{"sh", "-c", "echo out-$X; echo " + sentinel + " >&2; exit 125"}, time.Minute, &out)
	if err != nil || code != 125 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "out-from-env") || !strings.Contains(out.String(), sentinel) {
		t.Fatalf("out %q", out.String())
	}
	if b, _ := exec.Command("docker", "ps", "-aq", "--filter", "name=^"+once+"$").Output(); strings.TrimSpace(string(b)) != "" {
		t.Fatal("the one-shot container must be removed")
	}
	out.Reset()
	if _, err := d.RunOnce(ctx, RunSpec{Image: "busybox:1.36", Name: once, Network: "cp-it-missing-" + suffix},
		[]string{"sh", "-c", "echo hi"}, time.Minute, &out); err == nil || strings.Contains(err.Error(), sentinel) || out.Len() != 0 {
		t.Fatalf("missing network: err=%v out=%q", err, out.String())
	}

	// R2-1: an image without sh (an empty image) fails at docker start; the
	// command's code is 127, nothing is streamed, the container is gone.
	noSh := "cp-it-nosh:" + suffix
	tarCmd := exec.CommandContext(ctx, "tar", "cf", "-", "--files-from", "/dev/null")
	imp := exec.CommandContext(ctx, "docker", "import", "-", noSh)
	if imp.Stdin, err = tarCmd.StdoutPipe(); err != nil {
		t.Fatal(err)
	}
	if err := tarCmd.Start(); err != nil {
		t.Fatal(err)
	}
	if b, err := imp.CombinedOutput(); err != nil {
		t.Fatalf("docker import: %v: %s", err, b)
	}
	_ = tarCmd.Wait()
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", noSh).Run() })
	out.Reset()
	code, err = d.RunOnce(ctx, RunSpec{Image: noSh, Name: once, Network: network}, []string{"sh", "-c", "echo hi"}, time.Minute, &out)
	if err != nil || code != 127 || out.Len() != 0 {
		t.Fatalf("no sh: code=%d err=%v out=%q", code, err, out.String())
	}
	if b, _ := exec.Command("docker", "ps", "-aq", "--filter", "name=^"+once+"$").Output(); strings.TrimSpace(string(b)) != "" {
		t.Fatal("the one-shot container must be removed after a failed start")
	}

	// An HTTP app: /health 200, else 404; /cgi-bin/drip sends a header line
	// every second forever.
	app := `mkdir -p /www/cgi-bin && echo ok > /www/health && ` +
		`printf '#!/bin/sh\nprintf "Content-Type: text/plain\\r\\n"\nwhile true; do printf "X-Drip: a\\r\\n"; sleep 1; done\n' > /www/cgi-bin/drip && ` +
		`chmod +x /www/cgi-bin/drip && exec httpd -f -p 8080 -h /www`
	if _, err := d.Run(ctx, RunSpec{Image: "busybox:1.36", Name: srv, Network: network, Cmd: []string{"sh", "-c", app}}); err != nil {
		t.Fatal(err)
	}
	var perr error
	for range 20 {
		if perr = d.HTTPProbe(ctx, network, srv, 8080, "/health"); perr == nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if perr != nil {
		t.Fatalf("/health: %v", perr)
	}
	var se *HTTPStatusError
	if err := d.HTTPProbe(ctx, network, srv, 8080, "/missing"); !errors.As(err, &se) || se.Code != 404 {
		t.Fatalf("/missing: %v", err)
	}
	if err := d.HTTPProbe(ctx, network, srv, 9999, "/"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("closed port: %v", err)
	}
	start := time.Now()
	// The in-container limit (8 s) ends it, not the client's 10 s timeout.
	if err := d.HTTPProbe(ctx, network, srv, 8080, "/cgi-bin/drip"); !errors.Is(err, ErrNoAnswer) ||
		time.Since(start) < httpProbeLimitSeconds*time.Second || time.Since(start) > probeTimeout {
		t.Fatalf("drip: %v after %s", err, time.Since(start))
	}
	time.Sleep(time.Second)
	if b, _ := exec.Command("docker", "ps", "-aq", "--filter", "label="+LabelOneShot+"=probe", "--filter", "network="+network).Output(); strings.TrimSpace(string(b)) != "" {
		t.Fatalf("probe containers left: %s", b)
	}
}
