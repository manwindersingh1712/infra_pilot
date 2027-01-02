package config

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

var validKey = base64.StdEncoding.EncodeToString(make([]byte, 32))

// mustLoad fails the test if Load returns an error.
func mustLoad(t *testing.T, m map[string]string) Config {
	t.Helper()
	c, err := Load(env(m))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func TestLoadAppliesDefaults(t *testing.T) {
	c := mustLoad(t, map[string]string{"DATABASE_URL": "postgres://x"})
	checks := []struct {
		name      string
		got, want any
	}{
		{"AppEnv", c.AppEnv, "production"},
		{"LogFormat", c.LogFormat, "text"},
		{"APIPort", c.APIPort, "8080"},
		{"APIMetricsAddr", c.APIMetricsAddr, "127.0.0.1:9090"},
		{"WorkerMetricsAddr", c.WorkerMetricsAddr, "127.0.0.1:9091"},
		{"TemporalHostPort", c.TemporalHostPort, "localhost:7233"},
		{"TemporalNamespace", c.TemporalNamespace, "default"},
		{"RedisURL", c.RedisURL, "redis://localhost:6379"},
		{"ClickHouseURL", c.ClickHouseURL, "http://localhost:8123"},
		{"ClickHouseUser", c.ClickHouseUser, "default"},
		{"RegistryHost", c.RegistryHost, "localhost:5001"},
		{"BuildWorkdir", c.BuildWorkdir, "/tmp/cp-builds"},
		{"BuilderName", c.BuilderName, "cp-builder"},
		{"BuilderMemory", c.BuilderMemory, "2g"},
		{"BuilderCPUs", c.BuilderCPUs, 2},
		{"BuilderIdle", c.BuilderIdle, 30 * time.Minute},
		{"BuilderMax", c.BuilderMax, 4},
		{"ContainerMemory", c.ContainerMemory, "512m"},
		{"ContainerCPUs", c.ContainerCPUs, "0.5"},
		{"ContainerPids", c.ContainerPids, 256},
		{"DefaultContainerPort", c.DefaultContainerPort, 3080},
		{"ExposeManagedPorts", c.ExposeManagedPorts, false},
		{"PortRangeStart", c.PortRangeStart, 20000},
		{"PortRangeEnd", c.PortRangeEnd, 20100},
		{"LegacyVolumeRoot", c.LegacyVolumeRoot, "/tmp/cp-volumes"},
		{"ProbeImage", c.ProbeImage, "busybox:1.36"},
		{"HealthTimeout", c.HealthTimeout, 60 * time.Second},
		{"BuildTimeout", c.BuildTimeout, 20 * time.Minute},
		{"MaxRepoBytes", c.MaxRepoBytes, int64(500 << 20)},
		{"NginxPort", c.NginxPort, "80"},
		{"NginxRoutesDir", c.NginxRoutesDir, "infra/nginx/conf.d/routes"},
		{"NginxContainer", c.NginxContainer, "cp_nginx"},
		{"ServiceBaseDomain", c.ServiceBaseDomain, "localhost"},
		{"CORSOrigins", strings.Join(c.CORSOrigins, ","), "http://localhost:5173"},
		{"IsDevelopment", c.IsDevelopment(), false},
	}
	for _, ck := range checks {
		if ck.got != ck.want {
			t.Errorf("%s = %v, want %v", ck.name, ck.got, ck.want)
		}
	}
}

// The activity timeout is a fixed 11 minutes, so the probe deadline is capped at 10.
func TestLoadAcceptsHealthTimeoutAtTheCap(t *testing.T) {
	if c := mustLoad(t, map[string]string{"DATABASE_URL": "postgres://x", "HEALTH_TIMEOUT_SECONDS": "600"}); c.HealthTimeout != 600*time.Second {
		t.Fatalf("HealthTimeout = %s", c.HealthTimeout)
	}
}

func TestLoadReadsOverrides(t *testing.T) {
	c := mustLoad(t, map[string]string{
		"DATABASE_URL": " postgres://x ", "NODE_ENV": "production", "LOG_FORMAT": "json",
		"REGISTRY_HOST": "localhost:5001", "CORS_ORIGINS": "https://a.test, https://b.test",
		"HEALTH_TIMEOUT_SECONDS": " 90 ", "ENV_ENCRYPTION_KEY": validKey + "\n",
		"JWT_SECRET": "  s  ", "CLICKHOUSE_PASSWORD": " pw ", "CONTAINER_PIDS": "100",
		"BUILD_TIMEOUT": " 15m ", "MAX_REPO_BYTES": " 2147483648 ",
	})
	checks := []struct {
		name      string
		got, want any
	}{
		{"AppEnv", c.AppEnv, "production"},
		{"LogFormat", c.LogFormat, "json"},
		{"RegistryHost", c.RegistryHost, "localhost:5001"},
		{"ExposeManagedPorts", c.ExposeManagedPorts, false},
		{"HealthTimeout", c.HealthTimeout, 90 * time.Second},
		{"EnvEncryptionKey length", len(c.EnvEncryptionKey), 32},
		{"CORSOrigins", strings.Join(c.CORSOrigins, ","), "https://a.test,https://b.test"},
		{"DatabaseURL (trimmed)", c.DatabaseURL, "postgres://x"},
		{"JWTSecret (trimmed)", c.JWTSecret, "s"},
		{"ClickHousePassword (not trimmed)", c.ClickHousePassword, " pw "},
		{"ContainerPids", c.ContainerPids, 100},
		{"BuildTimeout", c.BuildTimeout, 15 * time.Minute},
		{"MaxRepoBytes", c.MaxRepoBytes, int64(2 << 30)},
	}
	for _, ck := range checks {
		if ck.got != ck.want {
			t.Errorf("%s = %v, want %v", ck.name, ck.got, ck.want)
		}
	}
}

func TestAppEnv(t *testing.T) {
	cases := []struct {
		name        string
		env         map[string]string
		wantDev     bool
		wantExposed bool
	}{
		{"unset means production", map[string]string{}, false, false},
		{"APP_ENV=development", map[string]string{"APP_ENV": "development"}, true, true},
		{"NODE_ENV=development (Node .env)", map[string]string{"NODE_ENV": "development"}, true, true},
		{"APP_ENV wins over NODE_ENV", map[string]string{"APP_ENV": "development", "NODE_ENV": "production"}, true, true},
		{"APP_ENV=production wins", map[string]string{"APP_ENV": "production", "NODE_ENV": "development"}, false, false},
		{"dev can turn exposure off", map[string]string{"APP_ENV": "development", "EXPOSE_MANAGED_PORTS": "false"}, true, false},
	}
	for _, tc := range cases {
		tc.env["DATABASE_URL"] = "x"
		c := mustLoad(t, tc.env)
		if c.IsDevelopment() != tc.wantDev || c.ExposeManagedPorts != tc.wantExposed {
			t.Errorf("%s: IsDevelopment=%v ExposeManagedPorts=%v, want %v %v",
				tc.name, c.IsDevelopment(), c.ExposeManagedPorts, tc.wantDev, tc.wantExposed)
		}
	}
}

// Plan 4 Task 7 SEC-5: build logs default on in development only, can be
// turned off there, and default off elsewhere.
func TestBuildLogsDefault(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"unset":           {map[string]string{}, false},
		"production":      {map[string]string{"APP_ENV": "production"}, false},
		"development":     {map[string]string{"APP_ENV": "development"}, true},
		"development off": {map[string]string{"APP_ENV": "development", "BUILD_LOGS": "false"}, false},
		"production off":  {map[string]string{"APP_ENV": "production", "BUILD_LOGS": "false"}, false},
	} {
		tc.env["DATABASE_URL"] = "x"
		if c := mustLoad(t, tc.env); c.BuildLogs != tc.want {
			t.Errorf("%s: BuildLogs = %v, want %v", name, c.BuildLogs, tc.want)
		}
	}
}

