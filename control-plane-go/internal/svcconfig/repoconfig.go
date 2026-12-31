package svcconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"infrapilot/internal/store"
)

// Config file names, in lookup order. The first one present wins and is the
// only one read.
const (
	FileInfrapilotJSON = "infrapilot.json"
	FileRailwayJSON    = "railway.json"
	FileRailwayTOML    = "railway.toml"
)

var configFiles = []string{FileInfrapilotJSON, FileRailwayJSON, FileRailwayTOML}

const (
	maxConfigBytes     = 64 << 10
	maxIgnored         = 20
	maxIgnoredKeyBytes = 100

	// maxTOMLStructure bounds the '.' count, the '{' + '[' count and the '='
	// count of a railway.toml before it is decoded (SEC-1, SEC-4).
	// BurntSushi/toml takes time and memory quadratic in the depth of a
	// dotted key, a table header or nested inline tables/arrays, and it
	// copies the whole table path for every key, so its cost is depth ×
	// number of keys. The 64 KiB byte cap bounds neither (a 64 KiB dotted
	// key needed ~17 GB of heap; a 511-dot header over ~11k short keys
	// ~0.45 GB). Every key other than a table header needs an '=', so the
	// three counts bound depth × keys. They are plain byte counts, so
	// characters inside strings count too; a real Railway config has a
	// handful of each.
	maxTOMLStructure = 512
)

const (
	warnNixpacks      = "NIXPACKS is treated as RAILPACK"
	warnRootDirectory = "rootDirectory cannot be set in a config file; set Root Directory in the service settings"
)

// RepoConfig is what a repo config file sets. A nil pointer is "not set in the
// file". Values are mapped to the dashboard vocabulary (builder "dockerfile",
// restart policy "on_failure", ...), normalized and validated by
// LoadRepoConfig (STAFF-2): an invalid value is a file error naming the file
// and the key, so a *FieldError from Validate on the merged settings always
// refers to a dashboard value.
//
// RepoConfig is not an API type; DetectResult carries Ignored/Warnings
// (STAFF-R2-3).
type RepoConfig struct {
	Builder            *string
	BuildCommand       *string
	DockerfilePath     *string
	StartCommand       *string
	PreDeployCommand   *string
	HealthcheckPath    *string
	HealthcheckTimeout *int
	RestartPolicy      *string
	RestartMaxRetries  *int

	// Source is the file name that was read ("" when none is present).
	Source string
	// Ignored lists unknown keys ("deploy.numReplicas"), sorted, at most 20,
	// each at most 100 bytes with control characters replaced.
	Ignored []string
	// Warnings are short notes for the user ("NIXPACKS is treated as RAILPACK").
	Warnings []string
}

// fileError is a config-file error. Its text names the file and the key,
// never file content.
type fileError struct{ msg string }

func (e *fileError) Error() string { return e.msg }
func (e *fileError) Unwrap() error { return ErrInvalid }

func fileErr(file, format string, args ...any) error {
	return &fileError{msg: file + ": " + fmt.Sprintf(format, args...)}
}

// LoadRepoConfig reads the first config file present in root (the service's
// root directory): infrapilot.json, then railway.json, then railway.toml.
// None present → zero RepoConfig and nil. A config file must be a regular file
// (a symlink is refused, even one that stays inside the repo) of at most
// 64 KiB.
func LoadRepoConfig(root *os.Root) (RepoConfig, error) {
	for _, name := range configFiles {
		fi, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return RepoConfig{}, fmt.Errorf("config file %s: %w", name, err)
		}
		if !fi.Mode().IsRegular() {
			return RepoConfig{}, fileErr(name, "must be a regular file")
		}
		data, err := readCapped(root, name)
		if err != nil {
			return RepoConfig{}, err
		}
		raw, err := decode(name, data)
		if err != nil {
			return RepoConfig{}, err
		}
		cfg, err := fromMap(name, raw)
		if err != nil {
			return RepoConfig{}, err
		}
		cfg.Source = name
		return cfg, nil
	}
	return RepoConfig{}, nil
}

func readCapped(root *os.Root, name string) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	// Lstat above refused a symlink; check the opened file too, so a swap
	// between the two calls cannot slip a non-regular file in.
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", name, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fileErr(name, "must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", name, err)
	}
	if len(data) > maxConfigBytes {
		return nil, fileErr(name, "config file too large (max 64 KiB)")
	}
	return data, nil
}

