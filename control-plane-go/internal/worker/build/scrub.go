package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
)

// Bounds for scrubbed text (Plan 4 Task 4 step 7).
const (
	maxHints        = 20
	maxHintRunes    = 300
	maxCommandBytes = 4096
	// minSecretLen: shorter values are not scrubbed, so a value such as
	// "true" or "prod" cannot mangle the output (Review Focus 4).
	minSecretLen = 8
)

// scrubber is the one scrubber of the build package (Task 4 STAFF-5): Detect
// uses it for everything it returns or logs, and later tasks (build log
// lines, Task 7) are meant to reuse it rather than add another.
//
// Secrets of at least minSecretLen bytes become "[redacted]", in the literal
// form and the forms a tool may print them in (SEC-3: Go-quoted, JSON-escaped,
// and each line of a multi-line value). Each path (and its EvalSymlinks form,
// /private/var on macOS) becomes its label. Any "scheme://user@" userinfo is
// masked. Control and invisible characters (terminal escapes, newlines)
// become spaces.
type scrubber struct {
	repl *strings.Replacer
}

// scrubPath is a worker path and the label that replaces it.
type scrubPath struct {
	Path, Label string
}

var userinfoRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s@]+@`)

func newScrubber(secrets []string, paths []scrubPath) scrubber {
	type pair struct{ old, new string }
	var pairs []pair
	for _, v := range secrets {
		for _, f := range secretForms(v) {
			pairs = append(pairs, pair{f, "[redacted]"})
		}
	}
	for _, p := range paths {
		if p.Path == "" {
			continue
		}
		variants := []string{filepath.Clean(p.Path)}
		if real, err := filepath.EvalSymlinks(p.Path); err == nil {
			variants = append(variants, real)
		}
		for _, v := range variants {
			if len(v) > 1 { // never "/" or "."
				pairs = append(pairs, pair{v, p.Label})
			}
		}
	}
	// strings.Replacer tries the olds in argument order at each position:
	// longest first, so a path wins over its parent and a secret over a
	// shorter one inside it.
	slices.SortStableFunc(pairs, func(a, b pair) int { return len(b.old) - len(a.old) })
	args := make([]string, 0, 2*len(pairs))
	for _, p := range pairs {
		args = append(args, p.old, p.new)
	}
	return scrubber{repl: strings.NewReplacer(args...)}
}

// secretForms returns v and the escaped forms a tool may print it in, each of
// at least minSecretLen bytes, without duplicates (SEC-3).
func secretForms(v string) []string {
	if len(v) < minSecretLen {
		return nil
	}
	forms := []string{}
	add := func(f string) {
		if len(f) >= minSecretLen && !slices.Contains(forms, f) {
			forms = append(forms, f)
		}
	}
	addEscaped := func(v string) {
		add(v)
		q := strconv.Quote(v) // Go %q
		add(q[1 : len(q)-1])
		qa := strconv.QuoteToASCII(v) // Go %+q (Task 4 SEC-R2-2)
		add(qa[1 : len(qa)-1])
		if j, err := json.Marshal(v); err == nil { // JSON, HTML-escaped (<, >, &)
			add(string(j[1 : len(j)-1]))
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err == nil { // JSON, not HTML-escaped
			j := bytes.TrimSpace(buf.Bytes())
			add(string(j[1 : len(j)-1]))
		}
		add(jsonASCII(v)) // JSON with \uXXXX for every non-ASCII rune (SEC-R2-2)
		// Uppercase-hex forms (Jackson, .NET, printf %04X; Task 7 SEC-3).
		add(upperHexEscapes(jsonASCII(v)))
		add(upperHexEscapes(qa[1 : len(qa)-1]))
	}
	addEscaped(v)
	if strings.ContainsAny(v, "\r\n") {
		// The same EOL set as stepWriter (Task 7 SEC-1): a bare CR ends a
		// build-log line too.
		for _, line := range strings.FieldsFunc(v, func(r rune) bool { return r == '\n' || r == '\r' }) {
			if strings.TrimSpace(line) == "" {
				continue // a whitespace-only line would mangle the output (SEC-R2-2)
			}
			addEscaped(line)
		}
	}
	return forms
}

// upperHexEscapesRe matches a \uXXXX, \UXXXXXXXX or \xXX escape.
var upperHexEscapesRe = regexp.MustCompile(`\\(u[0-9a-f]{4}|U[0-9a-f]{8}|x[0-9a-f]{2})`)

// upperHexEscapes upper-cases the hex digits of every escape in s (the
// escape letter stays); "" stays "".
func upperHexEscapes(s string) string {
	return upperHexEscapesRe.ReplaceAllStringFunc(s, func(m string) string { return m[:2] + strings.ToUpper(m[2:]) })
}

// jsonASCII is v as the body of a JSON string with every non-ASCII rune as
// \uXXXX (UTF-16, surrogate pairs above U+FFFF), the form of encoders that
// escape to ASCII (Python's json.dumps, jq -a). ASCII is escaped like
// json.Marshal without HTML escaping. A value with no non-ASCII rune gives
// "" (its other forms already cover it).
func jsonASCII(v string) string {
	ascii := true
	for i := 0; i < len(v); i++ {
		if v[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return ""
	}
	var b strings.Builder
	for _, r := range v {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			fmt.Fprintf(&b, `\u%04x`, r)
		case r < utf8.RuneSelf:
			b.WriteRune(r)
		case r > 0xFFFF:
			r1, r2 := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// urlSecrets are the credentials in a repo URL (gitsrc.URLSecrets: userinfo,
// password, query values) in the forms a tool may print them. Unlike
// gitsrc.Scrub, a short user name is not masked on its own (minSecretLen
// applies), so a name such as "u" cannot mangle the text; userinfoRe masks
// any "scheme://user@" anyway.
func urlSecrets(raw string) []string {
	userinfo, query := gitsrc.URLSecrets(raw)
	return append(userinfo, query...)
}

// text scrubs v and replaces control and invisible characters with spaces.
func (s scrubber) text(v string) string {
	if s.repl != nil { // the zero scrubber masks only userinfo
		v = s.repl.Replace(v)
	}
	v = userinfoRe.ReplaceAllString(v, "${1}****@")
	if !utf8.ValidString(v) {
		v = strings.ToValidUTF8(v, "?")
	}
	return strings.Map(func(r rune) rune {
		if r == '\x1b' || !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, v)
}

// err is e's message scrubbed, as a new error (the cause is dropped: its
// text is what may carry a value; Task 6 SEC-1). Callers must test typed
// errors (errors.Is/As) before calling it (SEC-R2-3).
func (s scrubber) err(e error) error { return errors.New(s.text(e.Error())) }

// untyped returns e unchanged when it is one of the typed errors that
// BuildImage maps by type to fixed or already-scrubbed text (ctx errors,
// gitsrc.ErrInvalid and what wraps it, gitsrc.ErrHostForbidden,
// *gitsrc.ResolveError, ErrRepoUnreachable, *ErrDetectFailed,
// ErrWorkerMisconfigured, ErrBuildTimeout, *RepoTooLargeError,
// *BuildStepFailedError, github.ErrAccessRevoked and github.ErrUnavailable,
// whose texts name a call and a status only); any other
// error is scrubbed (Task 5 SEC-4: git's stderr or an OS error can name
// worker paths) and loses its chain. A new typed error that buildError maps
// must be added here too.
func (s scrubber) untyped(e error) error {
	var re *gitsrc.ResolveError
	var df *ErrDetectFailed
	var tl *RepoTooLargeError
	var bs *BuildStepFailedError
	switch {
	case errors.Is(e, context.Canceled), errors.Is(e, context.DeadlineExceeded),
		errors.Is(e, gitsrc.ErrInvalid), errors.Is(e, gitsrc.ErrHostForbidden),
		errors.As(e, &re), errors.Is(e, ErrRepoUnreachable), errors.As(e, &df),
		errors.Is(e, ErrWorkerMisconfigured), errors.Is(e, ErrBuildTimeout), errors.As(e, &tl),
		errors.As(e, &bs), errors.Is(e, github.ErrAccessRevoked), errors.Is(e, github.ErrUnavailable):
		return e
	}
	return s.err(e)
}

// hint is one scrubbed line of at most maxHintRunes runes. Scrubbing comes
// first, so a secret is never cut in half before it is matched.
func (s scrubber) hint(v string) string { return truncateRunes(oneLine(s.text(v)), maxHintRunes) }

// hints scrubs each entry, drops empty and repeated ones and keeps at most
// maxHints. The result is never nil.
func (s scrubber) hints(list []string) []string {
	out := []string{}
	seen := map[string]struct{}{}
	for _, v := range list {
		if len(out) == maxHints {
			break
		}
		h := s.hint(v)
		if _, dup := seen[h]; h == "" || dup {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

// taggedHints is hints for Hints: each text scrubbed and capped, empty and
// repeated ones dropped (the first occurrence's origin is kept), at most
// maxHints. The result is never nil.
func (s scrubber) taggedHints(list []Hint) []Hint {
	out := []Hint{}
	seen := map[string]struct{}{}
	for _, v := range list {
		if len(out) == maxHints {
			break
		}
		h := s.hint(v.Text)
		if _, dup := seen[h]; h == "" || dup {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, Hint{Text: h, Raw: v.Raw})
	}
	return out
}

// command is a scrubbed command of at most maxCommandBytes bytes.
func (s scrubber) command(v string) string {
	return truncateBytes(strings.TrimSpace(s.text(v)), maxCommandBytes)
}

// oneLine collapses every run of whitespace (newlines included) to a space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// truncateRunes cuts s to at most n runes.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// truncateBytes cuts s to at most n bytes on a rune boundary.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