func TestCORSOriginFallback(t *testing.T) {
	c := mustLoad(t, map[string]string{"DATABASE_URL": "x", "CORS_ORIGIN": "https://old.test"})
	if got := strings.Join(c.CORSOrigins, ","); got != "https://old.test" {
		t.Errorf("CORS_ORIGIN fallback: got %q", got)
	}
	c = mustLoad(t, map[string]string{"DATABASE_URL": "x", "CORS_ORIGIN": "https://old.test", "CORS_ORIGINS": "https://new.test"})
	if got := strings.Join(c.CORSOrigins, ","); got != "https://new.test" {
		t.Errorf("CORS_ORIGINS must win: got %q", got)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"missing DATABASE_URL", map[string]string{}, "missing required env: DATABASE_URL"},
		{"whitespace DATABASE_URL", map[string]string{"DATABASE_URL": "  "}, "missing required env: DATABASE_URL"},
		{"non-integer container port", map[string]string{"DEFAULT_CONTAINER_PORT": "abc"}, "DEFAULT_CONTAINER_PORT must be an integer"},
		{"container port 0", map[string]string{"DEFAULT_CONTAINER_PORT": "0"}, "DEFAULT_CONTAINER_PORT must be an integer"},
		{"container port 65536", map[string]string{"DEFAULT_CONTAINER_PORT": "65536"}, "DEFAULT_CONTAINER_PORT must be an integer"},
		{"range start 0", map[string]string{"DATA_PLANE_PORT_RANGE_START": "0"}, "DATA_PLANE_PORT_RANGE_START must be an integer"},
		{"range end 70000", map[string]string{"DATA_PLANE_PORT_RANGE_END": "70000"}, "DATA_PLANE_PORT_RANGE_END must be an integer"},
		{"range start > end", map[string]string{"DATA_PLANE_PORT_RANGE_START": "30000", "DATA_PLANE_PORT_RANGE_END": "20000"}, "must not be greater than DATA_PLANE_PORT_RANGE_END"},
		{"health timeout 0", map[string]string{"HEALTH_TIMEOUT_SECONDS": "0"}, "HEALTH_TIMEOUT_SECONDS must be an integer from 1 to 600"},
		{"health timeout -5", map[string]string{"HEALTH_TIMEOUT_SECONDS": "-5"}, "HEALTH_TIMEOUT_SECONDS must be an integer from 1 to 600"},
		{"health timeout too big", map[string]string{"HEALTH_TIMEOUT_SECONDS": "99999999999999"}, "HEALTH_TIMEOUT_SECONDS must be an integer from 1 to 600"},
		{"health timeout 601", map[string]string{"HEALTH_TIMEOUT_SECONDS": "601"}, "HEALTH_TIMEOUT_SECONDS must be an integer from 1 to 600"},
		{"build timeout text", map[string]string{"BUILD_TIMEOUT": "soon"}, "BUILD_TIMEOUT must be a duration from 1m0s to 25m0s"},
		{"build timeout bare number", map[string]string{"BUILD_TIMEOUT": "20"}, "BUILD_TIMEOUT must be a duration from 1m0s to 25m0s"},
		{"build timeout too short", map[string]string{"BUILD_TIMEOUT": "30s"}, "BUILD_TIMEOUT must be a duration from 1m0s to 25m0s"},
		{"build timeout past StartToClose", map[string]string{"BUILD_TIMEOUT": "26m"}, "BUILD_TIMEOUT must be a duration from 1m0s to 25m0s"},
		{"max repo bytes text", map[string]string{"MAX_REPO_BYTES": "500m"}, "MAX_REPO_BYTES must be a number of bytes from 1048576 to 1099511627776"},
		{"max repo bytes too small", map[string]string{"MAX_REPO_BYTES": "1048575"}, "MAX_REPO_BYTES must be a number of bytes from 1048576 to 1099511627776"},
		{"max repo bytes too large", map[string]string{"MAX_REPO_BYTES": "1099511627777"}, "MAX_REPO_BYTES must be a number of bytes from 1048576 to 1099511627776"},
		{"max repo bytes negative", map[string]string{"MAX_REPO_BYTES": "-1"}, "MAX_REPO_BYTES must be a number of bytes from 1048576 to 1099511627776"},
		{"pids 0 (unlimited)", map[string]string{"CONTAINER_PIDS": "0"}, "CONTAINER_PIDS must be an integer"},
		{"pids -1 (unlimited)", map[string]string{"CONTAINER_PIDS": "-1"}, "CONTAINER_PIDS must be an integer"},
		{"builder idle too short", map[string]string{"BUILDER_IDLE": "30s"}, "BUILDER_IDLE must be a duration from 1m0s to 24h0m0s"},
		{"builder idle bare number", map[string]string{"BUILDER_IDLE": "30"}, "BUILDER_IDLE must be a duration from 1m0s to 24h0m0s"},
		{"builder idle too long", map[string]string{"BUILDER_IDLE": "25h"}, "BUILDER_IDLE must be a duration from 1m0s to 24h0m0s"},
		{"builder max 0", map[string]string{"BUILDER_MAX": "0"}, "BUILDER_MAX must be an integer"},
		{"builder max 65", map[string]string{"BUILDER_MAX": "65"}, "BUILDER_MAX must be an integer"},
		{"builder cpus 0", map[string]string{"BUILDER_CPUS": "0"}, "BUILDER_CPUS must be an integer"},
		{"container cpus 0 (unlimited)", map[string]string{"CONTAINER_CPUS": "0"}, "CONTAINER_CPUS must be a number of CPUs"},
		{"container cpus over 1024", map[string]string{"CONTAINER_CPUS": "2000"}, "CONTAINER_CPUS must be a number of CPUs greater than 0 and at most 1024"},
		{"container cpus text", map[string]string{"CONTAINER_CPUS": "half"}, "CONTAINER_CPUS must be a number of CPUs"},
		{"container memory 0 (unlimited)", map[string]string{"CONTAINER_MEMORY": "0"}, "CONTAINER_MEMORY must be a positive size"},
		{"container memory unit", map[string]string{"CONTAINER_MEMORY": "512mb"}, "CONTAINER_MEMORY must be a positive size"},
		{"builder memory", map[string]string{"BUILDER_MEMORY": "-1"}, "BUILDER_MEMORY must be a positive size"},
		{"api port text", map[string]string{"API_PORT": "http"}, "API_PORT must be a port"},
		{"nginx port 0", map[string]string{"NGINX_PORT": "0"}, "NGINX_PORT must be a port"},
		{"non-boolean expose", map[string]string{"EXPOSE_MANAGED_PORTS": "maybe"}, "EXPOSE_MANAGED_PORTS must be true or false"},
		{"expose in production", map[string]string{"APP_ENV": "production", "EXPOSE_MANAGED_PORTS": "true"}, "EXPOSE_MANAGED_PORTS=true is not allowed when APP_ENV=production"},
		{"expose with env unset", map[string]string{"EXPOSE_MANAGED_PORTS": "true"}, "EXPOSE_MANAGED_PORTS=true is not allowed when APP_ENV=production"},
		{"build logs in production", map[string]string{"APP_ENV": "production", "BUILD_LOGS": "true"}, "BUILD_LOGS=true is allowed only with APP_ENV=development until the host egress firewall exists (backlog FS-6)"},
		{"build logs in staging", map[string]string{"APP_ENV": "staging", "BUILD_LOGS": "true"}, "BUILD_LOGS=true is allowed only with APP_ENV=development"},
		{"build logs with env unset", map[string]string{"BUILD_LOGS": "true"}, "BUILD_LOGS=true is allowed only with APP_ENV=development"},
		{"non-boolean build logs", map[string]string{"BUILD_LOGS": "yes"}, "BUILD_LOGS must be true or false"},
		{"unknown APP_ENV", map[string]string{"APP_ENV": "prod"}, "APP_ENV (or NODE_ENV) must be one of development, production"},
		{"unknown NODE_ENV", map[string]string{"NODE_ENV": "test"}, "APP_ENV (or NODE_ENV) must be one of development, production"},
		{"unknown LOG_FORMAT", map[string]string{"LOG_FORMAT": "logfmt"}, "LOG_FORMAT must be one of text, json"},
		{"wildcard CORS", map[string]string{"CORS_ORIGINS": "https://a.test,*"}, "* is not allowed"},
		{"short encryption key", map[string]string{"ENV_ENCRYPTION_KEY": base64.StdEncoding.EncodeToString([]byte("short"))}, "ENV_ENCRYPTION_KEY must decode to 32 bytes, got 5"},
		{"non-base64 encryption", map[string]string{"ENV_ENCRYPTION_KEY": "%%%"}, "ENV_ENCRYPTION_KEY must be base64"},
	}
	for _, tc := range cases {
		if _, ok := tc.env["DATABASE_URL"]; !ok && tc.name != "missing DATABASE_URL" {
			tc.env["DATABASE_URL"] = "x"
		}
		_, err := Load(env(tc.env))
		if err == nil {
			t.Errorf("%s: expected an error", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("%s: error %q does not contain %q", tc.name, err, tc.wantMsg)
		}
	}
}

