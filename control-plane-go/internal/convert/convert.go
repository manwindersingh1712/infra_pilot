// Package convert turns a legacy build service (docker, nodejs, nextjs,
// react) into an app service (Plan 4 Task 13). It is shared by
// `migrate convert-services` and POST /services/{id}/convert: both run a
// detect preview first (a DetectRun written with a detect.requested outbox
// event, filled by the worker's DetectWorkflow) and then call Run with the
// finished run.
//
// The proposal keeps today's behaviour where the new build differs:
//   - nodejs/nextjs/react: builder stays auto (Railpack, or the repo's
//     Dockerfile), targetPort stays unset (the app gets PORT).
//   - docker: builder dockerfile (as its builds are forced today), and targetPort = the last deployed image's
//     EXPOSEd port when it EXPOSEs exactly one (Task 8 PROD-2).
//
// A failed detect is never converted (generated Dockerfiles are never
// written into a repo). Proposed settings go through svcconfig.Normalize and
// svcconfig.Validate before they are applied; no command is ever written
// into a Dockerfile or a log line.
package convert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
)

// MaxDetectAge: a conversion needs a done detect run that finished less
// than this ago (else CodeDetectStale).
const MaxDetectAge = time.Hour

// Problem codes: why a service is not converted. A failed detect run is
// reported by its own failure code (detect_failed, invalid_build_source, ...).
const (
	CodeNotApplicable     = "convert_not_applicable" // not a legacy build type (any more)
	CodeDetectRunNotFound = "detect_run_not_found"
	CodeDetectNotDone     = "detect_not_done" // queued, running or failed
	CodeDetectStale       = "detect_stale"
	CodeInvalidPort       = "invalid_port_variable"
	CodeInvalidSettings   = "invalid_settings"
)

// Change codes: the "What changes" lines (Task 12 Product texts).
const (
	ChangeTargetPort   = "target_port"
	ChangeNoSinglePort = "no_single_port"
	ChangeNodeEnv      = "node_env_dropped"
	ChangePortVariable = "port_variable"
	ChangeRepoConfig   = "repo_config"
	ChangeBuilder      = "builder_dockerfile"
)

// Change is one "What changes" line: a code, the port for target_port, and
// the text (Infra Pilot's own sentence; a repo_config text names the config
// file, the key and, for scalar keys, the validated value, never a command).
type Change struct {
	Code string `json:"code"`
	Port int    `json:"port,omitempty"`
	Text string `json:"text"`
}

// Problem is why a service is not converted: a code, the settings field for
// invalid_settings, and a text without values.
type Problem struct {
	Code  string
	Field string
	Text  string
}

func (p *Problem) Error() string { return p.Code + ": " + p.Text }

// Detected is the part of a done detect run's result (the public
// DetectResult JSON) that the proposal reads.
type Detected struct {
	Builder          string              `json:"builder"`
	Providers        []string            `json:"providers"`
	StartCommand     string              `json:"startCommand"`
	ConfigFile       string              `json:"configFile"`
	Effective        svcconfig.Effective `json:"effective"`
	LegacyImagePorts *[]int              `json:"legacyImagePorts"`
}

// Input is what Propose decides from.
type Input struct {
	Service  store.Service // as stored (legacy type)
	Detected Detected
	PortVar  *string // the decrypted PORT variable; nil when the service has none
}

// Proposal is the service's settings after the conversion (its type becomes
// app) and the lines that describe what changes.
type Proposal struct {
	Settings store.ServiceSettings `json:"settings"`
	Changes  []Change              `json:"changes"`
}

// Texts of the fixed change lines (Task 12 Product, final).
const (
	textNoSinglePort = "Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it)."
	textNodeEnv      = "NODE_ENV=production will no longer be set; add it under Variables if your app needs it."
	textBuilder      = "Builder will be set to Dockerfile, which this service builds with today (the old builder ignored the saved Builder setting)."
	textPortVariable = "Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps."
)

func textTargetPort(p int) string {
	return fmt.Sprintf("Target port will be set to %d, the port your image declares.", p)
}

