package svcconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

const fullRailwayJSON = `{
  "$schema": "https://railway.com/railway.schema.json",
  "build": {
    "builder": "DOCKERFILE",
    "buildCommand": "npm run build",
    "dockerfilePath": "docker/Dockerfile"
  },
  "deploy": {
    "startCommand": "node server.js",
    "preDeployCommand": "npm run migrate",
    "healthcheckPath": "/healthz",
    "healthcheckTimeout": 120,
    "restartPolicyType": "ALWAYS",
    "restartPolicyMaxRetries": 3
  }
}`

const fullRailwayTOML = `"$schema" = "https://railway.com/railway.schema.json"

[build]
builder = "DOCKERFILE"
buildCommand = "npm run build"
dockerfilePath = "docker/Dockerfile"

[deploy]
startCommand = "node server.js"
preDeployCommand = "npm run migrate"
healthcheckPath = "/healthz"
healthcheckTimeout = 120
restartPolicyType = "ALWAYS"
restartPolicyMaxRetries = 3
`

func repoWith(t *testing.T, files map[string]string) *os.Root {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return openRoot(t, dir)
}

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func wantFull(source string) RepoConfig {
	return RepoConfig{
		Builder:            sp("dockerfile"),
		BuildCommand:       sp("npm run build"),
		DockerfilePath:     sp("docker/Dockerfile"),
		StartCommand:       sp("node server.js"),
		PreDeployCommand:   sp("npm run migrate"),
		HealthcheckPath:    sp("/healthz"),
		HealthcheckTimeout: ip(120),
		RestartPolicy:      sp("always"),
		RestartMaxRetries:  ip(3),
		Source:             source,
	}
}

func TestLoadRepoConfigNone(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{"README.md": "hi"}))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, RepoConfig{}) || cfg.Source != "" {
		t.Fatalf("got %+v, want zero", cfg)
	}
}

func TestLoadRepoConfigRailwayJSON(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": fullRailwayJSON}))
	if err != nil {
		t.Fatal(err)
	}
	if want := wantFull("railway.json"); !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got  %+v\nwant %+v", cfg, want)
	}
}

func TestLoadRepoConfigRailwayTOMLMatchesJSON(t *testing.T) {
	fromJSON, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": fullRailwayJSON}))
	if err != nil {
		t.Fatal(err)
	}
	fromTOML, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.toml": fullRailwayTOML}))
	if err != nil {
		t.Fatal(err)
	}
	if fromTOML.Source != "railway.toml" {
		t.Fatalf("source = %q", fromTOML.Source)
	}
	fromTOML.Source = fromJSON.Source
	if !reflect.DeepEqual(fromJSON, fromTOML) {
		t.Fatalf("toml %+v\njson %+v", fromTOML, fromJSON)
	}
}

func TestLoadRepoConfigInfrapilotWins(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"infrapilot.json": `{"deploy":{"startCommand":"from-infrapilot"}}`,
		"railway.json":    `{"deploy":{"startCommand":"from-railway"}}`,
		"railway.toml":    "[deploy]\nstartCommand = \"from-toml\"\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Source != "infrapilot.json" || cfg.StartCommand == nil || *cfg.StartCommand != "from-infrapilot" {
		t.Fatalf("got %+v", cfg)
	}
}