func TestRequireWorker(t *testing.T) {
	c := mustLoad(t, map[string]string{"DATABASE_URL": "x"})
	if err := c.RequireWorker(); err == nil || !strings.Contains(err.Error(), "ENV_ENCRYPTION_KEY is required") {
		t.Fatalf("missing key: got %v", err)
	}
	c = mustLoad(t, map[string]string{"DATABASE_URL": "x", "ENV_ENCRYPTION_KEY": validKey})
	if err := c.RequireWorker(); err != nil {
		t.Fatal(err)
	}
}

func TestRequireAPI(t *testing.T) {
	strong := strings.Repeat("k", 32)
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string // "" means no error
	}{
		{"missing key", map[string]string{"JWT_SECRET": strong}, "ENV_ENCRYPTION_KEY is required"},
		{"missing secret", map[string]string{"ENV_ENCRYPTION_KEY": validKey}, "JWT_SECRET is required"},
		{"whitespace secret", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "   "}, "JWT_SECRET is required"},
		{"production short", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "s"}, "at least 32 bytes"},
		{"production dev placeholder", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "dev-secret-change-me"}, "placeholder"},
		{"production example placeholder", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "generate-with-openssl-rand-base64-32"}, "placeholder"},
		{"production strong", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strong, "CORS_ORIGINS": "https://ui.test"}, ""},
		{"production without CORS_ORIGINS", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strong}, "CORS_ORIGINS is required when APP_ENV=production"},
		{"production blank CORS_ORIGINS", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strong, "CORS_ORIGINS": "  ", "CORS_ORIGIN": " "}, "CORS_ORIGINS is required when APP_ENV=production"},
		{"NODE_ENV=production without CORS_ORIGINS", map[string]string{"NODE_ENV": "production", "ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strong}, "CORS_ORIGINS is required when APP_ENV=production"},
		{"production with the legacy CORS_ORIGIN", map[string]string{"ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": strong, "CORS_ORIGIN": "https://ui.test"}, ""},
		{"development placeholder ok", map[string]string{"APP_ENV": "development", "ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "dev-secret-change-me"}, ""},
		{"development short ok", map[string]string{"APP_ENV": "development", "ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "s"}, ""},
	}
	for _, tc := range cases {
		tc.env["DATABASE_URL"] = "x"
		err := mustLoad(t, tc.env).RequireAPI()
		switch {
		case tc.wantMsg == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.wantMsg != "" && (err == nil || !strings.Contains(err.Error(), tc.wantMsg)):
			t.Errorf("%s: error %v does not contain %q", tc.name, err, tc.wantMsg)
		}
	}
}

func TestSecretsNeverPrinted(t *testing.T) {
	secrets := map[string]string{
		"jwt":        "jwt-secret-value-0123456789abcdefghij",
		"key":        validKey,
		"dbPassword": "dbpass123",
		"redis":      "redispass456",
		"clickhouse": "chpass789",
	}
	c := mustLoad(t, map[string]string{
		"DATABASE_URL":        "postgresql://cp:" + secrets["dbPassword"] + "@db:5432/cp",
		"REDIS_URL":           "redis://:" + secrets["redis"] + "@redis:6379",
		"JWT_SECRET":          secrets["jwt"],
		"ENV_ENCRYPTION_KEY":  secrets["key"],
		"CLICKHOUSE_PASSWORD": secrets["clickhouse"],
	})
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("config", "cfg", c)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "cfg", c)
	fmt.Fprintf(&buf, "%v %+v %s", c, c, c)
	out := buf.String()
	for name, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("%s secret leaked: %s", name, out)
		}
	}
	for _, want := range []string{"appEnv", "production", "jwtSecretSet", "db:5432"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q: %s", want, out)
		}
	}
}

