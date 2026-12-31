package build

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// buildSecretEnvPrefix names the buildx process variables that carry the
// secret values: CP_BUILD_SECRET_<n>. The user's key is only a BuildKit
// secret id, never a variable of the docker process (CTO-2 ruling), so a
// user variable DOCKER_HOST cannot redirect the docker client.
const buildSecretEnvPrefix = "CP_BUILD_SECRET_" // #nosec G101 -- an env var name prefix, not a credential

// secretKeys are the keys of env valid per runtime.ValidEnvKey, sorted. With
// a logger, an invalid key is skipped with a warning naming it (never its
// value). Detect passes its logger and buildArgs passes nil, so a build
// warns once (Task 6 STAFF-5).
func secretKeys(env map[string]string, log *slog.Logger) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		if !runtime.ValidEnvKey(k) {
			if log != nil {
				log.Warn("build: skipping a variable whose name is not valid", "key", k)
			}
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// buildVars are the variables a build gets: the owner's with the system
// variables over them (Plan 4 P2-2). Neither map is modified.
func buildVars(env, sys map[string]string) map[string]string {
	if len(sys) == 0 {
		return env
	}
	out := maps.Clone(env)
	if out == nil {
		out = make(map[string]string, len(sys))
	}
	maps.Copy(out, sys)
	return out
}

// The variable names Railpack sets from the worker's effective build and
// start commands (`--env RAILPACK_BUILD_CMD=<cmd>`); like every `--env`
// name they become plan secrets.
const (
	railpackBuildCmdEnv = "RAILPACK_BUILD_CMD"
	railpackStartCmdEnv = "RAILPACK_START_CMD"
)

// planSecretValue is what buildx supplies for the Railpack plan secret id
// (Task 6 STAFF-1): the effective command for the two command names (what
// prepare got), else the service variable of that name; keys are the valid
// keys, sorted. ok is false when nobody can supply id (a railpack.json
// "secrets" entry naming a variable the service lacks). An id that is
// neither a command name nor a valid key is never supplied, so a crafted id
// ("X,src=/etc/shadow") never reaches the --secret argv.
func planSecretValue(id string, s store.ServiceSettings, keys []string, env map[string]string) (string, bool) {
	switch {
	case id == railpackBuildCmdEnv && s.BuildCommand != nil:
		return *s.BuildCommand, true
	case id == railpackStartCmdEnv && s.StartCommand != nil:
		return *s.StartCommand, true
	}
	if _, found := slices.BinarySearch(keys, id); found {
		return env[id], true
	}
	return "", false
}

// buildSecrets is the buildx part of the build secrets: for the n-th id
// (sorted), `--secret id=<id>,env=CP_BUILD_SECRET_<n>` in the argv and the
// value only in the process env under CP_BUILD_SECRET_<n>.
func buildSecrets(keys []string, env map[string]string) (args []string, procEnv map[string]string) {
	procEnv = make(map[string]string, len(keys))
	for n, k := range keys {
		name := buildSecretEnvPrefix + strconv.Itoa(n)
		args = append(args, "--secret", "id="+k+",env="+name)
		procEnv[name] = env[k]
	}
	return args, procEnv
}

// SecretsHash is the secrets-hash build arg: hex HMAC-SHA256 keyed by
// secrets.DeriveKey(ENV_ENCRYPTION_KEY, "build-secrets-hash") over the
// service ID and the K=V pairs of keys (sorted). Every field is written with
// an 8-byte big-endian length in front, so no two inputs share an encoding.
// Railpack folds it into its cache keys, so a changed value reruns the steps
// that mount it; the key stops offline guessing of short secrets from a
// recorded build arg.
func SecretsHash(key []byte, serviceID string, keys []string, env map[string]string) string {
	m := hmac.New(sha256.New, key)
	field := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		m.Write(n[:])
		m.Write([]byte(s))
	}
	field(serviceID)
	for _, k := range keys {
		field(k)
		field(env[k])
	}
	return hex.EncodeToString(m.Sum(nil))
}

// railpackDocumentedEnv are the RAILPACK_* build-config names a user variable
// may pass to `railpack prepare`: railpack.com/config/environment-variables
// (read 2026-12-30) minus RAILPACK_BUILD_CMD/RAILPACK_START_CMD (the worker
// sets those from Effective) and RAILPACK_VERBOSE (debug log prints the mise
// env, GITHUB_TOKEN included).
var railpackDocumentedEnv = []string{
	"RAILPACK_INSTALL_CMD",
	"RAILPACK_PACKAGES",
	"RAILPACK_BUILD_APT_PACKAGES",
	"RAILPACK_DEPLOY_APT_PACKAGES",
	"RAILPACK_DISABLE_CACHES",
}

