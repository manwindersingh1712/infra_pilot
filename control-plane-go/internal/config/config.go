// Package config loads process configuration from environment variables.
// Names shared with the Node backend keep their meaning and defaults.
package config

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	corsExplicit bool // CORS_ORIGINS (or the legacy CORS_ORIGIN) was set; see RequireAPI

	AppEnv string // development | production (APP_ENV, falling back to NODE_ENV; unset means production)
	// AppEnvSource names where AppEnv came from: "APP_ENV", "NODE_ENV" (the
	// Node-era fallback) or "default" (neither set). Never a value.
	AppEnvSource string
	LogFormat    string // text | json

	APIPort           string
	DatabaseURL       string
	JWTSecret         string
	EnvEncryptionKey  []byte // 32 bytes, from base64 ENV_ENCRYPTION_KEY
	CORSOrigins       []string
	TrustedProxies    []netip.Prefix // TRUSTED_PROXIES: reverse proxies whose X-Forwarded-For the API honours (default none)
	APIMetricsAddr    string
	WorkerMetricsAddr string

	TemporalHostPort  string
	TemporalNamespace string

	RedisURL           string
	ClickHouseURL      string
	ClickHouseUser     string
	ClickHousePassword string

	RegistryHost string
	// RegistryUser and RegistryPassword (REGISTRY_USER, REGISTRY_PASSWORD;
	// the password is a secret) are the internal registry's login (Plan 4
	// P2-7 fix round, SEC-1): the worker writes them into its own registry
	// client config, and `migrate registry-htpasswd` into the registry's
	// htpasswd file. Set together; required outside development
	// (RequireWorker). LogValue reports only whether the password is set.
	RegistryUser     string
	RegistryPassword string
	BuildWorkdir     string
	BuilderName      string
	BuilderMemory    string
	BuilderCPUs      int
	BuilderIdle      time.Duration // BUILDER_IDLE: an unused builder is removed, with its cache, after this
	BuilderMax       int           // BUILDER_MAX: builders alive at once
	BuildTimeout     time.Duration // BUILD_TIMEOUT: deadline of the docker buildx build step
	MaxRepoBytes     int64         // MAX_REPO_BYTES: largest repository checkout a build accepts

	// Railpack builds repos without a Dockerfile. The CLI version and the
	// BuildKit frontend tag are the same pin (RailpackFrontend).
	RailpackBin            string        // RAILPACK_BIN: the CLI, a name on PATH or a path
	RailpackVersion        string        // RAILPACK_VERSION: x.y.z the worker requires at startup
	RailpackPrepareTimeout time.Duration // RAILPACK_PREPARE_TIMEOUT_SECONDS: deadline of `railpack prepare`
	// RailpackMiseBin is the mise binary baked into the worker image
	// (RAILPACK_MISE_BIN, set by the image). When set, worker startup links it
	// where Railpack looks for mise, so Railpack never downloads one.
	RailpackMiseBin string
	// RailpackGitHubToken (RAILPACK_GITHUB_TOKEN, a token with no scopes) is
	// passed to `railpack prepare` only, as GITHUB_TOKEN. Secret: LogValue
	// reports only whether it is set.
	RailpackGitHubToken string

	// GitHub is the GitHub App (GITHUB_*, Plan 5); nil when GITHUB_APP_ID is
	// unset, which turns the integration off.
	GitHub *GitHubConfig
	// githubInvalid lists malformed GITHUB_* values. RequireAPI and
	// RequireWorker report them, not Load: migrate does not use GitHub.
	githubInvalid []string

	ContainerMemory      string
	ContainerCPUs        string
	ContainerPids        int
	DefaultContainerPort int
	ExposeManagedPorts   bool // publish managed DB ports on 127.0.0.1 (dev convenience)
	// BuildLogs (BUILD_LOGS) streams build output into the tenant-visible
	// logs (Plan 4 Task 7). Default on only with APP_ENV=development, and
	// refused outside it (Task 6a SEC-5): a build step can reach private
	// addresses and the metadata service (BuildKit egress is not covered by
	// the clone guard), and the build log would make the answers readable.
	// Lift this only once the FS-6 host egress firewall exists (backlog FS-6,
	// Task 13 gate list).
	BuildLogs        bool
	PortRangeStart   int
	PortRangeEnd     int
	LegacyVolumeRoot string // where the Node worker kept managed DB data; "" (LEGACY_VOLUME_ROOT=off) disables the legacy copy/purge
	ProbeImage       string
	HealthTimeout    time.Duration

	NginxPort string
	// NginxRoutesDir is resolved against the process working directory when
	// relative. The dev .env sets it explicitly; the worker logs the absolute path.
	NginxRoutesDir    string
	NginxContainer    string
	ServiceBaseDomain string
}

