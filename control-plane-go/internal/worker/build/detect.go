package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
)

// Builders a DetectResult can name.
const (
	BuilderDockerfile = "dockerfile"
	BuilderRailpack   = "railpack"
)

// DetectInput is what Detect works on: an already-cloned repo (Detect never
// runs git) and a work dir for Railpack's plan and info files.
type DetectInput struct {
	RepoDir   string                // clone root
	WorkDir   string                // where plan.json / info.json go (outside RepoDir)
	Dashboard store.ServiceSettings // the service's settings as stored
	// BuildEnv are the decrypted service variables. prepare gets the valid,
	// not prepareDenied ones: names as bare `--env K`, values only in its
	// process env (Task 6). Their values are scrubbed from every output.
	BuildEnv map[string]string
	// SystemEnv are the system variables (Plan 4 P2-2): prepare gets them
	// like BuildEnv (over a BuildEnv key of the same name), but they are not
	// scrubbed. A detect preview has none.
	SystemEnv map[string]string
	// ScrubValues are more secret values scrubbed like BuildEnv's (Spec.ScrubValues).
	ScrubValues []string
	// RepoURL is used only to scrub its credentials from the output.
	RepoURL string
	// ServiceID and DeploymentID (optional) are added to every log line of
	// this Detect (STAFF-13); Task 11's detect run has no deployment.
	ServiceID    string
	DeploymentID string
	// BuilderForced: the dashboard builder was forced to dockerfile (a legacy
	// docker service, detectInput), so the stored Builder setting is ignored
	// and the missing-Dockerfile hint does not suggest changing it (Task 13
	// PROD-2).
	BuilderForced bool
}

// DetectResult is the builder choice and what Railpack found. Its JSON is the
// public detect card / buildInfo: no env values, no worker paths. Every list
// is [] (never null).
type DetectResult struct {
	Builder    string            `json:"builder"`              // "dockerfile" | "railpack"
	ContextDir string            `json:"-"`                    // absolute build context (root dir applied)
	Dockerfile string            `json:"dockerfile,omitempty"` // relative to ContextDir
	PlanPath   string            `json:"-"`
	Providers  []string          `json:"providers"` // e.g. ["node"]
	Versions   map[string]string `json:"versions"`  // e.g. {"node":"22.11.0"}
	InstallCmd string            `json:"installCommand,omitempty"`
	BuildCmd   string            `json:"buildCommand,omitempty"`
	StartCmd   string            `json:"startCommand,omitempty"`
	Hints      []string          `json:"hints"`
	// HintRaw[i] says Hints[i] is not Infra Pilot's own text (Task 7 ruling
	// 2): summary mode never shows it. Not part of the JSON (Task 11/12 decide
	// how the API read path applies the same rule to buildInfo.hints).
	HintRaw []bool `json:"-"`
	// Effective is the merged, validated settings (effective.settings,
	// effective.origin; STAFF-1). Unlike every other field it is not
	// scrubbed: it holds the owner's own commands as they set them (Task 2
	// STAFF-7: commands are not secrets; STAFF-11), even a variable value the
	// owner pasted into one (which shows as [redacted] in startCommand).
	// buildInfo, and so this field, is shown to members of the workspace only
	// (SEC-3; TestBuildInfoEffectiveIsRawOtherFieldsScrubbed).
	Effective      svcconfig.Effective `json:"effective"`
	ConfigFile     string              `json:"configFile,omitempty"`
	RailpackConfig string              `json:"railpackConfig,omitempty"` // "railpack.json" when present (CTO-7)
	Ignored        []string            `json:"ignored"`                  // RepoConfig.Ignored
	Warnings       []string            `json:"warnings"`                 // RepoConfig.Warnings
	// LegacyImagePorts is set only by the detect preview of a legacy docker
	// service (Plan 4 Task 13, Task 8 PROD-2): the EXPOSEd ports of its last
	// deployed image, sorted ([] when it EXPOSEs none). Absent when the
	// service never deployed or the image could not be inspected; a build's
	// buildInfo never has it.
	LegacyImagePorts *[]int `json:"legacyImagePorts,omitempty"`
	// PlanSecrets are the Railpack plan's secret ids, sorted (names only,
	// never values; Task 6 STAFF-1). Railpack's frontend requires every one,
	// so buildx gets exactly these. Not part of the JSON (not stored).
	PlanSecrets []string `json:"-"`
}

