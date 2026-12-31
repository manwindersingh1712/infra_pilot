package runtime_test

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/workflows"
)

// Plan 4 P2-4: real-Docker checks of the managed Postgres and MySQL specs
// RunContainer builds (the Plan 1 Task 23 method used for Mongo): start,
// write a row, restart the container and redeploy a new one on the same
// volume, the row survives; no anonymous volume; a connection without the
// password is refused. Skipped under -short and without a daemon.

type sqlCase struct {
	typ      string
	password string
	// client runs a SQL statement from a one-shot client container on the
	// network, over TCP, with or without the password (passed through the
	// environment, never argv).
	client func(network, host, sql string, withPassword bool) *exec.Cmd
}

func sqlCases(suffix string) []sqlCase {
	pw := "p24-" + suffix
	return []sqlCase{
		{typ: store.TypePostgres, password: pw, client: func(network, host, sql string, with bool) *exec.Cmd {
			args := []string{"run", "--rm", "--network", network}
			if with {
				args = append(args, "-e", "PGPASSWORD")
			}
			args = append(args, "postgres:16", "psql", "-h", host, "-U", "postgres", "-d", "app", "-w", "-tA", "-v", "ON_ERROR_STOP=1", "-c", sql)
			c := exec.Command("docker", args...)
			c.Env = append(os.Environ(), "PGPASSWORD="+pw)
			return c
		}},
		{typ: store.TypeMySQL, password: pw, client: func(network, host, sql string, with bool) *exec.Cmd {
			args := []string{"run", "--rm", "--network", network}
			if with {
				args = append(args, "-e", "MYSQL_PWD")
			}
			args = append(args, "mysql:8.4", "mysql", "-h", host, "-uroot", "-N", "-B", "app", "-e", sql)
			c := exec.Command("docker", args...)
			c.Env = append(os.Environ(), "MYSQL_PWD="+pw)
			return c
		}},
	}
}

// waitReady waits for the TCP probe and then the image's ready command, as
// WaitHealthy does.
func (d realDocker) waitReady(t *testing.T, typ, network, host string) {
	t.Helper()
	m := workflows.Managed[typ]
	d.waitProbe(t, network, host, m.Port)
	var err error
	for range 90 {
		if err = d.Exec(d.ctx, host, m.ReadyCmd); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("%s ready command: %v", typ, err)
}

func runSQL(t *testing.T, c sqlCase, network, host, sql string) string {
	t.Helper()
	var out []byte
	var err error
	// Right after a restart the server may still refuse for a moment.
	for range 10 {
		if out, err = c.client(network, host, sql, true).CombinedOutput(); err == nil {
			return strings.TrimSpace(string(out))
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("%s: %q: %v: %s", c.typ, sql, err, out)
	return ""
}

func mounts(t *testing.T, d realDocker, container string) []string {
	t.Helper()
	out, err := exec.CommandContext(d.ctx, "docker", "inspect", "-f",
		`{{range .Mounts}}{{.Type}} {{.Name}} {{.Destination}}{{"\n"}}{{end}}`, container).Output()
	if err != nil {
		t.Fatal(err)
	}
	var mounts []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l != "" {
			mounts = append(mounts, l)
		}
	}
	return mounts
}

func TestP24ManagedSQLPersistsAndRequiresPassword(t *testing.T) {
	for _, c := range sqlCases("") {
		t.Run(c.typ, func(t *testing.T) {
			d := newRealDocker(t)
			c = sqlCases(d.suffix)[slices.IndexFunc(sqlCases(""), func(x sqlCase) bool { return x.typ == c.typ })]
			m := workflows.Managed[c.typ]
			network, volume := "p24-"+c.typ+"-net-"+d.suffix, "p24-"+c.typ+"-vol-"+d.suffix
			first, second := "p24-"+c.typ+"-a-"+d.suffix, "p24-"+c.typ+"-b-"+d.suffix
			d.cleanup(t, []string{first, second}, volume, network)
			d.ensureImage(t, m.Image)
			if err := d.EnsureNetwork(d.ctx, network); err != nil {
				t.Fatal(err)
			}
			if err := d.CreateVolume(d.ctx, volume); err != nil {
				t.Fatal(err)
			}
			env := map[string]string{m.PasswordEnv: c.password}

			if _, err := d.Run(d.ctx, managedSpec(c.typ, first, network, volume, env)); err != nil {
				t.Fatal(err)
			}
			// The ready command (no password for MySQL, review SEC-1) exits
			// non-zero while the first start is still initialising.
			if err := d.Exec(d.ctx, first, m.ReadyCmd); err == nil {
				t.Fatalf("%s: ready command succeeded right after the first start", c.typ)
			}
			d.waitReady(t, c.typ, network, first)
			runSQL(t, c, network, first, "CREATE TABLE p24 (v VARCHAR(20)); INSERT INTO p24 VALUES ('kept');")

			// No anonymous volume: the image's VOLUME is DataDir, so the
			// container has one mount, the named volume.
			want := []string{"volume " + volume + " " + m.DataDir}
			if got := mounts(t, d, first); !slices.Equal(got, want) {
				t.Fatalf("mounts = %q, want %q", got, want)
			}

			// Without the password: refused.
			if out, err := c.client(network, first, "SELECT 1;", false).CombinedOutput(); err == nil {
				t.Fatalf("a connection without the password succeeded: %s", out)
			}

			// Restart the same container: the row survives.
			if out, err := exec.CommandContext(d.ctx, "docker", "restart", first).CombinedOutput(); err != nil {
				t.Fatalf("restart: %v: %s", err, out)
			}
			d.waitReady(t, c.typ, network, first)
			if got := runSQL(t, c, network, first, "SELECT v FROM p24;"); got != "kept" {
				t.Fatalf("after restart: %q", got)
			}

			// Redeploy: a new container on the same volume (the old one goes
			// first, as RetirePrevious does for managed databases).
			if err := d.Remove(d.ctx, first); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Run(d.ctx, managedSpec(c.typ, second, network, volume, env)); err != nil {
				t.Fatal(err)
			}
			d.waitReady(t, c.typ, network, second)
			time.Sleep(5 * time.Second) // a crash loop shows up within this window
			if running, err := d.IsRunning(d.ctx, second); err != nil || !running {
				t.Fatalf("redeploy not running: running=%v err=%v", running, err)
			}
			if got := runSQL(t, c, network, second, "SELECT v FROM p24;"); got != "kept" {
				t.Fatalf("after redeploy: %q", got)
			}
			if got := mounts(t, d, second); !slices.Equal(got, []string{"volume " + volume + " " + m.DataDir}) {
				t.Fatalf("redeploy mounts = %q", got)
			}
		})
	}
}
