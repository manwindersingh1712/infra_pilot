package build

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"infrapilot/internal/runtime"
)

const (
	// DefaultPrepareTimeout bounds `railpack prepare` when PrepareTimeout is
	// zero (the RAILPACK_PREPARE_TIMEOUT_SECONDS default).
	DefaultPrepareTimeout = 2 * time.Minute

	// Railpack's exit codes ("Running Railpack in Production", v0.46.2).
	railpackExitFailure   = 1  // the app cannot be planned
	railpackExitTransient = 75 // e.g. a network error downloading mise

	planFile = "railpack-plan.json"
	infoFile = "railpack-info.json"

	// railpackConfigFile is the config file Railpack itself reads from the
	// build context (CTO-7: honoured and surfaced, never parsed here).
	railpackConfigFile = "railpack.json"

	// railpackMiseRoot is where railpack 0.46.2 keeps mise (core/mise); its
	// messages name it, so it is scrubbed like a worker path.
	railpackMiseRoot = "/tmp/railpack"

	// Output bounds (Task 4 step 7; the scrubber's own are in scrub.go).
	maxRailpackFileBytes = 4 << 20 // info and plan files
	maxVersions          = 20
	maxVersionBytes      = 100
)

func (b Builder) prepareTimeout() time.Duration {
	if b.PrepareTimeout > 0 {
		return b.PrepareTimeout
	}
	return DefaultPrepareTimeout
}

func (b Builder) railpackBin() string {
	if b.RailpackBin != "" {
		return b.RailpackBin
	}
	return "railpack"
}

// detectScrubber is Detect's scrub list (Task 4 step 7): the GitHub token,
// the variable values, the repo URL credentials, and the repo dir, work dir,
// BUILD_WORKDIR and Railpack's mise dir.
//
// extra are more values to mask: BuildAndPush adds the cache-key and the
// secrets-hash (Task 5 R2-6), so neither reaches the build log.
func (b Builder) detectScrubber(in DetectInput, repoDir, workDir string, extra ...string) scrubber {
	secrets := append([]string{b.GitHubToken}, extra...)
	secrets = append(secrets, urlSecrets(in.RepoURL)...)
	keys := make([]string, 0, len(in.BuildEnv))
	for k := range in.BuildEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		secrets = append(secrets, in.BuildEnv[k])
	}
	secrets = append(secrets, in.ScrubValues...)
	secrets = append(secrets, b.access.scrubValues()...) // the clone token (Plan 5)
	return newScrubber(secrets, []scrubPath{
		{Path: repoDir, Label: "<repo>"},
		{Path: workDir, Label: "<workdir>"},
		{Path: b.WorkRoot, Label: "<builds>"},
		{Path: railpackMiseRoot, Label: "<railpack>"},
	})
}

// railpackInfo is the part of the --info-out file Detect reads (core.BuildResult
// without the plan). Unknown fields are ignored.
type railpackInfo struct {
	Success           bool                        `json:"success"`
	DetectedProviders []string                    `json:"detectedProviders"`
	ResolvedPackages  map[string]*resolvedPackage `json:"resolvedPackages"`
	Metadata          map[string]string           `json:"metadata"`
	Logs              []railpackLog               `json:"logs"`
	RailpackVersion   string                      `json:"railpackVersion"`
}

type resolvedPackage struct {
	ResolvedVersion string `json:"resolvedVersion"`
}

// railpackPlan is the part of the --plan-out file Detect reads.
type railpackPlan struct {
	// Secrets are every `--env` name plus railpack.json "secrets"; the
	// frontend mounts each into every step as a required secret (railpack
	// 0.46.2 buildkit/build_llb/build_graph.go; Task 6 STAFF-1).
	Secrets []string `json:"secrets"`
	Deploy  struct {
		StartCommand string `json:"startCommand"`
	} `json:"deploy"`
	Steps []struct {
		Name     string `json:"name"`
		Commands []struct {
			Cmd string `json:"cmd"`
		} `json:"commands"`
	} `json:"steps"`
}

// stepCommands joins the shell commands of the named plan step with " && ".
func (p railpackPlan) stepCommands(name string) string {
	var cmds []string
	for _, s := range p.Steps {
		if s.Name != name {
			continue
		}
		for _, c := range s.Commands {
			if strings.TrimSpace(c.Cmd) != "" {
				cmds = append(cmds, c.Cmd)
			}
		}
	}
	return strings.Join(cmds, " && ")
}