// ErrInvalidRoot means the service's root directory is invalid, missing, not
// a directory or outside the repository (symlink escape included). It wraps
// gitsrc.ErrInvalid; BuildImage (Task 5) maps it, before its gitsrc.ErrInvalid
// branch, to the non-retryable invalid_root_directory. The message never
// names the path.
var ErrInvalidRoot = fmt.Errorf("%w: invalid root directory", gitsrc.ErrInvalid)

// InvalidRootError is ErrInvalidRoot with the reason (Detect's own text or a
// Validate reason, never the path). BuildImage reads Reason through
// errors.As (STAFF-5), not by parsing the message.
type InvalidRootError struct{ Reason string }

func (e *InvalidRootError) Error() string {
	if e.Reason == "" {
		return ErrInvalidRoot.Error()
	}
	return ErrInvalidRoot.Error() + ": " + e.Reason
}

func (e *InvalidRootError) Unwrap() error { return ErrInvalidRoot }

// ErrDetectFailed means the app cannot be built as configured: retrying the
// same source gives the same result (non-retryable detect_failed, Task 5).
// Hints are scrubbed one-liners for the user.
type ErrDetectFailed struct {
	Hints []string
	// Raw[i] says Hints[i] is not Infra Pilot's own text (ruling 2); nil
	// means all are authored.
	Raw []bool
}

func (e *ErrDetectFailed) Error() string { return "detect failed: " + strings.Join(e.Hints, "; ") }

// Tagged is the hints with their origin.
func (e *ErrDetectFailed) Tagged() []Hint { return tagged(e.Hints, e.Raw) }

// TaggedHints is the hints with their origin.
func (d DetectResult) TaggedHints() []Hint { return tagged(d.Hints, d.HintRaw) }

func tagged(texts []string, raw []bool) []Hint {
	out := make([]Hint, len(texts))
	for i, t := range texts {
		out[i] = Hint{Text: t, Raw: i < len(raw) && raw[i]}
	}
	return out
}

// split is the texts and the origin flags of hs.
func split(hs []Hint) ([]string, []bool) {
	texts, raw := make([]string, len(hs)), make([]bool, len(hs))
	for i, h := range hs {
		texts[i], raw[i] = h.Text, h.Raw
	}
	return texts, raw
}

// failDetect is a detect failure with Infra Pilot's own hints.
func failDetect(hints ...string) error { return &ErrDetectFailed{Hints: hints} }

// failDetectHints is a detect failure with tagged hints (already scrubbed).
func failDetectHints(hs []Hint) error {
	texts, raw := split(hs)
	return &ErrDetectFailed{Hints: texts, Raw: raw}
}

// setHints stores tagged hints on res.
func (d *DetectResult) setHints(hs []Hint) { d.Hints, d.HintRaw = split(hs) }