func TestLoadRepoConfigRailwayJSONBeforeTOML(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{"deploy":{"startCommand":"from-railway"}}`,
		"railway.toml": "[deploy]\nstartCommand = \"from-toml\"\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Source != "railway.json" || *cfg.StartCommand != "from-railway" {
		t.Fatalf("got %+v", cfg)
	}
}

// Only the first file present is read: a broken lower-priority file does not
// matter.
func TestLoadRepoConfigOnlyFirstRead(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"infrapilot.json": `{}`,
		"railway.json":    `{not json`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Source != "infrapilot.json" {
		t.Fatalf("got %+v", cfg)
	}
}

func TestLoadRepoConfigTooLarge(t *testing.T) {
	big := `{"deploy":{"startCommand":"` + strings.Repeat("x", 65*1024) + `"}}`
	_, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": big}))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "config file too large") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRepoConfigExactlyAtCap(t *testing.T) {
	prefix, suffix := `{"deploy":{"startCommand":"x"},"padding":"`, `"}`
	body := prefix + strings.Repeat("x", maxConfigBytes-len(prefix)-len(suffix)) + suffix
	if len(body) != maxConfigBytes {
		t.Fatalf("fixture is %d bytes", len(body))
	}
	if _, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": body})); err != nil {
		t.Fatalf("a file of exactly 64 KiB must load: %v", err)
	}
}

func TestLoadRepoConfigInvalidJSON(t *testing.T) {
	const sentinel = "sentinel-content-xyz"
	_, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": `{"deploy": ` + sentinel}))
	if !errors.Is(err, ErrInvalid) || err.Error() != "railway.json: invalid JSON" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("error echoes file content: %v", err)
	}
}

func TestLoadRepoConfigInvalidTOML(t *testing.T) {
	const sentinel = "sentinel-content-xyz"
	_, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.toml": "[deploy\n" + sentinel}))
	if !errors.Is(err, ErrInvalid) || err.Error() != "railway.toml: invalid TOML" {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRepoConfigNotAnObject(t *testing.T) {
	for _, body := range []string{`[]`, `"x"`, `null`, `{"deploy": "x"}`, `{"build": []}`} {
		_, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": body}))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err = %v", body, err)
		}
	}
}

func TestLoadRepoConfigSymlinkOutside(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "railway.json")); err != nil {
		t.Fatal(err)
	}
	_, err := LoadRepoConfig(openRoot(t, dir))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "railway.json") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "/etc") {
		t.Fatalf("error names the link target: %v", err)
	}
}

// os.Root follows a link whose target stays inside the root, so the Lstat
// check is what refuses this one.
func TestLoadRepoConfigSymlinkInside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", filepath.Join(dir, "infrapilot.json")); err != nil {
		t.Fatal(err)
	}
	_, err := LoadRepoConfig(openRoot(t, dir))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "infrapilot.json") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRepoConfigDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "railway.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRepoConfig(openRoot(t, dir)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRepoConfigPreDeployArray(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{"deploy":{"preDeployCommand":["npm run migrate","npm run seed"]}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PreDeployCommand == nil || *cfg.PreDeployCommand != "npm run migrate && npm run seed" {
		t.Fatalf("got %+v", cfg.PreDeployCommand)
	}
	cfg, err = LoadRepoConfig(repoWith(t, map[string]string{
		"railway.toml": "[deploy]\npreDeployCommand = [\"a\", \"b\"]\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if *cfg.PreDeployCommand != "a && b" {
		t.Fatalf("toml got %q", *cfg.PreDeployCommand)
	}
}

func TestLoadRepoConfigPreDeployArrayNonString(t *testing.T) {
	_, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{"deploy":{"preDeployCommand":["a", 1]}}`,
	}))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "deploy.preDeployCommand") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRepoConfigNixpacks(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": `{"build":{"builder":"NIXPACKS"}}`}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Builder == nil || *cfg.Builder != "railpack" {
		t.Fatalf("builder = %v", cfg.Builder)
	}
	if !reflect.DeepEqual(cfg.Warnings, []string{"NIXPACKS is treated as RAILPACK"}) {
		t.Fatalf("warnings = %v", cfg.Warnings)
	}
}

func TestLoadRepoConfigRailpack(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": `{"build":{"builder":"RAILPACK"}}`}))
	if err != nil {
		t.Fatal(err)
	}
	if *cfg.Builder != "railpack" || len(cfg.Warnings) != 0 {
		t.Fatalf("got %+v", cfg)
	}
}

func TestLoadRepoConfigBadEnumsAndTypes(t *testing.T) {
	const sentinel = "SENTINELVALUE"
	cases := map[string]string{
		"build.builder":                  `{"build":{"builder":"` + sentinel + `"}}`,
		"deploy.restartPolicyType":       `{"deploy":{"restartPolicyType":"` + sentinel + `"}}`,
		"deploy.healthcheckTimeout":      `{"deploy":{"healthcheckTimeout":"` + sentinel + `"}}`,
		"deploy.restartPolicyMaxRetries": `{"deploy":{"restartPolicyMaxRetries":1.5}}`,
		"deploy.startCommand":            `{"deploy":{"startCommand":42}}`,
		"build.buildCommand":             `{"build":{"buildCommand":true}}`,
	}
	for field, body := range cases {
		t.Run(field, func(t *testing.T) {
			_, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": body}))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), field) {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("error echoes the value: %v", err)
			}
		})
	}
}