// RailpackVerboseEnv turns Railpack's debug log on, which prints the mise
// env, GITHUB_TOKEN included (Task 3 SEC-R2-1). The worker refuses to start
// with it set; the base env never passes it to prepare and prepareDenied
// keeps a user variable of that name out (Task 6).
const RailpackVerboseEnv = "RAILPACK_VERBOSE"

// ErrWorkerMisconfigured means the worker is wired so that a build cannot run
// safely (no frontend or cache-key secret, a runner that cannot pass
// variables through the env). Retrying on the same worker cannot help:
// BuildImage (Task 5) maps it to a non-retryable worker_misconfigured. The
// message says nothing about why, since it may reach a tenant's build log,
// and names no builder: it covers Dockerfile builds too (Task 6 STAFF-6).
var ErrWorkerMisconfigured = errors.New("build refused: worker misconfigured")

// errOutputTooLarge marks an info or plan file over maxRailpackFileBytes.
var errOutputTooLarge = errors.New("larger than 4 MiB")

// railpack runs `railpack prepare` on the build context and fills res.
//
// The argv carries only the context dir, the output files and the build and
// start commands (commands are not secret, Task 2 STAFF-7); never --verbose
// or any log-level flag, because Railpack's debug log prints the mise env,
// GITHUB_TOKEN included (Task 3 SEC-1). User variables pass as bare
// `--env K` names with the values only in the process env, minus the
// prepareDenied names; GITHUB_TOKEN is added when the worker has a token
// (Task 6, through RunEnv).
//
// keys are the valid variable names, sorted (secretKeys, already warned
// about). Every secret the plan names must be one buildx can supply
// (planSecretValue): otherwise the build would fail in BuildKit with
// "secret X: not found", so Detect fails first with a hint naming the id.
func (b Builder) railpack(ctx context.Context, ctxRoot *os.Root, workDir string, sc scrubber, keys []string, env map[string]string, res *DetectResult) error {
	fi, err := ctxRoot.Lstat(railpackConfigFile)
	switch {
	case err == nil && fi.Mode().IsRegular():
		res.RailpackConfig = railpackConfigFile
	case err == nil:
		return failDetect("railpack.json must be a regular file")
	case !errors.Is(err, fs.ErrNotExist):
		return errors.New("detect: cannot check railpack.json")
	}

	// RAILPACK_VERBOSE in the worker's env never reaches prepare: ExecRunner
	// passes only the allow-listed base env (Task 6), worker startup refuses
	// it anyway, and prepareDenied keeps a user variable of that name out.
	er, err := b.envRunner()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(workDir, 0o750); err != nil {
		return fmt.Errorf("detect: create work dir: %s", sc.text(err.Error()))
	}
	planPath, infoPath := filepath.Join(workDir, planFile), filepath.Join(workDir, infoFile)
	for _, p := range []string{planPath, infoPath} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("detect: remove stale railpack output: %s", sc.text(err.Error()))
		}
	}

	args := []string{"prepare", res.ContextDir, "--hide-pretty-plan", "--plan-out", planPath, "--info-out", infoPath}
	s := res.Effective.Settings
	if s.BuildCommand != nil {
		args = append(args, "--env", railpackBuildCmdEnv+"="+*s.BuildCommand)
	}
	if s.StartCommand != nil {
		args = append(args, "--env", railpackStartCmdEnv+"="+*s.StartCommand)
	}
	envArgs, procEnv, envHints := b.prepareEnv(keys, env)
	args = append(args, envArgs...)

	b.Log.Info("detect: running railpack prepare")
	pctx, cancel := context.WithTimeout(ctx, b.prepareTimeout())
	defer cancel()
	// stdout (the pretty plan, hidden by --hide-pretty-plan) is never used.
	// In a build, prepare's output streams to the [detect] lines (Task 7).
	var err2 error
	if b.detectOut != nil {
		err2 = b.stream(pctx, "", procEnv, b.detectOut, b.railpackBin(), args...)
	} else {
		_, err2 = er.RunEnv(pctx, "", procEnv, b.railpackBin(), args...)
	}
	if err := err2; err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if pctx.Err() != nil {
			return fmt.Errorf("railpack prepare: timed out after %s", b.prepareTimeout())
		}
		return b.prepareFailed(err, workDir, sc)
	}

	var info railpackInfo
	if err := readRailpackJSON(workDir, infoFile, &info); err != nil {
		return outputError(err, "info", sc)
	}
	var plan railpackPlan
	if err := readRailpackJSON(workDir, planFile, &plan); err != nil {
		return outputError(err, "plan", sc)
	}

	start := strings.TrimSpace(plan.Deploy.StartCommand)
	hints := append(authored(envHints...), hintsFor(info, start == "")...)
	if !info.Success || start == "" {
		return failDetectHints(sc.taggedHints(hints))
	}
	ids := slices.Compact(slices.Sorted(slices.Values(plan.Secrets)))
	// SEC-R2-2: at most maxHints hints, and no formatting work per id past
	// the cap (a railpack.json may list very many ids within the 4 MiB cap).
	var missing []string
	more := 0
	for _, id := range ids {
		if _, ok := planSecretValue(id, s, keys, env); ok {
			continue
		}
		if len(missing) == maxHints-1 {
			more++
			continue
		}
		missing = append(missing, fmt.Sprintf("the build needs the secret %q (listed in railpack.json \"secrets\"?), but the service has no variable of that name; add it in Variables or remove it from railpack.json", id))
	}
	if more > 0 {
		missing = append(missing, fmt.Sprintf("and %d more secrets the service has no variable for", more))
	}
	if len(missing) > 0 {
		return failDetect(sc.hints(missing)...)
	}
	res.PlanSecrets = ids
	if res.RailpackConfig != "" {
		hints = append(hints, Hint{Text: hintRailpackConfig})
	}
	res.PlanPath = planPath
	res.Providers = sc.hints(info.DetectedProviders)
	res.Versions = sc.versions(info.ResolvedPackages)
	res.InstallCmd = sc.command(plan.stepCommands("install"))
	res.BuildCmd = sc.command(plan.stepCommands("build"))
	res.StartCmd = sc.command(plan.Deploy.StartCommand)
	res.setHints(sc.taggedHints(append(res.TaggedHints(), hints...)))
	return nil
}