func decode(name string, data []byte) (map[string]any, error) {
	if strings.HasSuffix(name, ".toml") {
		// SEC-1, SEC-4: bound the structure (depth and keys) before the
		// quadratic decoder sees it.
		// encoding/json needs no such check: its depth limit (10000) makes a
		// 64 KiB nesting bomb fail in about a millisecond.
		if bytes.Count(data, []byte(".")) > maxTOMLStructure ||
			bytes.Count(data, []byte("{"))+bytes.Count(data, []byte("[")) > maxTOMLStructure ||
			bytes.Count(data, []byte("=")) > maxTOMLStructure {
			return nil, fileErr(name, "config file too complex")
		}
		var m map[string]any
		if _, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&m); err != nil {
			return nil, fileErr(name, "invalid TOML")
		}
		return m, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fileErr(name, "invalid JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fileErr(name, "invalid JSON")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fileErr(name, "must be a JSON object")
	}
	return m, nil
}

// fromMap maps the Railway config shape (build.*, deploy.*) to RepoConfig.
func fromMap(file string, m map[string]any) (RepoConfig, error) {
	var (
		cfg     RepoConfig
		ignored []string
		rootDir bool
	)
	sections := map[string]map[string]any{}
	for k, v := range m {
		switch k {
		case "$schema":
		case "rootDirectory":
			rootDir = true
			ignored = append(ignored, k)
		case "build", "deploy":
			if v == nil {
				continue
			}
			sec, ok := v.(map[string]any)
			if !ok {
				return RepoConfig{}, fileErr(file, "%s must be an object", k)
			}
			sections[k] = sec
		default:
			ignored = append(ignored, k)
		}
	}

	known := map[string]map[string]bool{
		"build": {"builder": true, "buildCommand": true, "dockerfilePath": true},
		"deploy": {"startCommand": true, "preDeployCommand": true, "healthcheckPath": true,
			"healthcheckTimeout": true, "restartPolicyType": true, "restartPolicyMaxRetries": true},
	}
	for name, sec := range sections {
		for k := range sec {
			if k == "rootDirectory" {
				rootDir = true
			}
			if !known[name][k] {
				ignored = append(ignored, name+"."+k)
			}
		}
	}

	var err error
	b, d := sections["build"], sections["deploy"]
	if cfg.BuildCommand, err = str(file, "build.buildCommand", b["buildCommand"]); err != nil {
		return RepoConfig{}, err
	}
	if cfg.DockerfilePath, err = str(file, "build.dockerfilePath", b["dockerfilePath"]); err != nil {
		return RepoConfig{}, err
	}
	if cfg.StartCommand, err = str(file, "deploy.startCommand", d["startCommand"]); err != nil {
		return RepoConfig{}, err
	}
	if cfg.PreDeployCommand, err = preDeploy(file, d["preDeployCommand"]); err != nil {
		return RepoConfig{}, err
	}
	if cfg.HealthcheckPath, err = str(file, "deploy.healthcheckPath", d["healthcheckPath"]); err != nil {
		return RepoConfig{}, err
	}
	if cfg.HealthcheckTimeout, err = integer(file, "deploy.healthcheckTimeout", d["healthcheckTimeout"]); err != nil {
		return RepoConfig{}, err
	}
	if cfg.RestartMaxRetries, err = integer(file, "deploy.restartPolicyMaxRetries", d["restartPolicyMaxRetries"]); err != nil {
		return RepoConfig{}, err
	}

	builder, err := str(file, "build.builder", b["builder"])
	if err != nil {
		return RepoConfig{}, err
	}
	if builder != nil {
		var v string
		switch enumValue(*builder) {
		case "DOCKERFILE":
			v = "dockerfile"
		case "RAILPACK":
			v = "railpack"
		case "NIXPACKS":
			v = "railpack"
			cfg.Warnings = append(cfg.Warnings, warnNixpacks)
		default:
			return RepoConfig{}, fileErr(file, "build.builder must be DOCKERFILE, RAILPACK or NIXPACKS")
		}
		cfg.Builder = &v
	}

	policy, err := str(file, "deploy.restartPolicyType", d["restartPolicyType"])
	if err != nil {
		return RepoConfig{}, err
	}
	if policy != nil {
		var v string
		switch enumValue(*policy) {
		case "ON_FAILURE":
			v = "on_failure"
		case "ALWAYS":
			v = "always"
		case "NEVER":
			v = "never"
		default:
			return RepoConfig{}, fileErr(file, "deploy.restartPolicyType must be ON_FAILURE, ALWAYS or NEVER")
		}
		cfg.RestartPolicy = &v
	}

	if err := normalizeAndValidate(file, &cfg); err != nil {
		return RepoConfig{}, err
	}
	if rootDir {
		cfg.Warnings = append(cfg.Warnings, warnRootDirectory)
	}
	cfg.Ignored = boundKeys(ignored)
	return cfg, nil
}