// Detect picks the builder for a cloned repo and, for Railpack, runs
// `railpack prepare` (static analysis: no repo code runs). Order matters:
//
//  0. Normalize and Validate the dashboard settings before anything opens the
//     repo, so a refused rootDirectory is always ErrInvalidRoot (STAFF-1/3).
//  1. Open the repo and the root directory through os.Root (ErrInvalidRoot),
//     then walk the repo once: size cap and the symlink guard (CTO-7).
//  2. Read the repo config file from the root directory, merge it over the
//     dashboard and validate the result.
//  3. Choose the builder: dockerfile needs the Dockerfile as a regular file;
//     auto takes it when present, else Railpack.
//  4. Railpack: railpack.json check, prepare, parse, hints (railpack.go).
//
// Everything returned (result, hints, errors) and logged is scrubbed of the
// GitHub token, variable values, repo URL credentials and worker paths.
func (b Builder) Detect(ctx context.Context, in DetectInput) (DetectResult, error) {
	// b is a copy: the IDs reach every log line below, railpack.go included.
	if in.ServiceID != "" {
		b.Log = b.Log.With("serviceId", in.ServiceID)
	}
	if in.DeploymentID != "" {
		b.Log = b.Log.With("deploymentId", in.DeploymentID)
	}
	dash := in.Dashboard
	svcconfig.Normalize(&dash)
	if err := svcconfig.Validate(dash); err != nil {
		return DetectResult{}, settingsError(err)
	}

	repoDir, err := filepath.Abs(in.RepoDir)
	if err != nil {
		return DetectResult{}, fmt.Errorf("detect: repo dir: %w", err)
	}
	workDir, err := filepath.Abs(in.WorkDir)
	if err != nil {
		return DetectResult{}, fmt.Errorf("detect: work dir: %w", err)
	}
	if within(repoDir, workDir) {
		return DetectResult{}, errors.New("detect: the work dir must be outside the repository")
	}
	sc := b.detectScrubber(in, repoDir, workDir)
	// The one warning per build about an invalid variable name (STAFF-5):
	// BuildAndPush's buildArgs recomputes the keys without logging.
	env := buildVars(in.BuildEnv, in.SystemEnv)
	keys := secretKeys(env, b.Log)

	repo, err := os.OpenRoot(repoDir)
	if err != nil {
		return DetectResult{}, fmt.Errorf("detect: open repository: %s", sc.text(err.Error()))
	}
	defer func() { _ = repo.Close() }()
	ctxRoot, ctxDir := repo, repoDir
	if dash.RootDirectory != nil {
		// os.Root refuses a missing path, a file and any escape (a symlink
		// out of the repo included).
		sub, err := repo.OpenRoot(*dash.RootDirectory)
		if err != nil {
			return DetectResult{}, &InvalidRootError{Reason: "does not exist, is not a directory or is outside the repository"}
		}
		defer func() { _ = sub.Close() }()
		ctxRoot, ctxDir = sub, filepath.Join(repoDir, filepath.FromSlash(*dash.RootDirectory))
	}
	if err := checkRepoTree(repoDir, b.maxRepoBytes()); err != nil {
		return DetectResult{}, err
	}

	repoCfg, err := svcconfig.LoadRepoConfig(ctxRoot)
	if err != nil {
		if errors.Is(err, svcconfig.ErrInvalid) {
			// Names only the file and the key (STAFF-2).
			return DetectResult{}, failDetect(sc.hints([]string{err.Error()})...)
		}
		// An OS error: retryable, and the cause stays in the worker log.
		b.Log.Warn("detect: reading the repo config file failed", "err", sc.text(err.Error()))
		return DetectResult{}, errors.New("detect: cannot read the repo config file")
	}
	eff := mergeSettings(dash, repoCfg)
	// Task 2 Security note: validate what is used, not only the inputs.
	// Pinned through Detect by TestDetectValidatesTheMergedSettings.
	if err := validateEffective(eff); err != nil {
		return DetectResult{}, err
	}

	res := DetectResult{
		ContextDir: ctxDir,
		Providers:  []string{},
		Versions:   map[string]string{},
		Hints:      []string{},
		Effective:  eff,
		ConfigFile: repoCfg.Source,
		Ignored:    sc.hints(repoCfg.Ignored),
		Warnings:   sc.hints(repoCfg.Warnings),
	}

	dockerfile := "Dockerfile"
	if p := eff.Settings.DockerfilePath; p != nil {
		dockerfile = *p
	}
	dockerfileState := fileState(ctxRoot, dockerfile)
	builder := svcconfig.DefaultBuilder
	if eff.Settings.Builder != nil {
		builder = *eff.Settings.Builder
	}
	switch {
	case builder == BuilderDockerfile && dockerfileState == fileMissing:
		return DetectResult{}, failDetect(sc.hint(missingDockerfileHint(eff, dockerfile, in.BuilderForced)))
	case builder == BuilderDockerfile && dockerfileState == fileNotRegular:
		return DetectResult{}, failDetect(sc.hint(notRegularHint(dockerfile)))
	case builder == BuilderDockerfile, builder == svcconfig.DefaultBuilder && dockerfileState == fileRegular:
		res.Builder = BuilderDockerfile
		res.Dockerfile = dockerfile
		res.setHints(sc.taggedHints(authored(argHints(ctxRoot, dockerfile, keys)...)))
		b.Log.Info("detect: building with the Dockerfile")
		return res, nil
	}
	if builder == svcconfig.DefaultBuilder && dockerfileState == fileNotRegular {
		// auto skipped a Dockerfile it may not follow: say so on the card.
		res.setHints(sc.taggedHints(authored(notRegularHint(dockerfile) + "; building with Railpack")))
	}
	res.Builder = BuilderRailpack
	if err := b.railpack(ctx, ctxRoot, workDir, sc, keys, env, &res); err != nil {
		// R2-1: the hints collected above (a skipped Dockerfile) stay in
		// front of Railpack's own, under the same caps.
		var df *ErrDetectFailed
		if len(res.Hints) > 0 && errors.As(err, &df) {
			return DetectResult{}, failDetectHints(sc.taggedHints(append(res.TaggedHints(), df.Tagged()...)))
		}
		return DetectResult{}, err
	}
	b.Log.Info("detect: building with railpack", "providers", res.Providers)
	return res, nil
}