// prepareFailed maps a non-zero prepare exit: 1 is a detect failure (the info
// file, written even then, says why; without it the stderr tail does), 75 and
// anything else are retryable. Only scrubbed text leaves this function.
func (b Builder) prepareFailed(err error, workDir string, sc scrubber) error {
	code, stderr := -1, ""
	var ee *runtime.ExitError
	if errors.As(err, &ee) {
		code, stderr = ee.Code, ee.Stderr
	}
	if code != railpackExitFailure {
		b.Log.Warn("detect: railpack prepare failed", "exitCode", code, "err", sc.text(err.Error()))
		if code == railpackExitTransient {
			return errors.New("railpack prepare: transient failure (exit 75)")
		}
		return fmt.Errorf("railpack prepare: failed (exit %d)", code)
	}
	var info railpackInfo
	ierr := readRailpackJSON(workDir, infoFile, &info)
	switch {
	case ierr == nil:
		hints := hintsFor(info, false)
		if len(hints) == 0 {
			hints = []Hint{{Text: hintNoPlan}}
		}
		return failDetectHints(sc.taggedHints(hints))
	case errors.Is(ierr, fs.ErrNotExist):
		// The tail of stderr, scrubbed before it is cut.
		msg := oneLine(sc.text(stderr))
		if r := []rune(msg); len(r) > maxHintRunes {
			msg = string(r[len(r)-maxHintRunes:])
		}
		if msg == "" {
			return failDetect(hintNoPlan)
		}
		// prepare's own stderr: raw, never shown in summary mode (ruling 2).
		return failDetectHints([]Hint{{Text: msg, Raw: true}})
	default:
		return outputError(ierr, "info", sc)
	}
}

func outputError(err error, which string, sc scrubber) error {
	if errors.Is(err, errOutputTooLarge) {
		return failDetect(fmt.Sprintf("Railpack's %s file is larger than 4 MiB", which))
	}
	return fmt.Errorf("railpack prepare: read the %s file: %s", which, sc.text(err.Error()))
}

// readRailpackJSON decodes a regular file of at most maxRailpackFileBytes from
// the work dir, through an os.Root.
func readRailpackJSON(workDir, name string, v any) error {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	fi, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxRailpackFileBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxRailpackFileBytes {
		return fmt.Errorf("%s: %w", name, errOutputTooLarge)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: invalid JSON", name)
	}
	return nil
}

// versions maps package → resolved version, scrubbed, at most maxVersions
// entries (by name) of at most maxVersionBytes each. Never nil.
func (s scrubber) versions(pkgs map[string]*resolvedPackage) map[string]string {
	names := make([]string, 0, len(pkgs))
	for name, p := range pkgs {
		if p != nil && p.ResolvedVersion != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := map[string]string{}
	for _, name := range names {
		if len(out) == maxVersions {
			break
		}
		k := truncateBytes(oneLine(s.text(name)), maxVersionBytes)
		out[k] = truncateBytes(oneLine(s.text(pkgs[name].ResolvedVersion)), maxVersionBytes)
	}
	return out
}
