// Package refs is the grammar of reference variables (Plan 4 P2-6, Railway's
// ${{service.VAR}}): a variable value may hold ${{<slug>.<VAR>}} (a variable
// of another service of the same project) and ${{shared.<VAR>}} (a shared
// variable of the project), with optional spaces inside the braces, any
// number of times, with literal text around them. The worker's resolver
// (workflows) and the API (reference keys, canvas suggestions) share it;
// cp-ui/src/lib/references.ts mirrors it.
package refs

import (
	"errors"
	"regexp"
	"strings"
)

// Shared is the namespace of the project's shared variables. It is a
// reserved slug (store.SlugReserved, P2-1 ruling 2): ${{shared.VAR}} is
// always a project variable, never a service.
const Shared = "shared"

// Open starts a reference. A value that holds Open but no well-formed
// reference is used as written.
const Open = "${{"

// re matches one reference. The namespace takes letters of both cases,
// digits, '_' and '-' so that a wrongly cased slug (${{DB.URL}}) is reported
// as unknown instead of being used as written; the key follows
// runtime.ValidEnvKey (a key may hold '.', the first '.' ends the slug,
// which never holds one). The space class is spelled out ([\t\n\f\r ], what
// RE2's \s means) so that cp-ui's pattern, where \s would also match NBSP
// and other Unicode spaces, is the same character for character (P2-6
// STAFF-3). Any text of this form is a reference: there is no escape syntax
// (STAFF-4), so $${{db.X}} is "$" followed by a reference.
var re = regexp.MustCompile(`\$\{\{[\t\n\f\r ]*([A-Za-z0-9_-]+)\.([A-Za-z0-9_][A-Za-z0-9_.-]*)[\t\n\f\r ]*\}\}`)

// Ref is one reference in a value: Start and End are its byte offsets
// (value[Start:End] is the whole ${{…}}).
type Ref struct {
	Namespace  string // a service slug, or Shared
	Key        string
	Start, End int
}

// IsShared reports whether the reference names a shared variable.
func (r Ref) IsShared() bool { return r.Namespace == Shared }

// String is the reference as a user would write it: "<ns>.<KEY>" (no value).
func (r Ref) String() string { return r.Namespace + "." + r.Key }

// Find returns the references of value, in order. nil when there is none.
func Find(value string) []Ref {
	if !strings.Contains(value, Open) {
		return nil
	}
	var out []Ref
	for _, m := range re.FindAllStringSubmatchIndex(value, -1) {
		out = append(out, Ref{Namespace: value[m[2]:m[3]], Key: value[m[4]:m[5]], Start: m[0], End: m[1]})
	}
	return out
}

// NestedWarning is the deployment warning for a variable whose reference names
// a value (ns.KEY) that holds a reference itself.
const NestedWarning = "Variable %s" + nestedMiddle + "%s holds another reference, which was used as written. References are resolved one level only."

const nestedMiddle = ": the value of "

// IsNestedWarning recognises a NestedWarning, also one that was cut: it names
// another service, which not everyone who sees the deployment may know.
func IsNestedWarning(w string) bool {
	return strings.HasPrefix(w, "Variable ") && strings.Contains(w, nestedMiddle)
}

// ErrTooLarge is ReplaceLimit's error for a result longer than its limit.
var ErrTooLarge = errors.New("resolved value too large")

// Replace returns value with every reference replaced by what lookup
// returns for it. lookup is called once per reference, in order; its first
// error stops the replacement and is returned. The result is not bounded:
// the worker uses ReplaceLimit.
func Replace(value string, lookup func(Ref) (string, error)) (string, error) {
	return ReplaceLimit(value, -1, lookup)
}

// ReplaceLimit is Replace with a bound: as soon as the result would be
// longer than limit bytes it stops (before growing the result, and without
// calling lookup for the rest) and returns ErrTooLarge (P2-6 SEC-1: 4,000
// references to a 32 KiB value would otherwise build ~128 MiB). A negative
// limit means none. A value without references is returned as is.
func ReplaceLimit(value string, limit int, lookup func(Ref) (string, error)) (string, error) {
	found := Find(value)
	if len(found) == 0 {
		return value, nil
	}
	var b strings.Builder
	last, n := 0, 0
	grow := func(s string) error {
		if limit >= 0 && len(s) > limit-n {
			return ErrTooLarge
		}
		n += len(s)
		b.WriteString(s)
		return nil
	}
	for _, r := range found {
		if err := grow(value[last:r.Start]); err != nil {
			return "", err
		}
		v, err := lookup(r)
		if err != nil {
			return "", err
		}
		if err := grow(v); err != nil {
			return "", err
		}
		last = r.End
	}
	if err := grow(value[last:]); err != nil {
		return "", err
	}
	return b.String(), nil
}

// IsPure reports whether value is made only of references, back to back
// (no literal text, not even a space): such a value holds no secret of its
// own, so the API lists it unmasked (P2-6 PROD-2).
func IsPure(value string) bool {
	found := Find(value)
	if len(found) == 0 {
		return false
	}
	last := 0
	for _, r := range found {
		if r.Start != last {
			return false
		}
		last = r.End
	}
	return last == len(value)
}

// Expr is the reference expression for ns and key: "${{ns.key}}".
func Expr(ns, key string) string { return Open + ns + "." + key + "}}" }

// Rename returns value with the namespace of every reference to the service
// slug from replaced by to; everything else, the spaces inside the braces
// included, stays as written.
func Rename(value, from, to string) string {
	if !strings.Contains(value, Open) {
		return value
	}
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringSubmatchIndex(value, -1) {
		if value[m[2]:m[3]] != from {
			continue
		}
		b.WriteString(value[last:m[2]])
		b.WriteString(to)
		last = m[3]
	}
	b.WriteString(value[last:])
	return b.String()
}
