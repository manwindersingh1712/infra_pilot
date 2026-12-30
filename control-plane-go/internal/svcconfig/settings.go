// Package svcconfig validates per-service build and deploy settings, reads the
// optional repo config file (infrapilot.json, railway.json or railway.toml) and
// merges the two the way Railway does: a repo value wins over the dashboard.
//
// It is pure: no DB, no Docker, no network. Repo files are attacker-controlled
// and only opened through an *os.Root.
//
// Commands (build, start, pre-deploy) are plain text in this design (Plan 4
// Task 1 review STAFF-7 / SEC-2): Validate does not try to detect secrets,
// but no error here ever echoes a value.
package svcconfig

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"infrapilot/internal/store"
)

// ErrInvalid is wrapped by every validation and config-file error.
var ErrInvalid = errors.New("invalid service settings")

// Column defaults of the NOT NULL settings (migration 00005).
const (
	DefaultBuilder           = "auto"
	DefaultRestartPolicy     = "on_failure"
	DefaultRestartMaxRetries = 10
)

// FieldRootDirectory is the FieldError.Field of an invalid rootDirectory. Task 4
// maps it to the non-retryable invalid_root_directory (ErrInvalidRoot), and
// Task 11 to the 400 field (STAFF-3).
const FieldRootDirectory = "rootDirectory"

const (
	maxPathBytes        = 255
	maxCommandBytes     = 4096
	maxHealthcheckBytes = 512
)

// FieldError names the invalid field (its JSON name) and why, never the value.
// LoadRepoConfig validates repo values itself and reports them as a file
// error ("railway.json: deploy.healthcheckTimeout ..."), never as a
// FieldError, so a FieldError from Validate on merged settings always refers
// to a value set in the dashboard (STAFF-2).
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }
func (e *FieldError) Unwrap() error { return ErrInvalid }

func invalid(field, reason string) error { return &FieldError{Field: field, Reason: reason} }

// Validate checks s against the rules of Plan 4 Task 2 and the DB CHECK ranges.
// A nil pointer is "not set" and always valid. The first invalid field is
// returned as a *FieldError (wrapping ErrInvalid).
func Validate(s store.ServiceSettings) error {
	if s.RootDirectory != nil {
		if err := relPath(FieldRootDirectory, *s.RootDirectory, true); err != nil {
			return err
		}
	}
	if s.Builder != nil {
		switch *s.Builder {
		case "auto", "dockerfile", "railpack":
		default:
			return invalid("builder", "must be auto, dockerfile or railpack")
		}
	}
	if s.DockerfilePath != nil {
		if err := relPath("dockerfilePath", *s.DockerfilePath, false); err != nil {
			return err
		}
	}
	if err := command("buildCommand", s.BuildCommand, true); err != nil {
		return err
	}
	if err := command("startCommand", s.StartCommand, false); err != nil {
		return err
	}
	if err := command("preDeployCommand", s.PreDeployCommand, true); err != nil {
		return err
	}
	if s.HealthcheckPath != nil {
		p := *s.HealthcheckPath
		if !strings.HasPrefix(p, "/") {
			return invalid("healthcheckPath", "must start with /")
		}
		if len(p) > maxHealthcheckBytes {
			return invalid("healthcheckPath", fmt.Sprintf("must be at most %d bytes", maxHealthcheckBytes))
		}
		for i := 0; i < len(p); i++ {
			// Printable ASCII without space: the path goes into an HTTP
			// request line as is.
			if p[i] <= 0x20 || p[i] >= 0x7f {
				return invalid("healthcheckPath", "must be printable ASCII without spaces")
			}
		}
	}
	if err := between("healthcheckTimeout", s.HealthcheckTimeout, 1, 600, " seconds"); err != nil {
		return err
	}
	switch s.RestartPolicy {
	case "", "on_failure", "always", "never":
	default:
		return invalid("restartPolicy", "must be on_failure, always or never")
	}
	if err := between("restartMaxRetries", s.RestartMaxRetries, 0, 100, ""); err != nil {
		return err
	}
	return between("targetPort", s.TargetPort, 1, 65535, "")
}

