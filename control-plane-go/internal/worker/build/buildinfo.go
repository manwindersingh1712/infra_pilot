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

// BuildInfo is the JSON a deployment stores as buildInfo: the DetectResult
// (scrubbed in Detect: no env values, no worker paths, except `effective`,
// which holds the owner's own commands raw; buildInfo is owner-only, SEC-3), at most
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