const maxHealthTimeoutSeconds = 600 // below the 11 minute WaitHealthy activity timeout in internal/workflows

// BUILD_TIMEOUT bounds. The maximum stays below the 30 minute BuildImage
// StartToClose in internal/workflows, so the build step's own deadline (a
// clear, non-retryable error) fires before Temporal's generic timeout.
const (
	minBuildTimeout = time.Minute
	maxBuildTimeout = 25 * time.Minute
	// maxPrepareAndBuild caps RAILPACK_PREPARE_TIMEOUT_SECONDS + BUILD_TIMEOUT,
	// the two configurable steps of the one BuildImage activity (Plan 4 Task 4
	// review STAFF-6), so they alone cannot use up its 30 minute
	// StartToClose. It bounds those two only: the git steps (5 min each) and
	// the push (10 min) run in the same activity, so a run where every step
	// nears its own limit can still hit the StartToClose, which is then a
	// retryable timeout under the 45 minute ScheduleToClose (Task 5 STAFF-3).
	maxPrepareAndBuild = 27 * time.Minute
)

// MAX_REPO_BYTES bounds (FS-2): at least 1 MiB, at most 1 TiB.
const (
	defaultMaxRepoBytes int64 = 500 << 20
	minMaxRepoBytes     int64 = 1 << 20
	maxMaxRepoBytes     int64 = 1 << 40
)

// Railpack defaults. defaultRailpackVersion must equal ARG RAILPACK_VERSION
// in cmd/worker/Dockerfile (config_test checks it).
const (
	defaultRailpackVersion        = "0.46.2"
	defaultRailpackPrepareSeconds = 120
	maxRailpackPrepareSeconds     = 600
	railpackFrontendImage         = "ghcr.io/railwayapp/railpack-frontend"
	// railpackFrontendDigest pins the frontend image of defaultRailpackVersion
	// (the index digest of ghcr.io/railwayapp/railpack-frontend:v0.46.2, from
	// `docker buildx imagetools inspect`; record in review/plan4/task-5.md).
	// The frontend runs inside every build and can mount any cache it knows
	// the ID of, so a re-tagged image must not be picked up (SEC-2, CTO
	// ruling 2026-12-30). Bump it together with defaultRailpackVersion.
	railpackFrontendDigest = "sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a"
)

var railpackVersionRE = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Docker size: a positive integer with an optional b/k/m/g unit, e.g. 512m.
var dockerSize = regexp.MustCompile(`^[1-9][0-9]*[bkmgBKMG]?$`)

// Placeholders that must never be used as a JWT secret outside development.
var placeholderSecrets = []string{"dev-secret-change-me", "generate-with-openssl-rand-base64-32"}

// legacyVolumeRoot maps the explicit "off" to "" (feature disabled). getenv
// cannot tell an empty value from an unset one, so empty means the default.
func legacyVolumeRoot(v string) string {
	if strings.EqualFold(v, "off") {
		return ""
	}
	return v
}

