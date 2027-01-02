package build

import (
	"encoding/json"
	"fmt"
)

// MaxBuildInfoBytes caps the serialized buildInfo a deployment stores (Task 1
// review SEC-4).
const MaxBuildInfoBytes = 64 << 10

// Hints that replace the dropped fields of an oversize buildInfo.
const (
	hintInfoHintsDropped    = "Build info was larger than 64 KiB: its hints were dropped."
	hintInfoVersionsDropped = "Build info was larger than 64 KiB: its hints and versions were dropped."
	hintInfoTrimmed         = "Build info was larger than 64 KiB: only the builder and providers were kept."
)

// WithoutRawHints is d without its raw hints (Railpack text passed through,
// not Infra Pilot's own; Task 7 ruling 2) and without the versions entries
// that are not plain (fix round 1, SEC-1). Outside full build logs the worker
// stores buildInfo and the detect preview in this form (Plan 4 Task 11: the
// filter sits on the stored form, so raw text never reaches the database or
// a tenant). Hints stays [] (never nil).
func (d DetectResult) WithoutRawHints() DetectResult {
	var keep []Hint
	for _, h := range d.TaggedHints() {
		if !h.Raw {
			keep = append(keep, h)
		}
	}
	d.setHints(keep)
	// SEC-1: versions follow ruling 2's shape rule for version hints: an
	// entry whose name or value is not plain is dropped (the value can be
	// tenant text or what mise resolved on the worker host, backlog SEC-Q1).
	versions := make(map[string]string, len(d.Versions))
	for k, v := range d.Versions {
		if plainVersionRe.MatchString(k) && plainVersionRe.MatchString(v) {
			versions[k] = v
		}
	}
	d.Versions = versions
	return d
}

// BuildInfo is the JSON a deployment stores as buildInfo: the DetectResult
// (scrubbed in Detect: no env values, no worker paths, except `effective`,
// which holds the service's own commands raw; only workspace members see it, SEC-3), at most
// MaxBuildInfoBytes. Over that it drops the hints, then the versions, saying
// so in one hint; if even that is too large (only possible with very long
// commands) it keeps the builder and the providers alone. A zero
// DetectResult (a legacy build) has no build info: nil.
func (d DetectResult) BuildInfo() (json.RawMessage, error) {
	if d.Builder == "" {
		return nil, nil
	}
	b, err := json.Marshal(d)
	if err != nil || len(b) <= MaxBuildInfoBytes {
		return b, err
	}
	d.Hints = []string{hintInfoHintsDropped}
	if b, err = json.Marshal(d); err != nil || len(b) <= MaxBuildInfoBytes {
		return b, err
	}
	d.Hints = []string{hintInfoVersionsDropped}
	d.Versions = map[string]string{}
	if b, err = json.Marshal(d); err != nil || len(b) <= MaxBuildInfoBytes {
		return b, err
	}
	b, err = json.Marshal(struct {
		Builder   string   `json:"builder"`
		Providers []string `json:"providers"`
		Hints     []string `json:"hints"`
	}{d.Builder, d.Providers, []string{hintInfoTrimmed}})
	if err == nil && len(b) > MaxBuildInfoBytes {
		return nil, fmt.Errorf("build info: %d bytes even when trimmed", len(b))
	}
	return b, err
}
