package workflows

import (
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// TestImageServiceRealDocker (Plan 4 P2-7) pulls, runs and health-checks
// two small public images with the real activities and real Docker:
// nginx:alpine with targetPort 80, and traefik/whoami without a target port
// (it ignores PORT=8080 and listens on 80: discovery finds it). It needs
// Docker, the network (Docker Hub) and busybox:1.36 (the probe image)
// locally. Every container and network it creates is named after the fresh
// deployment id and removed by exact name; pulled images are kept.
func TestImageServiceRealDocker(t *testing.T) {
	if testing.Short() {
		t.Skip("real Docker and Docker Hub: skipped under -short")
	}
	// busybox:1.36 is the probe image; registry:2 the throwaway
	// authenticated internal registry the open-registry check asks (P2-7 fix
	// round, SEC-1).
	needLocalImages(t, "busybox:1.36", "registry:2")
	reg := startRegistry(t, true)
	clients := newTestClients(t, reg, reg.User, reg.Password)
	for _, c := range []struct {
		image  string
		target *int
		want   int
	}{
		{"nginx:alpine", ptrInt(80), 80},
		{"traefik/whoami", nil, 80},
	} {
		t.Run(c.image, func(t *testing.T) {
			e := newEnv(t)
			e.acts.Resolver = net.DefaultResolver
			e.acts.Docker = runtime.Docker{R: runtime.ExecRunner{}, Limits: runtime.Limits{Memory: "256m", CPUs: "0.5", Pids: 256},
				ProbeImage: "busybox:1.36", Clients: clients}
			e.acts.Cfg.RegistryHost = reg.Host
			e.acts.Cfg.HealthTimeout, e.acts.Cfg.HealthInterval, e.acts.Cfg.DiscoverAfter = 60*time.Second, time.Second, 2*time.Second
			j := e.job(t, store.TypeImage)
			network := "cp-e2eimg-" + j.DeploymentID
			run := func(args ...string) string {
				out, err := exec.Command("docker", args...).CombinedOutput() // #nosec G204 -- fixed docker subcommands
				if err != nil {
					t.Fatalf("docker %v: %v\n%s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			run("network", "create", network)
			t.Cleanup(func() {
				_ = exec.Command("docker", "rm", "-f", ContainerName(j.DeploymentID)).Run() // #nosec G204
				_ = exec.Command("docker", "network", "rm", network).Run()                  // #nosec G204
			})

			val, err := e.run(t, e.acts.PullImage, PullInput{DeploymentID: j.DeploymentID, ServiceID: j.ServiceID, Image: c.image})
			if err != nil {
				t.Fatalf("pull: %v", err)
			}
			var pulled PullOutput
			mustT(t, val.Get(&pulled))
			if !strings.Contains(pulled.Image, "@sha256:") {
				t.Fatalf("not pinned: %q", pulled.Image)
			}
			j.Image = &pulled.Image
			j.Settings.TargetPort = c.target
			val, err = e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: network})
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			var res RunResult
			mustT(t, val.Get(&res))
			wait := WaitInput{Network: network, Host: res.ContainerName, Port: res.ContainerPort, Discover: c.target == nil,
				DeploymentID: j.DeploymentID, ServiceID: j.ServiceID}
			val, err = e.run(t, e.acts.WaitHealthy, wait)
			if err != nil {
				t.Fatalf("health: %v\n%s", err, e.logBuf.String())
			}
			var wr WaitResult
			mustT(t, val.Get(&wr))
			if wr.Port != c.want {
				t.Fatalf("answered on %d, want %d", wr.Port, c.want)
			}
			if got := run("inspect", "-f", "{{.Config.Image}}", res.ContainerName); got != pulled.Image {
				t.Fatalf("container runs %q, want the pinned %q", got, pulled.Image)
			}
		})
	}
}

func ptrInt(n int) *int { return &n }