// Load reads configuration through getenv (os.Getenv in production).
// Every value except CLICKHOUSE_PASSWORD is trimmed of surrounding whitespace.
func Load(getenv func(string) string) (Config, error) {
	str := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	var invalid []string
	num := func(key string, def, lo, hi int) int {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			invalid = append(invalid, fmt.Sprintf("%s must be an integer from %d to %d, got %q", key, lo, hi, v))
		}
		return n
	}
	flag := func(key string, def bool) bool {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return def
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			invalid = append(invalid, fmt.Sprintf("%s must be true or false, got %q", key, v))
		}
		return b
	}
	oneOf := func(key, v string, allowed ...string) string {
		if !slices.Contains(allowed, v) {
			invalid = append(invalid, fmt.Sprintf("%s must be one of %s, got %q", key, strings.Join(allowed, ", "), v))
		}
		return v
	}
	port := func(key, def string) string {
		v := str(key, def)
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
			invalid = append(invalid, fmt.Sprintf("%s must be a port from 1 to 65535, got %q", key, v))
		}
		return v
	}
	size := func(key, def string) string {
		v := str(key, def)
		if !dockerSize.MatchString(v) {
			invalid = append(invalid, fmt.Sprintf("%s must be a positive size like 512m or 2g, got %q", key, v))
		}
		return v
	}
	duration := func(key string, def, lo, hi time.Duration) time.Duration {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < lo || d > hi {
			invalid = append(invalid, fmt.Sprintf("%s must be a duration from %s to %s (e.g. 20m), got %q", key, lo, hi, v))
		}
		return d
	}
	bytesIn := func(key string, def, lo, hi int64) int64 {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return def
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < lo || n > hi {
			invalid = append(invalid, fmt.Sprintf("%s must be a number of bytes from %d to %d, got %q", key, lo, hi, v))
		}
		return n
	}
	cpus := func(key, def string) string {
		v := str(key, def)
		if f, err := strconv.ParseFloat(v, 64); err != nil || !(f > 0) || f > 1024 {
			invalid = append(invalid, fmt.Sprintf("%s must be a number of CPUs greater than 0 and at most 1024, got %q", key, v))
		}
		return v
	}

	appEnvSource := "default"
	switch {
	case strings.TrimSpace(getenv("APP_ENV")) != "":
		appEnvSource = "APP_ENV"
	case strings.TrimSpace(getenv("NODE_ENV")) != "":
		appEnvSource = "NODE_ENV"
	}
	appEnv := oneOf("APP_ENV (or NODE_ENV)", str("APP_ENV", str("NODE_ENV", "production")), "development", "production")
	corsRaw := str("CORS_ORIGINS", str("CORS_ORIGIN", ""))
	corsExplicit := corsRaw != ""
	if !corsExplicit {
		corsRaw = "http://localhost:5173"
	}
	c := Config{
		AppEnv:       appEnv,
		AppEnvSource: appEnvSource,
		LogFormat:    oneOf("LOG_FORMAT", str("LOG_FORMAT", "text"), "text", "json"),

		APIPort:           port("API_PORT", "8080"),
		DatabaseURL:       strings.TrimSpace(getenv("DATABASE_URL")),
		JWTSecret:         strings.TrimSpace(getenv("JWT_SECRET")),
		CORSOrigins:       splitList(corsRaw),
		corsExplicit:      corsExplicit,
		APIMetricsAddr:    str("API_METRICS_ADDR", "127.0.0.1:9090"),
		WorkerMetricsAddr: str("WORKER_METRICS_ADDR", "127.0.0.1:9091"),

		TemporalHostPort:  str("TEMPORAL_HOST_PORT", "localhost:7233"),
		TemporalNamespace: str("TEMPORAL_NAMESPACE", "default"),

		RedisURL:           str("REDIS_URL", "redis://localhost:6379"),
		ClickHouseURL:      str("CLICKHOUSE_URL", "http://localhost:8123"),
		ClickHouseUser:     str("CLICKHOUSE_USER", "default"),
		ClickHousePassword: getenv("CLICKHOUSE_PASSWORD"), // not trimmed: spaces may be part of it

		RegistryHost:     str("REGISTRY_HOST", "localhost:5001"),
		RegistryUser:     strings.TrimSpace(getenv("REGISTRY_USER")),
		RegistryPassword: strings.TrimSpace(getenv("REGISTRY_PASSWORD")),
		BuildWorkdir:     str("BUILD_WORKDIR", "/tmp/cp-builds"),
		BuilderName:      str("BUILDER_NAME", "cp-builder"),
		BuilderMemory:    size("BUILDER_MEMORY", "2g"),
		BuilderCPUs:      num("BUILDER_CPUS", 2, 1, 1024),
		BuilderIdle:      duration("BUILDER_IDLE", 30*time.Minute, time.Minute, 24*time.Hour),
		BuilderMax:       num("BUILDER_MAX", 4, 1, 64),
		BuildTimeout:     duration("BUILD_TIMEOUT", 20*time.Minute, minBuildTimeout, maxBuildTimeout),
		MaxRepoBytes:     bytesIn("MAX_REPO_BYTES", defaultMaxRepoBytes, minMaxRepoBytes, maxMaxRepoBytes),

		RailpackBin:            str("RAILPACK_BIN", "railpack"),
		RailpackVersion:        str("RAILPACK_VERSION", defaultRailpackVersion),
		RailpackPrepareTimeout: time.Duration(num("RAILPACK_PREPARE_TIMEOUT_SECONDS", defaultRailpackPrepareSeconds, 1, maxRailpackPrepareSeconds)) * time.Second,
		RailpackMiseBin:        str("RAILPACK_MISE_BIN", ""),
		RailpackGitHubToken:    strings.TrimSpace(getenv("RAILPACK_GITHUB_TOKEN")),

		ContainerMemory:      size("CONTAINER_MEMORY", "512m"),
		ContainerCPUs:        cpus("CONTAINER_CPUS", "0.5"),
		ContainerPids:        num("CONTAINER_PIDS", 256, 1, 1<<22),
		DefaultContainerPort: num("DEFAULT_CONTAINER_PORT", 3080, 1, 65535),
		ExposeManagedPorts:   flag("EXPOSE_MANAGED_PORTS", appEnv == "development"),
		BuildLogs:            flag("BUILD_LOGS", appEnv == "development"),
		PortRangeStart:       num("DATA_PLANE_PORT_RANGE_START", 20000, 1, 65535),
		PortRangeEnd:         num("DATA_PLANE_PORT_RANGE_END", 20100, 1, 65535),
		LegacyVolumeRoot:     legacyVolumeRoot(str("LEGACY_VOLUME_ROOT", "/tmp/cp-volumes")),
		ProbeImage:           str("PROBE_IMAGE", "busybox:1.36"),
		HealthTimeout:        time.Duration(num("HEALTH_TIMEOUT_SECONDS", 60, 1, maxHealthTimeoutSeconds)) * time.Second,

		NginxPort:         port("NGINX_PORT", "80"),
		NginxRoutesDir:    str("NGINX_ROUTES_DIR", "infra/nginx/conf.d/routes"),
		NginxContainer:    str("NGINX_CONTAINER", "cp_nginx"),
		ServiceBaseDomain: str("SERVICE_BASE_DOMAIN", "localhost"),
	}

	if c.RailpackPrepareTimeout+c.BuildTimeout > maxPrepareAndBuild {
		invalid = append(invalid, fmt.Sprintf("RAILPACK_PREPARE_TIMEOUT_SECONDS (%s) + BUILD_TIMEOUT (%s) must be at most %s: both share the 30 minute build activity with the git steps and the push",
			c.RailpackPrepareTimeout, c.BuildTimeout, maxPrepareAndBuild))
	}
	if !railpackVersionRE.MatchString(c.RailpackVersion) {
		invalid = append(invalid, fmt.Sprintf("RAILPACK_VERSION must be a version like 0.46.2, got %q", c.RailpackVersion))
	} else if c.RailpackVersion != defaultRailpackVersion {
		invalid = append(invalid, fmt.Sprintf("RAILPACK_VERSION %q has no pinned frontend digest; bump defaultRailpackVersion and railpackFrontendDigest together", c.RailpackVersion))
	}
	if c.PortRangeStart > c.PortRangeEnd {
		invalid = append(invalid, fmt.Sprintf("DATA_PLANE_PORT_RANGE_START (%d) must not be greater than DATA_PLANE_PORT_RANGE_END (%d)", c.PortRangeStart, c.PortRangeEnd))
	}
	if c.ExposeManagedPorts && appEnv == "production" {
		invalid = append(invalid, "EXPOSE_MANAGED_PORTS=true is not allowed when APP_ENV=production")
	}
	if c.BuildLogs && appEnv != "development" {
		invalid = append(invalid, "BUILD_LOGS=true is allowed only with APP_ENV=development until the host egress firewall exists (backlog FS-6)")
	}
	if slices.Contains(c.CORSOrigins, "*") {
		invalid = append(invalid, "CORS_ORIGINS must list exact origins; * is not allowed")
	}
	if raw := strings.TrimSpace(getenv("ENV_ENCRYPTION_KEY")); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		switch {
		case err != nil:
			invalid = append(invalid, "ENV_ENCRYPTION_KEY must be base64")
		case len(key) != 32:
			invalid = append(invalid, fmt.Sprintf("ENV_ENCRYPTION_KEY must decode to 32 bytes, got %d", len(key)))
		default:
			c.EnvEncryptionKey = key
		}
	}
	for _, raw := range splitList(getenv("TRUSTED_PROXIES")) {
		p, err := parseProxy(raw)
		if err != nil {
			invalid = append(invalid, fmt.Sprintf("TRUSTED_PROXIES entry %q must be an IP address or CIDR", raw))
			continue
		}
		c.TrustedProxies = append(c.TrustedProxies, p)
	}
	switch {
	case c.RegistryUser == "" && c.RegistryPassword == "":
	case c.RegistryUser == "" || c.RegistryPassword == "":
		invalid = append(invalid, "REGISTRY_USER and REGISTRY_PASSWORD must be set together")
	default:
		if err := registryCredentialsRule(c.RegistryUser, c.RegistryPassword); err != nil {
			invalid = append(invalid, err.Error())
		}
	}
	c.GitHub, c.githubInvalid = loadGitHub(getenv, c.IsDevelopment())
	if c.DatabaseURL == "" {
		invalid = append(invalid, "missing required env: DATABASE_URL")
	}
	if len(invalid) > 0 {
		return Config{}, fmt.Errorf("config: %s", strings.Join(invalid, "; "))
	}
	return c, nil
}