// railpackVersionEnv are the version names Railpack v0.46.2 reads with
// ctx.Env.GetConfigVariable (Task 7 ruling 6, from core/providers/* at tag
// v0.46.2; re-derive on every Railpack bump). Allowed with a plain version
// value only (prepareValueOK). There is no RAILPACK_PHP_VERSION at 0.46.2.
var railpackVersionEnv = []string{
	"RAILPACK_NODE_VERSION", "RAILPACK_BUN_VERSION", "RAILPACK_DENO_VERSION",
	"RAILPACK_PYTHON_VERSION", "RAILPACK_GO_VERSION", "RAILPACK_RUBY_VERSION",
	"RAILPACK_RUST_VERSION", "RAILPACK_ELIXIR_VERSION", "RAILPACK_ERLANG_VERSION",
	"RAILPACK_JDK_VERSION", "RAILPACK_GRADLE_VERSION", "RAILPACK_DOTNET_VERSION",
}

// railpackToggleEnv are the tier-2 booleans of ruling 6 (Railpack's truthy
// test is 1/true; the Playwright installs run inside BuildKit).
var railpackToggleEnv = []string{
	"RAILPACK_NO_SPA", "RAILPACK_PRUNE_DEPS", "RAILPACK_NODE_PLAYWRIGHT_INSTALL",
	"RAILPACK_PYTHON_PLAYWRIGHT_INSTALL", "RAILPACK_GLEAM_INCLUDE_SOURCE",
}

// railpackAngularProject is only compared with angular.json project keys.
const railpackAngularProject = "RAILPACK_ANGULAR_PROJECT"

var (
	// railpackVersionValue: no ':' '/' '@' '\' '$' (mise reads path:,
	// ref:, prefix:, sub- forms and backend specs), no leading '-' or space.
	railpackVersionValue = regexp.MustCompile(`^[0-9A-Za-z^~<>=*][0-9A-Za-z.+~^<>=*_ -]{0,63}$`)
	railpackToggleValue  = regexp.MustCompile(`^(?i:0|1|true|false)$`)
	railpackAngularValue = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
)

// prepareValueOK reports whether v is an allowed value for the tier-1/2
// name k (ruling 6); any other name is not value-checked here.
func prepareValueOK(k, v string) bool {
	switch {
	case slices.Contains(railpackVersionEnv, k):
		return railpackVersionValue.MatchString(v)
	case slices.Contains(railpackToggleEnv, k):
		return railpackToggleValue.MatchString(v)
	case k == railpackAngularProject:
		return railpackAngularValue.MatchString(v)
	}
	return true
}

// railpackAllowedEnv is every RAILPACK_* name a user variable may pass.
func railpackAllowedEnv(k string) bool {
	return slices.Contains(railpackDocumentedEnv, k) || slices.Contains(railpackVersionEnv, k) ||
		slices.Contains(railpackToggleEnv, k) || k == railpackAngularProject
}

// Key-only hints of prepareEnv (Infra Pilot's own text: shown in summary
// mode too).
// hintUnsupportedValue ends with advice for the kind of name (STAFF-R2-2).
func hintUnsupportedValue(k string) string {
	advice := "set a plain version such as 22 or 3.12."
	switch {
	case slices.Contains(railpackToggleEnv, k):
		advice = "use true or false (or 1 or 0)."
	case k == railpackAngularProject:
		advice = "use the project name from angular.json."
	}
	return "`" + k + "` has an unsupported value; " + advice
}

func hintReservedRailpack(k string) string {
	return "`" + k + "` is not used here (reserved name); Railpack's build steps do not see it, Dockerfile builds and the service do."
}

// prepareDeniedExact are names that change how railpack (or mise, Go's
// runtime, the Docker client or the TLS stack under it) behaves on the
// worker, compared upper-cased. GOGC=off would lift prepare's memory bound
// (Task 6 SEC-3). The shell names (BASH_ENV … IFS) steer a bash that a
// process under prepare might start; railpack 0.46.2 starts none (mise runs
// with a closed env), so they are a cheap defence for later versions
// (Task 6 STAFF-4).
var prepareDeniedExact = []string{
	"PATH", "HOME", "TMPDIR", "GITHUB_TOKEN",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"GODEBUG", "GOGC", "GOMAXPROCS", "GOMEMLIMIT", "GOTRACEBACK",
	"BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS", "PS4", "PROMPT_COMMAND", "IFS",
}

