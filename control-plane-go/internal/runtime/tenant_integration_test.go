package runtime

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Plan 4 P2-7 fix round, SEC-3 and SEC-6, with real Docker: a test image
// (busybox:1.36 committed with VOLUME /data and the labels an attacker would
// set: cp.oneshot=true, this stack's cp.stack, com.docker.compose.*) runs
// through Docker.Run as a tenant container. The startup sweep's filter does
// not match it, the compose labels are empty, and RemoveWithVolumes leaves
// no anonymous volume behind (Remove would). Skipped under -short and
// without docker or busybox:1.36; every object is named after a fresh suffix
// and removed by exact name.
func TestDockerIntegrationTenantLabelsAndVolumes(t *testing.T) {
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
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput() // #nosec G204 -- fixed docker subcommands of a test
		if err != nil {
			t.Fatalf("docker %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	stack := "it" + suffix
	src, image, network := "cp-it-src-"+suffix, "cp-it-tenant:"+suffix, "cp-it-net-"+suffix
	names := []string{"cp-it-keep-" + suffix, "cp-it-drop-" + suffix}
	t.Cleanup(func() {
		for _, args := range [][]string{{"rm", "-f", "-v", names[0]}, {"rm", "-f", "-v", names[1]}, {"rm", "-f", src},
			{"rmi", "-f", image}, {"network", "rm", network}} {
			_ = exec.Command("docker", args...).Run() // #nosec G204 -- fixed cleanup
		}
	})
	docker("create", "--name", src, "busybox:1.36", "true")
	docker("commit", "--change", "VOLUME /data", "--change", "LABEL cp.oneshot=true",
		"--change", "LABEL cp.stack="+stack, "--change", "LABEL com.docker.compose.project=control-plane",
		"--change", "LABEL com.docker.compose.service=registry", src, image)

	d := Docker{R: ExecRunner{}, Limits: Limits{Memory: "64m", CPUs: "0.5", Pids: 64}, Stack: stack}
	if err := d.EnsureNetwork(ctx, network); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if _, err := d.Run(ctx, RunSpec{Image: image, Name: n, Network: network, Cmd: []string{"sleep", "60"},
			Labels: map[string]string{"cp.serviceId": "svcit" + suffix}}); err != nil {
			t.Fatal(err)
		}
	}
	// SEC-6: the sweep's filter does not see them; compose labels are empty.
	if out := docker("ps", "-a", "-q", "--filter", "label="+LabelOneShot+"=true", "--filter", "label="+LabelStack+"="+stack); out != "" {
		t.Fatalf("a tenant container matches the startup sweep filter: %s", out)
	}
	if n, err := d.SweepOneShots(ctx); err != nil || n != 0 {
		t.Fatalf("sweep removed %d (%v)", n, err)
	}
	labels := docker("inspect", "-f", `{{index .Config.Labels "cp.oneshot"}}|{{index .Config.Labels "cp.stack"}}|{{index .Config.Labels "com.docker.compose.project"}}|{{index .Config.Labels "com.docker.compose.service"}}`, names[0])
	if labels != "|||" {
		t.Fatalf("labels %q", labels)
	}

	// SEC-3: each container has one anonymous volume for /data.
	vol := func(name string) string {
		return docker("inspect", "-f", `{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}`, name)
	}
	keep, drop := vol(names[0]), vol(names[1])
	if keep == "" || drop == "" {
		t.Fatalf("no anonymous volumes: %q %q", keep, drop)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", "-f", keep, drop).Run() }) // #nosec G204
	if err := d.Remove(ctx, names[0]); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveWithVolumes(ctx, names[1]); err != nil {
		t.Fatal(err)
	}
	if exec.Command("docker", "volume", "inspect", keep).Run() != nil { // #nosec G204
		t.Fatal("Remove took the anonymous volume (it must keep it: Node-era recovery)")
	}
	if exec.Command("docker", "volume", "inspect", drop).Run() == nil { // #nosec G204
		t.Fatal("RemoveWithVolumes left the anonymous volume")
	}
}