func (c Config) IsDevelopment() bool { return c.AppEnv == "development" }

// RailpackFrontend is the BuildKit frontend image for RailpackVersion, by tag
// and digest (SEC-2): the CLI and the frontend are always the same release,
// and Load accepts only the version whose digest is pinned.
func (c Config) RailpackFrontend() string {
	return railpackFrontendImage + ":v" + c.RailpackVersion + "@" + railpackFrontendDigest
}

// RequireWorker checks the settings the worker needs.
func (c Config) RequireWorker() error {
	if err := c.RequireEncryptionKey(); err != nil {
		return err
	}
	return c.requireGitHub(false)
}

// RequireEncryptionKey is the whole check of the migrate commands that need
// the key (encrypt-env, convert-services): nothing there uses GitHub.
func (c Config) RequireEncryptionKey() error {
	if len(c.EnvEncryptionKey) != 32 {
		return fmt.Errorf("config: ENV_ENCRYPTION_KEY is required (generate with: openssl rand -base64 32)")
	}
	return nil
}

// RequireRegistryCredentials is the worker's registry login rule (Plan 4
// P2-7 fix round, SEC-1): outside development the internal registry must
// require authentication, so the worker refuses to start without its login.
// In development it is optional until the dev registry is switched over;
// image services are refused meanwhile (the open-registry check).
func (c Config) RequireRegistryCredentials() error {
	if !c.IsDevelopment() && c.RegistryUser == "" {
		return fmt.Errorf("config: REGISTRY_USER and REGISTRY_PASSWORD are required when APP_ENV is not development (the internal registry requires authentication; runbook prod-compose.md)")
	}
	return nil
}