func TestRedactURLMasksQueryValues(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"http://ch:8123/?password=SECRET&user=a", "http://ch:8123/?password=xxxxx&user=xxxxx"},
		{"postgresql://u:pw@db:5432/x?sslpassword=SECRET&sslmode=disable#frag", "postgresql://u:xxxxx@db:5432/x?sslpassword=xxxxx&sslmode=xxxxx"},
		{"redis://:pw@r:6379/0", "redis://:xxxxx@r:6379/0"},
		{"", ""},
		{"http://a b/%zz", "[unparseable]"},
	} {
		got := redactURL(c.in)
		if got != c.want {
			t.Errorf("redactURL(%q) = %q, want %q", c.in, got, c.want)
		}
		if strings.Contains(got, "SECRET") {
			t.Errorf("secret leaked: %q", got)
		}
	}
}

func TestTrustedProxies(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    []string
		wantErr string
	}{
		{"unset means none", "", nil, ""},
		{"blank means none", "  , ", nil, ""},
		{"cidr", "172.18.0.0/16", []string{"172.18.0.0/16"}, ""},
		{"bare IPv4 is /32", "10.0.0.5", []string{"10.0.0.5/32"}, ""},
		{"bare IPv6 is /128", "::1", []string{"::1/128"}, ""},
		{"list with spaces", " 10.0.0.5 , fd00::/8 ", []string{"10.0.0.5/32", "fd00::/8"}, ""},
		{"IPv4-mapped is unmapped", "::ffff:10.0.0.5", []string{"10.0.0.5/32"}, ""},
		{"IPv4-mapped CIDR is rejected", "::ffff:10.0.0.0/104", nil, "TRUSTED_PROXIES"},
		{"garbage", "nginx", nil, "TRUSTED_PROXIES"},
		{"bad prefix length", "10.0.0.0/33", nil, "TRUSTED_PROXIES"},
		{"one bad entry fails the list", "10.0.0.5,nope", nil, "TRUSTED_PROXIES"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "TRUSTED_PROXIES": c.in}))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, p := range cfg.TrustedProxies {
				got = append(got, p.String())
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// Development keeps the localhost default; Load itself (used by the worker and
// migrate) never requires CORS_ORIGINS.
func TestCORSOriginsDefaultAndWorkerNeedsNone(t *testing.T) {
	for _, m := range []map[string]string{{}, {"APP_ENV": "development"}, {"NODE_ENV": "development"}, {"APP_ENV": "production"}} {
		m["DATABASE_URL"] = "x"
		if got := strings.Join(mustLoad(t, m).CORSOrigins, ","); got != "http://localhost:5173" {
			t.Errorf("%v: CORSOrigins %q", m, got)
		}
	}
	dev := mustLoad(t, map[string]string{"DATABASE_URL": "x", "APP_ENV": "development", "ENV_ENCRYPTION_KEY": validKey, "JWT_SECRET": "s"})
	if err := dev.RequireAPI(); err != nil {
		t.Fatalf("development without CORS_ORIGINS: %v", err)
	}
	prod := mustLoad(t, map[string]string{"DATABASE_URL": "x", "ENV_ENCRYPTION_KEY": validKey})
	if err := prod.RequireWorker(); err != nil {
		t.Fatalf("worker in production without CORS_ORIGINS: %v", err)
	}
}

func TestAppEnvSourceNamesTheVariable(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"APP_ENV":           {map[string]string{"APP_ENV": "development"}, "APP_ENV"},
		"NODE_ENV fallback": {map[string]string{"NODE_ENV": "development"}, "NODE_ENV"},
		"APP_ENV wins":      {map[string]string{"APP_ENV": "production", "NODE_ENV": "development"}, "APP_ENV"},
		"blank APP_ENV":     {map[string]string{"APP_ENV": " ", "NODE_ENV": "production"}, "NODE_ENV"},
		"neither":           {map[string]string{}, "default"},
	} {
		tc.env["DATABASE_URL"] = "x"
		if got := mustLoad(t, tc.env).AppEnvSource; got != tc.want {
			t.Errorf("%s: AppEnvSource %q, want %q", name, got, tc.want)
		}
	}
}