// railwayKey maps a settings field (its JSON name) to the config file key it
// is read from.
var railwayKey = map[string]string{
	"builder":            "build.builder",
	"buildCommand":       "build.buildCommand",
	"dockerfilePath":     "build.dockerfilePath",
	"startCommand":       "deploy.startCommand",
	"preDeployCommand":   "deploy.preDeployCommand",
	"healthcheckPath":    "deploy.healthcheckPath",
	"healthcheckTimeout": "deploy.healthcheckTimeout",
	"restartPolicy":      "deploy.restartPolicyType",
	"restartMaxRetries":  "deploy.restartPolicyMaxRetries",
}

// RepoKey is the config file key a settings field (its JSON name) is read
// from ("healthcheckPath" → "deploy.healthcheckPath"), or "" for a field no
// config file sets.
func RepoKey(field string) string { return railwayKey[field] }

// normalizeAndValidate runs Normalize and Validate on the file's values
// (STAFF-2), so an error names the file and the key
// ("railway.json: deploy.healthcheckTimeout must be between 1 and 600 seconds"),
// never the value. dockerfilePath is only checked lexically here; Task 4
// checks the file itself.
func normalizeAndValidate(file string, cfg *RepoConfig) error {
	s := store.ServiceSettings{
		Builder:            cfg.Builder,
		DockerfilePath:     cfg.DockerfilePath,
		BuildCommand:       cfg.BuildCommand,
		StartCommand:       cfg.StartCommand,
		PreDeployCommand:   cfg.PreDeployCommand,
		HealthcheckPath:    cfg.HealthcheckPath,
		HealthcheckTimeout: cfg.HealthcheckTimeout,
		RestartMaxRetries:  cfg.RestartMaxRetries,
	}
	if cfg.RestartPolicy != nil {
		s.RestartPolicy = *cfg.RestartPolicy
	}
	Normalize(&s)
	if err := Validate(s); err != nil {
		var fe *FieldError
		if errors.As(err, &fe) {
			key := railwayKey[fe.Field]
			if key == "" {
				key = fe.Field
			}
			return fileErr(file, "%s %s", key, fe.Reason)
		}
		return err
	}
	cfg.Builder = s.Builder
	cfg.DockerfilePath = s.DockerfilePath
	cfg.BuildCommand = s.BuildCommand
	cfg.StartCommand = s.StartCommand
	cfg.PreDeployCommand = s.PreDeployCommand
	cfg.HealthcheckPath = s.HealthcheckPath
	return nil
}

// str reads an optional string. Missing, null and "" are "not set".
func str(file, key string, v any) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, fileErr(file, "%s must be a string", key)
	}
	if s == "" {
		return nil, nil
	}
	return &s, nil
}

// preDeploy reads deploy.preDeployCommand: a string, or an array of strings
// joined with " && " (as Railway allows). An empty array is "not set".
func preDeploy(file string, v any) (*string, error) {
	const key = "deploy.preDeployCommand"
	arr, ok := v.([]any)
	if !ok {
		return str(file, key, v)
	}
	parts := make([]string, 0, len(arr))
	for _, el := range arr {
		s, ok := el.(string)
		if !ok {
			return nil, fileErr(file, "%s must be a string or an array of strings", key)
		}
		// A blank element would leave a dangling "&&" (STAFF-R2-2).
		if strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return nil, nil
	}
	joined := strings.Join(parts, " && ")
	return &joined, nil
}

// integer reads an optional whole number (JSON number or TOML integer).
// Ranges are checked by Validate; this only refuses what does not fit an int32.
func integer(file, key string, v any) (*int, error) {
	var n int64
	switch x := v.(type) {
	case nil:
		return nil, nil
	case json.Number:
		i, err := x.Int64()
		if err != nil {
			return nil, fileErr(file, "%s must be a whole number", key)
		}
		n = i
	case int64:
		n = x
	default:
		return nil, fileErr(file, "%s must be a whole number", key)
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return nil, fileErr(file, "%s is out of range", key)
	}
	i := int(n)
	return &i, nil
}

// boundKeys sorts the ignored keys and bounds them for display: at most
// maxIgnored keys, each at most maxIgnoredKeyBytes of valid UTF-8 with every
// non-printable rune (controls, bidi overrides, zero-width characters, line
// and paragraph separators, non-ASCII spaces) replaced by '?' (SEC-2).
// Nil when there are none.
func boundKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	if len(keys) > maxIgnored {
		keys = keys[:maxIgnored]
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		k = strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return '?'
			}
			return r
		}, k)
		if len(k) > maxIgnoredKeyBytes {
			k = strings.ToValidUTF8(k[:maxIgnoredKeyBytes], "")
		}
		out[i] = k
	}
	return out
}

// enumValue upper-cases a Railway enum value and reads '-' as '_' (OBS-1):
// real repos write "on-failure" for ON_FAILURE.
func enumValue(v string) string {
	return strings.ReplaceAll(strings.ToUpper(v), "-", "_")
}
