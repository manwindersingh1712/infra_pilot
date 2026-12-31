package runtime

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Plan 4 P2-3: <slug>.internal on a real project network. A busybox app
// answers at http://api.internal:8080 from another container on its network;
// a container on another project's network cannot resolve it. A renamed
// service that was not redeployed, and a deleted one whose container is still
// running, lose the domain to the new holder (ReleaseAlias) and keep their
// svc-<id>. A redeploy of the same service releases nothing. Skipped under
// -short and without docker or busybox:1.36 (never pulls).
func TestDockerIntegrationPrivateDomain(t *testing.T) {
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

	sfx := fmt.Sprintf("%d", time.Now().UnixNano())
	net1, net2 := "cp-it-pd1-"+sfx, "cp-it-pd2-"+sfx
	svc := func(c string) string { return strings.Repeat(c, 25) } // cuid-shaped service ids
	var names []string
	t.Cleanup(func() {
		for _, n := range names {
			if out, err := exec.Command("docker", "rm", "-f", "-v", n).CombinedOutput(); err != nil {
				t.Logf("cleanup rm %s: %v: %s", n, err, out)
			}
		}
		for _, n := range []string{net1, net2} {
			if out, err := exec.Command("docker", "network", "rm", n).CombinedOutput(); err != nil {
				t.Logf("cleanup network rm %s: %v: %s", n, err, out)
			}
		}
	})
	d := Docker{R: ExecRunner{}, Limits: Limits{Memory: "64m", CPUs: "0.5", Pids: 64}, ProbeImage: "busybox:1.36"}
	for _, n := range []string{net1, net2} {
		if err := d.EnsureNetwork(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	// run starts a "deployment" of service id answering body on 8080.
	run := func(name, id, body string, aliases ...string) {
		t.Helper()
		names = append(names, name)
		if _, err := d.Run(ctx, RunSpec{
			Image: "busybox:1.36", Name: name, Network: net1,
			Aliases: append([]string{"svc-" + id}, aliases...),
			Labels:  map[string]string{"cp.test": "integration", "cp.serviceId": id},
			Cmd:     []string{"sh", "-c", "mkdir -p /tmp/w && echo " + body + " > /tmp/w/index.html && exec httpd -f -p 8080 -h /tmp/w"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// get fetches url from a throwaway client on network; "" when it fails.
	get := func(network, url string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", network, "busybox:1.36",
			"wget", "-T", "3", "-qO-", url).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	// want polls until url answers body on net1 (httpd needs a moment to start).
	want := func(url, body string) {
		t.Helper()
		var got string
		for range 20 {
			if got = get(net1, url); got == body {
				return
			}
			time.Sleep(300 * time.Millisecond)
		}
		t.Fatalf("%s answered %q, want %q", url, got, body)
	}
	release := func(keep string) []string {
		t.Helper()
		got, err := d.ReleaseAlias(ctx, net1, "api.internal", keep)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// 1. Two containers on one project network: the other one reaches it.
	a := "cp-it-pda-" + sfx
	if got := release(svc("a")); len(got) != 0 {
		t.Fatalf("released %v on an empty network", got)
	}
	run(a, svc("a"), "from-a", "api.internal")
	want("http://api.internal:8080/", "from-a")
	// Another project's network cannot resolve it.
	if got := get(net2, "http://api.internal:8080/"); got != "" {
		t.Fatalf("api.internal answered %q from another project's network", got)
	}

	// 2. Rename without redeploy: service a is renamed (its container still
	// holds api.internal); a new service b takes the slug "api" and deploys.
	b := "cp-it-pdb-" + sfx
	if got := release(svc("b")); len(got) != 1 {
		t.Fatalf("released %v, want service a's container", got)
	}
	run(b, svc("b"), "from-b", "api.internal")
	for range 5 { // never the stale holder (no round-robin)
		want("http://api.internal:8080/", "from-b")
	}
	want("http://svc-"+svc("a")+":8080/", "from-a") // a keeps svc-<id>

	// 3. Delete then recreate: service b is deleted (its teardown has not
	// removed the container yet); a new service c named "api" deploys.
	c1 := "cp-it-pdc1-" + sfx
	if got := release(svc("c")); len(got) != 1 {
		t.Fatalf("released %v, want service b's container", got)
	}
	run(c1, svc("c"), "from-c1", "api.internal")
	for range 5 {
		want("http://api.internal:8080/", "from-c1")
	}
	want("http://svc-"+svc("b")+":8080/", "from-b")

	// 4. A redeploy of c keeps its previous container's domain until it is
	// retired (like svc-<id>), so nothing is released.
	if got := release(svc("c")); len(got) != 0 {
		t.Fatalf("released %v for the service's own container", got)
	}
}