func TestWarnIfLegacyEnv(t *testing.T) {
	logOf := func(m map[string]string) string {
		var buf bytes.Buffer
		mustLoad(t, m).WarnIfLegacyEnv(slog.New(slog.NewTextHandler(&buf, nil)))
		return buf.String()
	}
	out := logOf(map[string]string{"DATABASE_URL": "x", "NODE_ENV": "development", "JWT_SECRET": "super-secret-value"})
	for _, want := range []string{"level=WARN", "NODE_ENV", "APP_ENV"} {
		if !strings.Contains(out, want) {
			t.Errorf("warning lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "super-secret-value") {
		t.Errorf("warning leaks a secret: %s", out)
	}
	for name, m := range map[string]map[string]string{
		"APP_ENV set":  {"DATABASE_URL": "x", "APP_ENV": "development"},
		"APP_ENV+NODE": {"DATABASE_URL": "x", "APP_ENV": "production", "NODE_ENV": "development"},
		"neither":      {"DATABASE_URL": "x"},
	} {
		if out := logOf(m); out != "" {
			t.Errorf("%s: unexpected log: %s", name, out)
		}
	}
}

// STAFF-6 (Plan 3 Task 3): an empty value cannot be told apart from an unset
// one through getenv, so "off" is the explicit way to disable the Node-era
// legacy volume copy/purge. Any other value is a path.
func TestLoadLegacyVolumeRootOff(t *testing.T) {
	for in, want := range map[string]string{"off": "", " OFF ": "", "/srv/cp-volumes": "/srv/cp-volumes", "": "/tmp/cp-volumes"} {
		if got := mustLoad(t, map[string]string{"DATABASE_URL": "postgres://x", "LEGACY_VOLUME_ROOT": in}).LegacyVolumeRoot; got != want {
			t.Errorf("LEGACY_VOLUME_ROOT=%q: LegacyVolumeRoot = %q, want %q", in, got, want)
		}
	}
}

func TestRailpackDefaults(t *testing.T) {
	c := mustLoad(t, map[string]string{"DATABASE_URL": "postgres://x"})
	checks := []struct {
		name      string
		got, want any
	}{
		{"RailpackBin", c.RailpackBin, "railpack"},
		{"RailpackVersion", c.RailpackVersion, "0.46.2"},
		{"RailpackFrontend", c.RailpackFrontend(), "ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a"},
		{"RailpackPrepareTimeout", c.RailpackPrepareTimeout, 120 * time.Second},
		{"RailpackMiseBin", c.RailpackMiseBin, ""},
		{"RailpackGitHubToken", c.RailpackGitHubToken, ""},
	}
	for _, ck := range checks {
		if ck.got != ck.want {
			t.Errorf("%s = %v, want %v", ck.name, ck.got, ck.want)
		}
	}
}

// SEC-2 (CTO ruling 2026-12-30): the frontend runs inside every build, so it
// is pinned by digest, and only the version that has a pinned digest is
// accepted.
func TestRailpackFrontendDigest(t *testing.T) {
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(railpackFrontendDigest) {
		t.Fatalf("digest %q", railpackFrontendDigest)
	}
	_, err := Load(env(map[string]string{"DATABASE_URL": "x", "RAILPACK_VERSION": "0.46.3"}))
	want := `RAILPACK_VERSION "0.46.3" has no pinned frontend digest; bump defaultRailpackVersion and railpackFrontendDigest together`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v", err)
	}
}

func TestRailpackOverrides(t *testing.T) {
	c := mustLoad(t, map[string]string{
		"DATABASE_URL": "postgres://x", "RAILPACK_BIN": " /opt/bin/railpack ", "RAILPACK_VERSION": " 0.46.2 ",
		"RAILPACK_PREPARE_TIMEOUT_SECONDS": "600", "RAILPACK_MISE_BIN": "/opt/railpack/mise-2026.12.12",
		"RAILPACK_GITHUB_TOKEN": " ghp_token ",
		"BUILD_TIMEOUT":         "17m", // 10 + 17 = 27 min: the largest sum allowed (STAFF-6)
	})
	checks := []struct {
		name      string
		got, want any
	}{
		{"RailpackBin", c.RailpackBin, "/opt/bin/railpack"},
		{"RailpackVersion", c.RailpackVersion, "0.46.2"},
		{"RailpackFrontend", c.RailpackFrontend(), "ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a"},
		{"RailpackPrepareTimeout", c.RailpackPrepareTimeout, 600 * time.Second},
		{"RailpackMiseBin", c.RailpackMiseBin, "/opt/railpack/mise-2026.12.12"},
		{"RailpackGitHubToken", c.RailpackGitHubToken, "ghp_token"},
	}
	for _, ck := range checks {
		if ck.got != ck.want {
			t.Errorf("%s = %v, want %v", ck.name, ck.got, ck.want)
		}
	}
}

func TestRailpackErrors(t *testing.T) {
	cases := map[string]map[string]string{
		"RAILPACK_VERSION must be a version like 0.46.2":                  {"RAILPACK_VERSION": "latest"},
		"RAILPACK_VERSION must be a version like 0.46.2, got \"v0.46.2\"": {"RAILPACK_VERSION": "v0.46.2"},
		"RAILPACK_VERSION must be a version like 0.46.2, got \"0.46\"":    {"RAILPACK_VERSION": "0.46"},
		"RAILPACK_VERSION must be a version like 0.46.2, got \"0.46.2-rc1\"": {
			"RAILPACK_VERSION": "0.46.2-rc1"},
		"RAILPACK_VERSION must be a version like 0.46.2, got \"0.46.2-rc.1\"": {
			"RAILPACK_VERSION": "0.46.2-rc.1"},
		"RAILPACK_VERSION must be a version like 0.46.2, got \"0.46.2\\n1.0.0\"": {
			"RAILPACK_VERSION": "0.46.2\n1.0.0"},
		"RAILPACK_PREPARE_TIMEOUT_SECONDS must be an integer from 1 to 600, got \"0\"":   {"RAILPACK_PREPARE_TIMEOUT_SECONDS": "0"},
		"RAILPACK_PREPARE_TIMEOUT_SECONDS must be an integer from 1 to 600, got \"601\"": {"RAILPACK_PREPARE_TIMEOUT_SECONDS": "601"},
		"RAILPACK_PREPARE_TIMEOUT_SECONDS must be an integer from 1 to 600, got \"2m\"":  {"RAILPACK_PREPARE_TIMEOUT_SECONDS": "2m"},
		// STAFF-6: prepare and buildx share the 30 min BuildImage activity.
		"RAILPACK_PREPARE_TIMEOUT_SECONDS (10m0s) + BUILD_TIMEOUT (20m0s) must be at most 27m0s": {"RAILPACK_PREPARE_TIMEOUT_SECONDS": "600"},
		"RAILPACK_PREPARE_TIMEOUT_SECONDS (2m1s) + BUILD_TIMEOUT (25m0s) must be at most 27m0s": {
			"RAILPACK_PREPARE_TIMEOUT_SECONDS": "121", "BUILD_TIMEOUT": "25m"},
	}
	for want, m := range cases {
		m["DATABASE_URL"] = "x"
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want it to contain %q", m, err, want)
		}
	}
}