// settingsError maps a Validate error on the settings: a bad rootDirectory is
// ErrInvalidRoot (invalid_root_directory), any other field a detect failure
// that names the field and the reason, never the value.
func settingsError(err error) error {
	var fe *svcconfig.FieldError
	if !errors.As(err, &fe) {
		return failDetect("invalid service settings (set in Settings)")
	}
	if fe.Field == svcconfig.FieldRootDirectory {
		return &InvalidRootError{Reason: fe.Reason}
	}
	return failDetect(fe.Field + ": " + fe.Reason + " (set in Settings)")
}

// validateEffective validates the merged settings before anything uses them
// (Task 2 Security note). Repo values were validated by LoadRepoConfig, so a
// FieldError here is a dashboard value.
func validateEffective(eff svcconfig.Effective) error {
	if err := svcconfig.Validate(eff.Settings); err != nil {
		return settingsError(err)
	}
	return nil
}

// mergeSettings is svcconfig.Merge; a variable only so a test can make the
// merge return invalid settings and pin that Detect validates them.
var mergeSettings = svcconfig.Merge

type fileKind int

const (
	fileMissing    fileKind = iota // absent, or Lstat failed (a missing parent included)
	fileRegular                    // a regular file
	fileNotRegular                 // a symlink, directory or other entry
)

// fileState looks at name in root with Lstat: a symlink is never followed.
func fileState(root *os.Root, name string) fileKind {
	fi, err := root.Lstat(name)
	switch {
	case err != nil:
		return fileMissing
	case fi.Mode().IsRegular():
		return fileRegular
	default:
		return fileNotRegular
	}
}

// missingDockerfileHint is the Task 5 PROD-1 wording; path is relative to
// the root directory. When a repo config file chose the builder, it says so.
func missingDockerfileHint(eff svcconfig.Effective, path string, builderForced bool) string {
	if src := eff.Origin["builder"]; src != "" && src != svcconfig.OriginDashboard && src != svcconfig.OriginDefault {
		return src + " sets the builder to DOCKERFILE, but no Dockerfile was found at " + path +
			". Add a Dockerfile there, or change build.builder in " + src + "." // PROD-5 (b)
	}
	if builderForced {
		return "No Dockerfile found at " + path + ". Add one to the repository, or change Dockerfile Path in Settings."
	}
	return "No Dockerfile found at " + path + ". Add one to the repository, or change Dockerfile Path or the builder in Settings."
}

func notRegularHint(path string) string {
	return path + " is not a regular file (symlinks are not followed)"
}

// within reports whether p is dir or below it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