func TestLoadRepoConfigHugeNumber(t *testing.T) {
	_, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{"deploy":{"healthcheckTimeout":99999999999999999999999}}`,
	}))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRepoConfigIgnored(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{
			"$schema": "x",
			"build": {"watchPatterns": ["src/**"], "builder": "RAILPACK"},
			"deploy": {"numReplicas": 2, "startCommand": "x", "multiRegionConfig": {"us": {}}},
			"environments": {"pr": {}}
		}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"build.watchPatterns", "deploy.multiRegionConfig", "deploy.numReplicas", "environments"}
	if !reflect.DeepEqual(cfg.Ignored, want) {
		t.Fatalf("ignored = %v, want %v", cfg.Ignored, want)
	}
}

// rootDirectory is set outside the repo (as on Railway): in the file it is
// ignored, with a warning, at any level.
func TestLoadRepoConfigRootDirectoryNotAllowed(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"infrapilot.json": `{"rootDirectory": "../x", "build": {"rootDirectory": "/etc"}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Ignored, []string{"build.rootDirectory", "rootDirectory"}) {
		t.Fatalf("ignored = %v", cfg.Ignored)
	}
	if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], "rootDirectory") {
		t.Fatalf("warnings = %v", cfg.Warnings)
	}
}

// Ignored keys come from the repo and are shown in the UI: bounded in count
// and length, control characters replaced.
func TestLoadRepoConfigIgnoredBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"deploy":{`)
	for i := range 100 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"k` + strings.Repeat("z", 300) + string(rune('A'+i%26)) + strings.Repeat("q", i) + `":1`)
	}
	b.WriteString(`,"bad\u0007key":1}}`)
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{"railway.json": b.String()}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Ignored) != maxIgnored {
		t.Fatalf("len(ignored) = %d", len(cfg.Ignored))
	}
	for _, k := range cfg.Ignored {
		if len(k) > maxIgnoredKeyBytes {
			t.Fatalf("ignored key of %d bytes", len(k))
		}
		for _, r := range k {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("control char in %q", k)
			}
		}
	}
	// The control character is replaced, not dropped (STAFF-5).
	if !slices.Contains(cfg.Ignored, "deploy.bad?key") {
		t.Fatalf("ignored = %q, want deploy.bad?key", cfg.Ignored)
	}
}

// SEC-2: format and separator characters (bidi overrides, zero-width, line
// and paragraph separators) are replaced too, so a key cannot display as a
// different name; ordinary non-ASCII letters stay.
func TestBoundKeysNonPrintable(t *testing.T) {
	in := []string{
		"\u202eevil x", "a\u2066b\u2069", "zero\u200bwidth", "j\u200dk", "\ufeffbom",
		"line\u2028sep", "para\u2029sep", "c1\u0085x", "nb\u00a0sp", "ünïcødé", "a b",
	}
	want := []string{
		"?evil x", "a?b?", "zero?width", "j?k", "?bom",
		"line?sep", "para?sep", "c1?x", "nb?sp", "ünïcødé", "a b",
	}
	// boundKeys sorts the raw keys before replacing, so compare as sets.
	got := boundKeys(append([]string(nil), in...))
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("boundKeys(%q)\n got %q\nwant %q", in, got, want)
	}
}

func TestLoadRepoConfigNullAndEmptyAreUnset(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{"build":{"builder":null,"buildCommand":""},"deploy":{"startCommand":null,"preDeployCommand":[]}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Builder != nil || cfg.BuildCommand != nil || cfg.StartCommand != nil || cfg.PreDeployCommand != nil {
		t.Fatalf("got %+v", cfg)
	}
	if cfg.Source != "railway.json" {
		t.Fatalf("source = %q", cfg.Source)
	}
}

func TestLoadRepoConfigInfrapilotSameShape(t *testing.T) {
	body := fullRailwayJSON
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{"infrapilot.json": body}))
	if err != nil {
		t.Fatal(err)
	}
	if want := wantFull("infrapilot.json"); !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got  %+v\nwant %+v", cfg, want)
	}
}