// prepareDeniedPrefixes are the denied name families, compared upper-cased.
// MISE_ is not in the plan's list: railpack runs mise, which reads MISE_*
// settings (data dir, config files, its own GitHub token) from the env. GIT_
// (GIT_SSH_COMMAND, GIT_CONFIG_*) steers any git a plugin install might run
// (Task 6 STAFF-4).
var prepareDeniedPrefixes = []string{"LD_", "DYLD_", "SSL_", "DOCKER_", "BUILDKIT_", "BUILDX_", "XDG_", "MISE_", "GIT_"}

// prepareDenied reports whether a user variable must not reach `railpack
// prepare` (CTO-2 deny-list): it would steer the railpack process on the
// worker rather than describe the app. Names are compared upper-cased, so a
// lower-case spelling is denied too. Every RAILPACK_* name is denied except
// railpackDocumentedEnv; that covers RAILPACK_CONFIG_FILE (CTO-7), the
// commands, RAILPACK_VERBOSE and the host-path names RAILPACK_STATIC_FILE_ROOT,
// RAILPACK_SPA_OUTPUT_DIR and RAILPACK_PHP_ROOT_DIR (Task 4 SEC-2). A denied
// variable is not a Railpack plan secret, so Railpack's build steps do not
// get it either (unless the repo's railpack.json lists it under "secrets");
// a Dockerfile build and the running container do (STAFF-3/SEC-4).
func prepareDenied(k string) bool {
	u := strings.ToUpper(k)
	if slices.Contains(prepareDeniedExact, u) {
		return true
	}
	for _, p := range prepareDeniedPrefixes {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	if strings.HasPrefix(u, "RAILPACK_") {
		return !railpackAllowedEnv(k)
	}
	return false
}

// railpackEnvName is the variable-name charset of railpack 0.46.2's `--env`
// parser (core/app/environment.go FromEnvs: `([A-Za-z0-9_+\-]*)(?:=?)(.*)`).
// Any other character ends the name there, so `--env my.key` would become a
// variable "my" with the value ".key", and a plan secret "my" that buildx
// cannot supply (Task 6 STAFF-2). runtime.ValidEnvKey admits '.'.
var railpackEnvName = regexp.MustCompile(`^[A-Za-z0-9_+-]+$`)

// prepareEnv is what `railpack prepare` gets on top of the base env: the
// allowed user variables (names in the argv as bare `--env K`, values only
// in the process env) and GITHUB_TOKEN when the worker has a token. keys are
// already valid and sorted; a denied key is skipped with a warning naming it.
//
// hints are key-only hints for a RAILPACK_* name that is denied or has a
// value prepareValueOK refuses (ruling 6); never a value.
func (b Builder) prepareEnv(keys []string, env map[string]string) (args []string, procEnv map[string]string, hints []string) {
	procEnv = map[string]string{}
	for _, k := range keys {
		if !railpackEnvName.MatchString(k) {
			b.Log.Warn("detect: not passing a variable to Railpack (its name has a character Railpack cannot read, such as '.'); Railpack's build steps do not get it either, only a Dockerfile build and the running container", "key", k)
			continue
		}
		if prepareDenied(k) {
			b.Log.Warn("detect: not passing a variable to Railpack (reserved name); Railpack's build steps do not get it either, only a Dockerfile build and the running container", "key", k)
			if strings.HasPrefix(strings.ToUpper(k), "RAILPACK_") {
				hints = append(hints, hintReservedRailpack(k))
			}
			continue
		}
		if !prepareValueOK(k, env[k]) {
			b.Log.Warn("detect: not passing a variable to Railpack (unsupported value)", "key", k)
			hints = append(hints, hintUnsupportedValue(k))
			continue
		}
		args = append(args, "--env", k)
		procEnv[k] = env[k]
	}
	if b.GitHubToken != "" {
		procEnv["GITHUB_TOKEN"] = b.GitHubToken
	}
	return args, procEnv, hints
}

// envRunner is b.R as a runtime.EnvRunner, or ErrWorkerMisconfigured: values
// must never fall back to the argv or the worker's own env.
func (b Builder) envRunner() (runtime.EnvRunner, error) {
	er, ok := b.R.(runtime.EnvRunner)
	if !ok {
		return nil, fmt.Errorf("build runner cannot pass variables: %w", ErrWorkerMisconfigured)
	}
	return er, nil
}