// registryUserRE and the password bounds match runtime.CheckRegistryCredentials
// (config does not import runtime; config_test checks they agree).
var registryUserRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

const (
	minRegistryPasswordBytes = 16
	maxRegistryPasswordBytes = 72 // bcrypt reads at most 72 bytes
)

// registryCredentialsRule: errors never hold the password.
func registryCredentialsRule(user, password string) error {
	if !registryUserRE.MatchString(user) {
		return fmt.Errorf("REGISTRY_USER must be 1 to 64 letters, digits, '.', '_' or '-'")
	}
	if len(password) < minRegistryPasswordBytes || len(password) > maxRegistryPasswordBytes {
		return fmt.Errorf("REGISTRY_PASSWORD must be %d to %d bytes (openssl rand -hex 24)", minRegistryPasswordBytes, maxRegistryPasswordBytes)
	}
	for i := 0; i < len(password); i++ {
		if password[i] <= 0x20 || password[i] >= 0x7f {
			return fmt.Errorf("REGISTRY_PASSWORD must be printable ASCII without spaces")
		}
	}
	return nil
}

// RequireAPI checks the settings the API needs.
func (c Config) RequireAPI() error {
	if err := c.RequireEncryptionKey(); err != nil {
		return err
	}
	if c.JWTSecret == "" {
		return fmt.Errorf("config: JWT_SECRET is required")
	}
	if !c.IsDevelopment() {
		if slices.Contains(placeholderSecrets, c.JWTSecret) {
			return fmt.Errorf("config: JWT_SECRET is a placeholder; generate one with: openssl rand -base64 32")
		}
		if len(c.JWTSecret) < 32 {
			return fmt.Errorf("config: JWT_SECRET must be at least 32 bytes outside development, got %d", len(c.JWTSecret))
		}
		// Load defaults CORS to the dev UI origin; only the API enforces that
		// production names its own (the worker and migrate share Load).
		if !c.corsExplicit {
			return fmt.Errorf("config: CORS_ORIGINS is required when APP_ENV=production: set it to the exact origin(s) of the UI, e.g. https://app.example.com")
		}
	}
	return c.requireGitHub(true)
}