// Propose computes the proposal for a legacy service from a done detect
// run. A *Problem means the service is not converted.
func Propose(in Input) (Proposal, *Problem) {
	typ := in.Service.ServiceType
	if !store.IsLegacyBuildType(typ) {
		return Proposal{}, &Problem{Code: CodeNotApplicable, Text: "only docker, nodejs, nextjs and react services are converted"}
	}
	if in.PortVar != nil {
		if _, ok := runtime.ParsePort(*in.PortVar); !ok {
			return Proposal{}, &Problem{Code: CodeInvalidPort, Text: "the PORT variable must be a whole number from 1 to 65535"}
		}
	}
	s := in.Service.Settings
	changes := []Change{}
	if typ == store.TypeDocker {
		// docker → builder dockerfile, as every legacy docker build and its
		// detect preview force it today (build.detectInput; a repo config
		// file still wins). A saved builder other than auto was ignored by
		// the old builder: say that it is replaced (STAFF-1, PROD-3).
		saved := s.Builder
		s.Builder = ptr("dockerfile")
		if saved != nil && *saved != svcconfig.DefaultBuilder && *saved != "dockerfile" && in.Detected.Builder == "dockerfile" {
			changes = append(changes, Change{Code: ChangeBuilder, Text: textBuilder})
		}
		if s.TargetPort == nil {
			if p := in.Detected.LegacyImagePorts; p != nil && len(*p) == 1 {
				s.TargetPort = ptr((*p)[0])
				changes = append(changes, Change{Code: ChangeTargetPort, Port: (*p)[0], Text: textTargetPort((*p)[0])})
			} else if in.PortVar == nil {
				changes = append(changes, Change{Code: ChangeNoSinglePort, Text: textNoSinglePort})
			}
		}
	} else if s.TargetPort == nil && in.PortVar == nil {
		changes = append(changes, Change{Code: ChangePortVariable, Text: textPortVariable})
	}
	// Legacy types always got NODE_ENV=production; app services only for a
	// Railpack node build.
	if !slices.Contains(in.Detected.Providers, "node") {
		changes = append(changes, Change{Code: ChangeNodeEnv, Text: textNodeEnv})
	}
	changes = append(changes, repoNotices(typ, in.Detected)...)

	svcconfig.Normalize(&s)
	if err := svcconfig.Validate(s); err != nil {
		var fe *svcconfig.FieldError
		if errors.As(err, &fe) {
			return Proposal{}, &Problem{Code: CodeInvalidSettings, Field: fe.Field, Text: fe.Field + " " + fe.Reason}
		}
		return Proposal{}, &Problem{Code: CodeInvalidSettings, Text: "invalid settings"}
	}
	return Proposal{Settings: s, Changes: changes}, nil
}

// configFiles are the repo config file names an origin may carry.
var configFiles = map[string]bool{"infrapilot.json": true, "railway.json": true, "railway.toml": true}

// deployFields are the deploy settings a repo config file may set (Task 5
// STAFF-1 (c)), in display order.
var deployFields = []string{"healthcheckPath", "healthcheckTimeout", "startCommand", "preDeployCommand", "restartPolicy", "restartMaxRetries"}

// repoNotices are the repo config notices (Task 5 STAFF-1): a notice, not a
// block. Each names the file and the key; scalar values (health check path,
// timeout, restart policy and retries, all validated by LoadRepoConfig) are
// shown, commands never are.
func repoNotices(typ string, d Detected) []Change {
	var out []Change
	eff := d.Effective
	for _, f := range deployFields {
		src := eff.Origin[f]
		if !configFiles[src] {
			continue
		}
		key := svcconfig.RepoKey(f)
		var text string
		switch v := eff.Settings; f {
		case "healthcheckPath":
			if v.HealthcheckPath == nil || !printableASCII(*v.HealthcheckPath) {
				continue
			}
			text = fmt.Sprintf("%s sets %s=%s: deploys now wait for it.", src, key, *v.HealthcheckPath)
		case "healthcheckTimeout":
			if v.HealthcheckTimeout == nil {
				continue
			}
			text = fmt.Sprintf("%s sets %s=%d: the health check now waits up to %d seconds.", src, key, *v.HealthcheckTimeout, *v.HealthcheckTimeout)
		case "startCommand":
			text = fmt.Sprintf("%s sets %s: the container now starts with that command.", src, key)
		case "preDeployCommand":
			text = fmt.Sprintf("%s sets %s: that command now runs before each deploy.", src, key)
		case "restartPolicy":
			p := strings.ToUpper(v.RestartPolicy)
			if !printableASCII(p) || p == "" {
				continue
			}
			text = fmt.Sprintf("%s sets %s=%s: the container now restarts by that policy.", src, key, p)
		case "restartMaxRetries":
			if v.RestartMaxRetries == nil {
				continue
			}
			text = fmt.Sprintf("%s sets %s=%d: the container is now restarted at most %d times after a failure.", src, key, *v.RestartMaxRetries, *v.RestartMaxRetries)
		}
		out = append(out, Change{Code: ChangeRepoConfig, Text: text})
	}
	if src := eff.Origin["builder"]; typ == store.TypeDocker && configFiles[src] && d.Builder == "railpack" {
		out = append(out, Change{Code: ChangeRepoConfig, Text: src + " selects Railpack: your Dockerfile will not be used."})
	}
	return out
}