// Normalize puts s in canonical form; callers run it before Validate and
// Merge (SEC-3, STAFF-1), so a cleared form field and a missing value mean
// the same thing:
//   - "" is nil for every optional string field;
//   - a command that is empty or only whitespace is nil (otherwise its
//     content is kept exactly as typed);
//   - rootDirectory and dockerfilePath are cleaned with path.Clean
//     ("./apps//api/" → "apps/api"), and a rootDirectory of "." (the repo
//     root) is nil. A path with a ".." element is left as is, so Validate
//     still refuses it (path.Clean would turn "a/../b" into "b").
//
// RestartPolicy "" stays "" (Validate and Merge treat it as unset). Normalize
// replaces pointers and never writes through the caller's strings.
func Normalize(s *store.ServiceSettings) {
	for _, p := range []**string{&s.Builder, &s.HealthcheckPath, &s.Image} {
		if *p != nil && **p == "" {
			*p = nil
		}
	}
	for _, p := range []**string{&s.BuildCommand, &s.StartCommand, &s.PreDeployCommand} {
		if *p != nil && strings.TrimSpace(**p) == "" {
			*p = nil
		}
	}
	s.RootDirectory = cleanPath(s.RootDirectory, true)
	s.DockerfilePath = cleanPath(s.DockerfilePath, false)
}

func cleanPath(p *string, isRoot bool) *string {
	if p == nil || *p == "" {
		return nil
	}
	for _, el := range pathElements(*p) {
		if el == ".." {
			return p
		}
	}
	c := path.Clean(*p)
	if isRoot && c == "." {
		return nil
	}
	return &c
}

// pathElements splits p on '/' and '\' (both count as separators, on every
// OS).
func pathElements(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
}

// relPath checks a repo-relative path: valid UTF-8 of printable runes only
// (no controls, bidi overrides, zero-width characters or line separators;
// ordinary non-ASCII letters and spaces are fine), not absolute, no ".."
// element, no element starting with '-' (so a value can never read as an
// option in an argv), at most 255 bytes. "" and "." (the repo root) are
// accepted only when rootOK. Backslashes count as separators too, so `..\x`
// is refused on every OS. The path is checked against the real tree with
// os.Root later (Task 4).
func relPath(field, p string, rootOK bool) error {
	if len(p) > maxPathBytes {
		return invalid(field, fmt.Sprintf("must be at most %d bytes", maxPathBytes))
	}
	if !utf8.ValidString(p) {
		return invalid(field, "must be valid UTF-8")
	}
	for _, r := range p {
		if !unicode.IsPrint(r) {
			return invalid(field, "must not contain control or invisible characters")
		}
	}
	if p == "" || p == "." {
		if rootOK {
			return nil
		}
		return invalid(field, "must name a file")
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return invalid(field, "must be a relative path inside the repository")
	}
	for _, el := range pathElements(p) {
		if el == ".." {
			return invalid(field, "must not contain ..")
		}
		if strings.HasPrefix(el, "-") {
			return invalid(field, "must not have a path element starting with -")
		}
	}
	return nil
}

func command(field string, c *string, multiline bool) error {
	if c == nil {
		return nil
	}
	if len(*c) > maxCommandBytes {
		return invalid(field, fmt.Sprintf("must be at most %d bytes", maxCommandBytes))
	}
	if strings.ContainsRune(*c, 0) {
		return invalid(field, "must not contain NUL")
	}
	if !multiline && strings.ContainsAny(*c, "\r\n") {
		return invalid(field, "must be a single line")
	}
	return nil
}

// between checks an optional int against [lo, hi]; unit (" seconds") ends
// the reason, so the message gives the limit and its unit (Task 10 Product).
func between(field string, v *int, lo, hi int, unit string) error {
	if v != nil && (*v < lo || *v > hi) {
		return invalid(field, fmt.Sprintf("must be between %d and %d%s", lo, hi, unit))
	}
	return nil
}