// LogValue keeps secrets out of logs: it reports whether each secret is set,
// and URLs with any password replaced.
func (c Config) LogValue() slog.Value {
	githubApp := slog.String("githubApp", "off")
	if c.GitHub != nil {
		githubApp = slog.Any("githubApp", c.GitHub.LogValue())
	}
	return slog.GroupValue(
		slog.String("appEnv", c.AppEnv),
		slog.String("appEnvSource", c.AppEnvSource),
		slog.String("logFormat", c.LogFormat),
		slog.String("apiPort", c.APIPort),
		slog.String("databaseURL", redactURL(c.DatabaseURL)),
		slog.Bool("jwtSecretSet", c.JWTSecret != ""),
		slog.Bool("envEncryptionKeySet", len(c.EnvEncryptionKey) > 0),
		slog.Any("corsOrigins", c.CORSOrigins),
		slog.Any("trustedProxies", c.TrustedProxies),
		slog.String("temporalHostPort", c.TemporalHostPort),
		slog.String("temporalNamespace", c.TemporalNamespace),
		slog.String("redisURL", redactURL(c.RedisURL)),
		slog.String("clickHouseURL", redactURL(c.ClickHouseURL)),
		slog.String("clickHouseUser", c.ClickHouseUser),
		slog.Bool("clickHousePasswordSet", c.ClickHousePassword != ""),
		slog.String("registryHost", c.RegistryHost),
		slog.String("registryUser", c.RegistryUser),
		slog.Bool("registryPasswordSet", c.RegistryPassword != ""),
		slog.Bool("exposeManagedPorts", c.ExposeManagedPorts),
		slog.Bool("buildLogs", c.BuildLogs),
		slog.String("railpackBin", c.RailpackBin),
		slog.String("railpackVersion", c.RailpackVersion),
		slog.Duration("railpackPrepareTimeout", c.RailpackPrepareTimeout),
		slog.String("railpackMiseBin", c.RailpackMiseBin),
		slog.Bool("railpackGitHubTokenSet", c.RailpackGitHubToken != ""),
		githubApp,
		slog.String("nginxRoutesDir", c.NginxRoutesDir),
		slog.String("serviceBaseDomain", c.ServiceBaseDomain),
	)
}

// String makes fmt print the same redacted view as LogValue.
func (c Config) String() string { return c.LogValue().String() }

func redactURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "[unparseable]"
	}
	// Mask query values (T26 SEC-3): ?password= and DSN sslpassword= must not
	// reach logs. Keys stay, order is kept, the fragment is dropped.
	if u.RawQuery != "" {
		pairs := strings.Split(u.RawQuery, "&")
		for i, p := range pairs {
			if k, _, ok := strings.Cut(p, "="); ok {
				pairs[i] = k + "=xxxxx"
			}
		}
		u.RawQuery = strings.Join(pairs, "&")
	}
	u.Fragment, u.RawFragment = "", ""
	return u.Redacted()
}

// parseProxy accepts a CIDR or a bare address (/32 or /128). IPv4-mapped
// IPv6 is unmapped so it matches the unmapped peer address.
func parseProxy(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		if p.Addr().Is4In6() {
			return netip.Prefix{}, fmt.Errorf("IPv4-mapped prefix")
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap().WithZone("")
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// WarnIfLegacyEnv logs a WARN when AppEnv came from the NODE_ENV fallback: a
// stale NODE_ENV=development in a deployed .env would otherwise enable dev
// login silently. It names the variable, never a secret.
func (c Config) WarnIfLegacyEnv(logger *slog.Logger) {
	if c.AppEnvSource != "NODE_ENV" {
		return
	}
	logger.Warn("APP_ENV is not set; the environment mode comes from the NODE_ENV fallback. Set APP_ENV explicitly",
		"source", c.AppEnvSource, "appEnv", c.AppEnv)
}