// printableASCII: no controls, no spaces, nothing outside ASCII (defence in
// depth for a value read back from the database).
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// Decrypter decrypts a stored variable value (secrets.Box).
type Decrypter interface {
	Decrypt(value string) (string, error)
}

// Result is what Run found and, with apply, did.
type Result struct {
	Before   store.Service // the service as read under the lock
	Detected Detected
	Proposal Proposal
	Applied  bool
}

// Run converts service serviceID with the proposal from detect run runID,
// inside tx (call it in InTx): it locks the service row, re-checks the type
// under the lock (SEC-5), requires a done run of that service that finished
// less than MaxDetectAge ago, validates an existing PORT variable, and with
// apply sets serviceType=app and the proposed settings. A *Problem says why
// nothing was converted; store.ErrNotFound means the service is gone.
func Run(ctx context.Context, tx *store.Store, dec Decrypter, serviceID, runID string, apply bool) (Result, error) {
	svc, err := tx.GetServiceForUpdate(ctx, serviceID)
	if err != nil {
		return Result{}, err
	}
	res := Result{Before: svc}
	if !store.IsLegacyBuildType(svc.ServiceType) {
		return res, &Problem{Code: CodeNotApplicable, Text: "only docker, nodejs, nextjs and react services are converted"}
	}
	run, fresh, err := tx.GetServiceDetectRun(ctx, serviceID, runID, MaxDetectAge)
	if errors.Is(err, store.ErrNotFound) {
		return res, &Problem{Code: CodeDetectRunNotFound, Text: "no such detect run for this service"}
	}
	if err != nil {
		return res, err
	}
	if run.Status != store.DetectDone {
		return res, &Problem{Code: CodeDetectNotDone, Text: "the detect run has not finished successfully"}
	}
	if !fresh {
		return res, &Problem{Code: CodeDetectStale, Text: "the detect run is more than an hour old"}
	}
	if err := json.Unmarshal(run.Result, &res.Detected); err != nil {
		return res, &Problem{Code: CodeDetectNotDone, Text: "the detect run has no readable result"}
	}
	portVar, err := portVariable(ctx, tx, dec, serviceID)
	if err != nil {
		return res, err
	}
	prop, problem := Propose(Input{Service: svc, Detected: res.Detected, PortVar: portVar})
	if problem != nil {
		return res, problem
	}
	res.Proposal = prop
	if !apply {
		return res, nil
	}
	if err := tx.UpdateServiceSettings(ctx, serviceID, prop.Settings); err != nil {
		return res, err
	}
	if err := tx.ConvertServiceType(ctx, serviceID, svc.ServiceType, store.TypeApp); err != nil {
		return res, err
	}
	res.Applied = true
	return res, nil
}

// portVariable is the service's decrypted PORT variable, or nil.
func portVariable(ctx context.Context, tx *store.Store, dec Decrypter, serviceID string) (*string, error) {
	vars, err := tx.ListEnvVars(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	for _, v := range vars {
		if v.Key != "PORT" {
			continue
		}
		plain, err := dec.Decrypt(v.Value)
		if err != nil {
			return nil, fmt.Errorf("convert: decrypt PORT: %w", err)
		}
		return &plain, nil
	}
	return nil, nil
}

func ptr[T any](v T) *T { return &v }