func TestLoadRepoConfigLowercaseEnums(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		"railway.json": `{"build":{"builder":"dockerfile"},"deploy":{"restartPolicyType":"on_failure"}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if *cfg.Builder != "dockerfile" || *cfg.RestartPolicy != "on_failure" {
		t.Fatalf("got %+v", cfg)
	}
}

// STAFF-2: repo values are validated where the file and the key are known.
// The error names the file and the Railway key, never the value, and is not a
// *FieldError (that type always means a dashboard value).
func TestLoadRepoConfigInvalidValues(t *testing.T) {
	const sentinel = "SENTINELVALUE"
	cases := []struct {
		name, file, body, want string
	}{
		{"timeout over cap", FileRailwayJSON, `{"deploy":{"healthcheckTimeout":900}}`,
			"railway.json: deploy.healthcheckTimeout must be between 1 and 600 seconds"},
		{"timeout zero", FileRailwayJSON, `{"deploy":{"healthcheckTimeout":0}}`,
			"railway.json: deploy.healthcheckTimeout must be between 1 and 600 seconds"},
		{"retries over cap", FileInfrapilotJSON, `{"deploy":{"restartPolicyMaxRetries":101}}`,
			"infrapilot.json: deploy.restartPolicyMaxRetries must be between 0 and 100"},
		{"dockerfile dotdot", FileRailwayJSON, `{"build":{"dockerfilePath":"../` + sentinel + `"}}`,
			"railway.json: build.dockerfilePath must not contain .."},
		{"dockerfile absolute", FileRailwayTOML, "[build]\ndockerfilePath = \"/" + sentinel + "\"\n",
			"railway.toml: build.dockerfilePath must be a relative path inside the repository"},
		{"dockerfile dash", FileRailwayJSON, `{"build":{"dockerfilePath":"-` + sentinel + `"}}`,
			"railway.json: build.dockerfilePath must not have a path element starting with -"},
		{"health no slash", FileRailwayJSON, `{"deploy":{"healthcheckPath":"` + sentinel + `"}}`,
			"railway.json: deploy.healthcheckPath must start with /"},
		{"health CRLF", FileRailwayTOML, "[deploy]\nhealthcheckPath = \"/a\\r\\nHost: " + sentinel + "\"\n",
			"railway.toml: deploy.healthcheckPath must be printable ASCII without spaces"},
		{"start multi-line", FileRailwayJSON, `{"deploy":{"startCommand":"run\n` + sentinel + `"}}`,
			"railway.json: deploy.startCommand must be a single line"},
		{"start CR", FileRailwayTOML, "[deploy]\nstartCommand = \"x\\r" + sentinel + "\"\n",
			"railway.toml: deploy.startCommand must be a single line"},
		{"predeploy NUL", FileRailwayJSON, `{"deploy":{"preDeployCommand":["a\u0000` + sentinel + `"]}}`,
			"railway.json: deploy.preDeployCommand must not contain NUL"},
		{"build too long", FileRailwayJSON, `{"build":{"buildCommand":"` + strings.Repeat("x", 4097) + `"}}`,
			"railway.json: build.buildCommand must be at most 4096 bytes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := LoadRepoConfig(repoWith(t, map[string]string{c.file: c.body}))
			if !errors.Is(err, ErrInvalid) || err == nil || err.Error() != c.want {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("error echoes the value: %v", err)
			}
			var fe *FieldError
			if errors.As(err, &fe) {
				t.Fatalf("a repo-value error must not be a *FieldError: %v", err)
			}
		})
	}
}

// Repo values are normalized like dashboard values: paths cleaned, blank
// commands unset.
func TestLoadRepoConfigNormalized(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		FileRailwayJSON: `{"build":{"dockerfilePath":"./docker//Dockerfile","buildCommand":"  "},"deploy":{"startCommand":" \t","preDeployCommand":[" "]}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DockerfilePath == nil || *cfg.DockerfilePath != "docker/Dockerfile" {
		t.Fatalf("dockerfilePath = %v", cfg.DockerfilePath)
	}
	if cfg.BuildCommand != nil || cfg.StartCommand != nil || cfg.PreDeployCommand != nil {
		t.Fatalf("blank commands must be unset: %+v", cfg)
	}
}

// OBS-1: real repos write "on-failure" (AsyncFuncAI/alphaxiv-open); '-' is
// read as '_' in enum values.
func TestLoadRepoConfigHyphenEnums(t *testing.T) {
	for _, c := range []struct{ file, body string }{
		{FileRailwayTOML, "[build]\nbuilder = \"nixpacks\"\n[deploy]\nrestartPolicyType = \"on-failure\"\n"},
		{FileRailwayJSON, `{"deploy":{"restartPolicyType":"ON-FAILURE"}}`},
	} {
		cfg, err := LoadRepoConfig(repoWith(t, map[string]string{c.file: c.body}))
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if cfg.RestartPolicy == nil || *cfg.RestartPolicy != "on_failure" {
			t.Fatalf("%s: restartPolicy = %v", c.file, cfg.RestartPolicy)
		}
	}
	_, err := LoadRepoConfig(repoWith(t, map[string]string{FileRailwayJSON: `{"deploy":{"restartPolicyType":"on--failure"}}`}))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("on--failure: err = %v", err)
	}
}

