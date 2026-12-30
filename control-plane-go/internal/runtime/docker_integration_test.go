package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		Cmd: []string{"sh", "-c", "sleep 1; exit 1"},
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