// The token is a secret: neither its value nor its presence in a format
// string may leak; LogValue reports only whether it is set.
func TestRailpackLogValue(t *testing.T) {
	const token = "ghp_secretTokenValue0123456789"
	c := mustLoad(t, map[string]string{
		"DATABASE_URL": "postgres://x", "RAILPACK_GITHUB_TOKEN": token,
		"RAILPACK_MISE_BIN": "/opt/railpack/mise-2026.12.12",
	})
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("config", "cfg", c)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "cfg", c)
	fmt.Fprintf(&buf, "%v %+v %s %#v", c, c, c, c.LogValue())
	out := buf.String()
	if strings.Contains(out, token) {
		t.Fatalf("RAILPACK_GITHUB_TOKEN leaked: %s", out)
	}
	for _, want := range []string{"railpackBin", "railpackVersion", "0.46.2", "railpackPrepareTimeout", "railpackMiseBin", "/opt/railpack/mise-2026.12.12", "railpackGitHubTokenSet"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q: %s", want, out)
		}
	}
}

// dockerfileArg returns the default of `ARG <name>=<value>` in the worker
// Dockerfile, failing when it is missing or repeated with another value.
func dockerfileArg(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "cmd", "worker", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*ARG\s+` + regexp.QuoteMeta(name) + `=(\S+)\s*$`)
	ms := re.FindAllStringSubmatch(string(data), -1)
	if len(ms) == 0 {
		t.Fatalf("Dockerfile has no ARG %s=<default>", name)
	}
	for _, m := range ms[1:] {
		if m[1] != ms[0][1] {
			t.Fatalf("Dockerfile ARG %s has two defaults: %q and %q", name, ms[0][1], m[1])
		}
	}
	return ms[0][1]
}

// The image's Railpack pin must equal the config default, or CheckRailpack
// refuses to start the worker built from it. The mise and compose pins are
// checked in cmd/worker (startup_test.go), next to the code that uses them.
func TestDockerfileRailpackVersionMatchesConfig(t *testing.T) {
	c := mustLoad(t, map[string]string{"DATABASE_URL": "postgres://x"})
	if got := dockerfileArg(t, "RAILPACK_VERSION"); got != c.RailpackVersion {
		t.Errorf("Dockerfile ARG RAILPACK_VERSION = %q, config default %q", got, c.RailpackVersion)
	}
}

// Plan 4 P2-7 fix round (SEC-1): the internal registry's login.
func TestRegistryCredentials(t *testing.T) {
	const pass = "cp-registry-sentinel-5b7e1c9a" // gitleaks:allow
	base := func(extra map[string]string) map[string]string {
		m := map[string]string{"DATABASE_URL": "postgres://x", "ENV_ENCRYPTION_KEY": validKey}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// Development: optional.
	c := mustLoad(t, base(map[string]string{"APP_ENV": "development"}))
	if err := c.RequireRegistryCredentials(); err != nil {
		t.Fatalf("development without credentials: %v", err)
	}
	// Production: the worker refuses to start without them.
	c = mustLoad(t, base(nil))
	if err := c.RequireRegistryCredentials(); err == nil || !strings.Contains(err.Error(), "REGISTRY_USER") {
		t.Fatalf("production without credentials: %v", err)
	}
	c = mustLoad(t, base(map[string]string{"REGISTRY_USER": "cp", "REGISTRY_PASSWORD": pass}))
	if err := c.RequireRegistryCredentials(); err != nil || c.RegistryUser != "cp" || c.RegistryPassword != pass {
		t.Fatalf("production with credentials: %v %+v", err, c.RegistryUser)
	}
	// LogValue names the user and whether the password is set, never the password.
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "config", c)
	if strings.Contains(buf.String(), pass) || !strings.Contains(buf.String(), "registryPasswordSet=true") || !strings.Contains(buf.String(), "registryUser=cp") {
		t.Fatalf("log %s", buf.String())
	}
	if strings.Contains(fmt.Sprint(c), pass) {
		t.Fatal("password in String()")
	}
	// Refusals; the error never holds the password.
	for name, extra := range map[string]map[string]string{
		"user only":      {"REGISTRY_USER": "cp"},
		"password only":  {"REGISTRY_PASSWORD": pass},
		"user with ':'":  {"REGISTRY_USER": "c:p", "REGISTRY_PASSWORD": pass},
		"short password": {"REGISTRY_USER": "cp", "REGISTRY_PASSWORD": "short-pass"},
		"long password":  {"REGISTRY_USER": "cp", "REGISTRY_PASSWORD": strings.Repeat("a", 73)},
		"inner space":    {"REGISTRY_USER": "cp", "REGISTRY_PASSWORD": "cp registry sentinel 5b7e"},
	} {
		_, err := Load(env(base(extra)))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if p := extra["REGISTRY_PASSWORD"]; p != "" && strings.Contains(err.Error(), p) {
			t.Errorf("%s: the error holds the password: %v", name, err)
		}
	}
}
