package runtime_test

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/runtime"
)

// Real docker: exit 0, exit 1, a crash loop, a running and a removed
// container, in one inspect call.
func TestInspectContainersRealDocker(t *testing.T) {
	if testing.Short() {
		t.Skip("needs docker")
	}
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skip("docker is not running")
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	start := func(name string, args ...string) string {
		t.Helper()
		full := "csobs-" + name + "-" + suffix
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", full).Run() })
		out, err := exec.Command("docker", append([]string{"run", "-d", "--name", full, "--network", "none"}, args...)...).Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return strings.TrimSpace(string(out))
	}
	const image = "busybox:1.36"
	zero := start("zero", image, "true")
	one := start("one", image, "false")
	loop := start("loop", "--restart", "on-failure:50", image, "sh", "-c", "exit 3")
	up := start("up", image, "sleep", "300")
	gone := start("gone", image, "sleep", "300")
	if err := exec.Command("docker", "rm", "-f", gone).Run(); err != nil {
		t.Fatal(err)
	}
	ids := []string{zero, one, loop, up, gone}
	want := map[string]string{zero: "exited 0", one: "exited 1", loop: "restarting 3", up: "running", gone: "missing"}
	var last map[string]string
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		got, skipped, err := runtime.Docker{R: runtime.ExecRunner{}}.InspectContainers(t.Context(), ids)
		if err != nil || len(skipped) != 0 {
			t.Fatalf("skipped %v err %v", skipped, err)
		}
		last = map[string]string{}
		for id, o := range got {
			last[id] = o.State
			if o.ExitCode != nil {
				last[id] += fmt.Sprintf(" %d", *o.ExitCode)
			}
		}
		if fmt.Sprint(last) == fmt.Sprint(want) {
			return
		}
	}
	t.Fatalf("got %v\nwant %v", last, want)
}