// STAFF-5: branches that had no failing test.
func TestLoadRepoConfigPreDeployArrayEmptyElements(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		FileRailwayJSON: `{"deploy":{"preDeployCommand":["", "a", ""]}}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PreDeployCommand == nil || *cfg.PreDeployCommand != "a" {
		t.Fatalf("got %v", cfg.PreDeployCommand)
	}
	// STAFF-R2-2: whitespace-only elements are skipped too, so the join
	// never leaves a dangling "&&" (a syntax error under sh -c).
	for _, body := range []string{
		`{"deploy":{"preDeployCommand":["  ", "npm run migrate"]}}`,
		`{"deploy":{"preDeployCommand":["npm run migrate", " "]}}`,
		`{"deploy":{"preDeployCommand":["\t", "npm run migrate", "\n"]}}`,
	} {
		cfg, err = LoadRepoConfig(repoWith(t, map[string]string{FileRailwayJSON: body}))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if cfg.PreDeployCommand == nil || *cfg.PreDeployCommand != "npm run migrate" {
			t.Fatalf("%s: got %v", body, cfg.PreDeployCommand)
		}
	}
	for _, body := range []string{
		`{"deploy":{"preDeployCommand":[""]}}`,
		`{"deploy":{"preDeployCommand":["  ", "\t"]}}`,
	} {
		cfg, err = LoadRepoConfig(repoWith(t, map[string]string{FileRailwayJSON: body}))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if cfg.PreDeployCommand != nil {
			t.Fatalf("%s: got %q, want nil", body, *cfg.PreDeployCommand)
		}
	}
}

func TestLoadRepoConfigTrailingData(t *testing.T) {
	for _, body := range []string{`{} {}`, `{}x`, `{"deploy":{}}]`} {
		_, err := LoadRepoConfig(repoWith(t, map[string]string{FileRailwayJSON: body}))
		if !errors.Is(err, ErrInvalid) || err.Error() != "railway.json: invalid JSON" {
			t.Fatalf("%s: err = %v", body, err)
		}
	}
	// Trailing whitespace is fine.
	if _, err := LoadRepoConfig(repoWith(t, map[string]string{FileRailwayJSON: "{}\n\n  "})); err != nil {
		t.Fatalf("trailing whitespace: %v", err)
	}
}

func TestLoadRepoConfigNullSection(t *testing.T) {
	cfg, err := LoadRepoConfig(repoWith(t, map[string]string{
		FileRailwayJSON: `{"build":{"builder":"RAILPACK"},"deploy":null}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Builder == nil || *cfg.Builder != "railpack" || cfg.StartCommand != nil || len(cfg.Ignored) != 0 {
		t.Fatalf("got %+v", cfg)
	}
}

func TestLoadRepoConfigTOMLFloatForInt(t *testing.T) {
	for _, key := range []string{"healthcheckTimeout", "restartPolicyMaxRetries"} {
		_, err := LoadRepoConfig(repoWith(t, map[string]string{
			FileRailwayTOML: "[deploy]\n" + key + " = 120.0\n",
		}))
		want := "railway.toml: deploy." + key + " must be a whole number"
		if !errors.Is(err, ErrInvalid) || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
}

// STAFF-R2-3: RepoConfig is not an API type (DetectResult carries Ignored and
// Warnings as []), so it has no JSON tags that would suggest encoding it.
func TestRepoConfigHasNoJSONTags(t *testing.T) {
	rt := reflect.TypeFor[RepoConfig]()
	for i := range rt.NumField() {
		if tag, ok := rt.Field(i).Tag.Lookup("json"); ok {
			t.Errorf("RepoConfig.%s has json tag %q", rt.Field(i).Name, tag)
		}
	}
}
