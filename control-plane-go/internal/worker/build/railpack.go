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
func (b Builder) detectScrubber(in DetectInput, repoDir, workDir string) scrubber {
	secrets := []string{b.githubToken}
	secrets = append(secrets, urlSecrets(in.RepoURL)...)
	keys := make([]string, 0, len(in.BuildEnv))
	for k := range in.BuildEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		secrets = append(secrets, in.BuildEnv[k])
	}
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
	Deploy struct {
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
// with it set, and Detect refuses to run prepare.
const RailpackVerboseEnv = "RAILPACK_VERBOSE"

// ErrWorkerMisconfigured means the worker's environment makes prepare unsafe
// to run (RAILPACK_VERBOSE set). Retrying on the same worker cannot help:
// BuildImage (Task 5) maps it to a non-retryable worker_misconfigured. The
// message says nothing about why, since it may reach a tenant's build log.
var ErrWorkerMisconfigured = errors.New("railpack prepare refused: worker misconfigured")

// errOutputTooLarge marks an info or plan file over maxRailpackFileBytes.
var errOutputTooLarge = errors.New("larger than 4 MiB")

// railpack runs `railpack prepare` on the build context and fills res.
//
// The argv carries only the context dir, the output files and the build and
// start commands (commands are not secret, Task 2 STAFF-7); never --verbose
// or any log-level flag, because Railpack's debug log prints the mise env,
// GITHUB_TOKEN included (Task 3 SEC-1). User variables are not passed yet
// (Task 6: names in the argv, values only as process env).
func (b Builder) railpack(ctx context.Context, ctxRoot *os.Root, workDir string, sc scrubber, res *DetectResult) error {
	fi, err := ctxRoot.Lstat(railpackConfigFile)
	switch {
	case err == nil && fi.Mode().IsRegular():
		res.RailpackConfig = railpackConfigFile
	case err == nil:
		return failDetect("railpack.json must be a regular file")
	case !errors.Is(err, fs.ErrNotExist):
		return errors.New("detect: cannot check railpack.json")
	}

	// Task 3 SEC-R2-1: RAILPACK_VERBOSE turns Railpack's debug log on just
	// like --verbose. ExecRunner passes the worker's environment to prepare
	// (until Task 6's allow-listed base env), so refuse to run it at all.
	// Worker startup refuses it too (cmd/worker); this is defence in depth,
	// with a neutral message because it may reach a tenant's build log.
	if _, set := os.LookupEnv(RailpackVerboseEnv); set {
		return ErrWorkerMisconfigured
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
		args = append(args, "--env", "RAILPACK_BUILD_CMD="+*s.BuildCommand)
	}
	if s.StartCommand != nil {
		args = append(args, "--env", "RAILPACK_START_CMD="+*s.StartCommand)
	}

	b.Log.Info("detect: running railpack prepare")
	pctx, cancel := context.WithTimeout(ctx, b.prepareTimeout())
	defer cancel()
	// stdout (the pretty plan, hidden anyway) is never used.
	if _, err := b.R.Run(pctx, "", b.railpackBin(), args...); err != nil {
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
	hints := hintsFor(info, start == "")
	if !info.Success || start == "" {
		return failDetect(sc.hints(hints)...)
	}
	if res.RailpackConfig != "" {
		hints = append(hints, hintRailpackConfig)
	}
	res.PlanPath = planPath
	res.Providers = sc.hints(info.DetectedProviders)
	res.Versions = sc.versions(info.ResolvedPackages)
	res.InstallCmd = sc.command(plan.stepCommands("install"))
	res.BuildCmd = sc.command(plan.stepCommands("build"))
	res.StartCmd = sc.command(plan.Deploy.StartCommand)
	res.Hints = sc.hints(append(slices.Clone(res.Hints), hints...))
	return nil
}

// prepareFailed maps a non-zero prepare exit: 1 is a detect failure (the info
// file, written even then, says why; without it the stderr tail does), 75 and
// anything else are retryable. Only scrubbed text leaves this function.
func (b Builder) prepareFailed(err error, workDir string, sc scrubber) error {
	code := -1
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		code = ec.ExitCode()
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
			hints = []string{hintNoPlan}
		}
		return failDetect(sc.hints(hints)...)
	case errors.Is(ierr, fs.ErrNotExist):
		// The tail of stderr, scrubbed before it is cut.
		msg := oneLine(sc.text(stderrOf(err.Error())))
		if r := []rune(msg); len(r) > maxHintRunes {
			msg = string(r[len(r)-maxHintRunes:])
		}
		if msg == "" {
			msg = hintNoPlan
		}
		return failDetect(msg)
	default:
		return outputError(ierr, "info", sc)
	}
}

// stderrOf strips ExecRunner's "<name> <sub>: <cause>: " prefix.
func stderrOf(msg string) string {
	if _, rest, ok := strings.Cut(msg, ": exit status "); ok {
		if _, tail, ok := strings.Cut(rest, ": "); ok {
			return tail
		}
	}
	return msg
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
