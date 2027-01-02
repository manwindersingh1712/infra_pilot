package workflows

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.temporal.io/sdk/temporal"

	"infrapilot/internal/published"
	"infrapilot/internal/refs"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// Reference variables (Plan 4 P2-6, Railway's ${{service.VAR}}). A service
// variable may hold ${{<slug>.<VAR>}} (a variable of a live service of the
// same project) and ${{shared.<VAR>}} (a shared variable of the project),
// several times and with literal text around them (internal/refs). The
// worker resolves them inside the activity that uses the env (BuildImage,
// PreDeploy, RunContainer), before any pull or build, so a value never
// leaves the activity. One level only: a referenced value that holds a
// reference itself is used as written, with a deployment warning.

// refTargetInput is what a reference to a service can read.
type refTargetInput struct {
	ID          string
	Slug        string
	ServiceType string
	// Password is a managed database's generated password ("" = none yet).
	Password string
	// User are the service's own variables (decrypted, INFRAPILOT_ rows
	// already dropped); System its system variables.
	User, System map[string]string
}

// refTarget is a referenced service's variables after precedence: system
// variables win, then the published variables, then the service's own
// (P2-5 STAFF-2 (c)).
type refTarget struct {
	id     string
	slug   string
	vars   map[string]string
	secret map[string]bool // values to scrub from the consumer's output
	// passwords are scrubbed whenever the service is referenced at all: a
	// managed database's password (and its URL-escaped form), which a
	// reference to its URL carries inside a larger value.
	passwords []string
	// needsPassword are the published keys a managed database would have
	// with a password (its URL and password): a reference to one of them
	// before its first deploy is unresolved_reference, not unknown.
	needsPassword map[string]bool
	// published are a managed database's published keys in their fixed
	// order (with or without a password yet): names an unknown_reference
	// suggests (Part 2 gate PROD-4).
	published []string
}

func newRefTarget(in refTargetInput) *refTarget {
	t := &refTarget{id: in.ID, slug: in.Slug, vars: map[string]string{}, secret: map[string]bool{}, needsPassword: map[string]bool{}}
	for k, v := range in.User {
		t.vars[k], t.secret[k] = v, true // every own variable is treated as a secret, like the consumer's
	}
	if store.IsManaged(in.ServiceType) {
		for _, v := range published.Vars(in.ServiceType, in.Slug, in.Password) {
			t.vars[v.Key], t.secret[v.Key] = v.Value, v.Secret
		}
		if in.Password != "" {
			t.passwords = append(t.passwords, in.Password)
			if esc := published.EscapeUserinfo(in.Password); esc != in.Password { // the form inside the URL (STAFF-2)
				t.passwords = append(t.passwords, esc)
			}
		}
		for _, v := range published.Masked(in.ServiceType, in.Slug, true) {
			t.published = append(t.published, v.Key)
		}
		if in.Password == "" {
			for _, v := range published.Masked(in.ServiceType, in.Slug, true) {
				if v.Secret {
					t.needsPassword[v.Key] = true
					delete(t.vars, v.Key) // a user row of that name never stands in for it
				}
			}
		}
	}
	for k, v := range in.System {
		t.vars[k], t.secret[k] = v, false
	}
	return t
}

// refScope is everything the references of one service can read.
type refScope struct {
	services map[string]*refTarget // by slug: live services of the project
	byID     map[string]*refTarget // the same ones, by id
	shared   map[string]string     // decrypted shared variables
	// bound are the store.EnvVar.RefTargets of the consumer's variables that
	// have them, by key. A reference with an entry there goes to the service
	// with that id, whatever its slug is now; one without goes by the slug.
	bound map[string]map[string]string
	// ownMembers: someone has a member grant on the consumer itself now. A
	// reference of a bound variable that has no entry (a project member
	// saved it for a name no service had) then does not resolve: its writer
	// may be limited to this service by now, and it would read whatever
	// takes the name later into a service they control.
	ownMembers bool
}

// refResult is the resolved env, the secret values the references put into
// it (scrubbed from the build log, the pre-deploy log and errors along with
// the env's own values, STAFF-2 (a)) and deployment warnings (keys only).
type refResult struct {
	env      map[string]string
	scrub    []string
	warnings []string
}

// refError is a reference that cannot be resolved, or a value that grows
// too large once resolved. Its message names the variable and the
// reference, never a value.
type refError struct {
	code, key string
	ref       refs.Ref
	// noService: unknown_reference because no live service of the project
	// has the slug (else the service has no such variable; PROD-4).
	noService bool
	// gone: unknown_reference because the service the reference was saved
	// for was deleted.
	gone bool
	// unbound: unknown_reference because the variable was saved for a name
	// no service had, and someone has this service alone now.
	unbound bool
	// total: reference_too_large because of the whole env's cap, not the
	// value's.
	total bool
	// suggest: the referenced managed database's published keys, or the
	// one close to the reference (PROD-4); names only, line() only.
	suggest []string
}

const (
	codeUnknownRef    = "unknown_reference"
	codeUnresolvedRef = "unresolved_reference"
	codeTooLarge      = "reference_too_large"
)

// refTemporalType is the ApplicationError type of each code.
var refTemporalType = map[string]string{
	codeUnknownRef:    "UnknownReference",
	codeUnresolvedRef: "UnresolvedReference",
	codeTooLarge:      "ReferenceTooLarge",
}

// line is the deployment's [error] sentence (source system): keys and the
// reference only, never a value.
func (e *refError) line() string {
	switch {
	case e.code == codeTooLarge && e.total:
		return fmt.Sprintf("Variable %s brings this service's variables over 1 MiB in total once references are resolved. Reference smaller values. [%s]", e.key, e.code)
	case e.code == codeTooLarge:
		return fmt.Sprintf("Variable %s is longer than 32 KiB once its references are resolved. Reference smaller values or split it into several variables. [%s]", e.key, e.code)
	case e.code == codeUnresolvedRef:
		return fmt.Sprintf("Variable %s references %s, which %s publishes only once it has been deployed. Deploy %s first, then deploy this service again. [%s]",
			e.key, e.ref.String(), e.ref.Namespace, e.ref.Namespace, e.code)
	}
	if e.gone {
		return fmt.Sprintf("Variable %s references %s, but the service it was saved for no longer exists. Save the variable again in Variables. [%s]",
			e.key, e.ref.String(), e.code)
	}
	if e.unbound {
		return fmt.Sprintf("Variable %s references %s, but it was saved when this project had no service named %s. Save the variable again in Variables. [%s]",
			e.key, e.ref.String(), e.ref.Namespace, e.code)
	}
	where := "the service " + e.ref.Namespace + " has no variable " + e.ref.Key
	switch {
	case e.ref.IsShared():
		where = "there is no shared variable " + e.ref.Key + " in this project"
	case e.noService:
		where = "there is no service named " + e.ref.Namespace + " in this project"
	}
	hint := ""
	switch {
	case len(e.suggest) == 1:
		hint = " Did you mean " + e.suggest[0] + "?"
	case len(e.suggest) > 1:
		hint = " It publishes " + strings.Join(e.suggest, ", ") + "."
	}
	return fmt.Sprintf("Variable %s references %s, but %s.%s Fix the reference in Variables. [%s]",
		e.key, e.ref.String(), where, hint, e.code)
}

func (e *refError) Error() string {
	switch {
	case e.code == codeTooLarge && e.total:
		return e.code + ": " + e.key + " (the resolved variables exceed 1 MiB in total)"
	case e.code == codeTooLarge:
		return e.code + ": " + e.key + " (longer than 32 KiB once its references are resolved)"
	}
	msg := e.code + ": " + e.key + " -> " + e.ref.String()
	if e.code == codeUnresolvedRef {
		msg += " (" + e.ref.Namespace + " has not been deployed yet; deploy it first)"
	}
	return msg
}

// refKeys are the keys the env's references name, by service slug, and the
// shared keys, each sorted without duplicates (GATE-SEC-1: only these rows
// are read and decrypted).
func refKeys(env map[string]string) (bySlug map[string][]string, shared []string) {
	bySlug = map[string][]string{}
	for _, v := range env {
		for _, r := range refs.Find(v) {
			if r.IsShared() {
				if !slices.Contains(shared, r.Key) {
					shared = append(shared, r.Key)
				}
			} else if !slices.Contains(bySlug[r.Namespace], r.Key) {
				bySlug[r.Namespace] = append(bySlug[r.Namespace], r.Key)
			}
		}
	}
	for _, keys := range bySlug {
		slices.Sort(keys)
	}
	slices.Sort(shared)
	return bySlug, shared
}

// resolveRefs resolves every reference of env against scope, key by key in
// key order (the first failure is stable). env is not modified.
//
// SEC-1: a value stops resolving as soon as it would pass
// runtime.MaxEnvValueBytes (the API's cap on a written value), and the
// whole env as soon as it would pass runtime.MaxResolvedEnvBytes (sum of
// len(key)+len(value)+2); both are reference_too_large. The check runs
// before the result grows, so many references to a large value never
// allocate their expansion.
func resolveRefs(env map[string]string, scope refScope) (refResult, error) {
	res := refResult{env: make(map[string]string, len(env))}
	// P2-6 re-review RR-1: a set, not slices.Contains per lookup, so many
	// references to many secrets stay linear.
	inScrub := map[string]bool{}
	used := 0
	for _, k := range slices.Sorted(maps.Keys(env)) {
		budget := runtime.MaxResolvedEnvBytes - used - len(k) - 2
		limit := min(runtime.MaxEnvValueBytes, budget)
		if limit < 0 {
			return refResult{}, &refError{code: codeTooLarge, key: k, total: true}
		}
		v, err := refs.ReplaceLimit(env[k], limit, func(r refs.Ref) (string, error) {
			t, val, secret, err := scope.lookup(k, r)
			if err != nil {
				re := &refError{key: k, ref: r, code: codeUnknownRef, noService: errors.Is(err, errRefNoService), gone: errors.Is(err, errRefGone),
					unbound: errors.Is(err, errRefUnbound)}
				if errors.Is(err, errRefUnresolved) {
					re.code = codeUnresolvedRef
				}
				if errors.Is(err, errRefNoVar) && t != nil {
					re.suggest = suggestKeys(r.Key, t.published)
				}
				return "", re
			}
			if strings.Contains(val, refs.Open) {
				res.warnings = append(res.warnings, fmt.Sprintf(
					refs.NestedWarning,
					k, r.String()))
			}
			add := func(v string) {
				if !inScrub[v] {
					inScrub[v] = true
					res.scrub = append(res.scrub, v)
				}
			}
			if secret {
				add(val)
			}
			if t != nil {
				for _, p := range t.passwords {
					add(p)
				}
			}
			return val, nil
		})
		if errors.Is(err, refs.ErrTooLarge) {
			return refResult{}, &refError{code: codeTooLarge, key: k, total: budget < runtime.MaxEnvValueBytes}
		}
		if err != nil {
			return refResult{}, err
		}
		// A value without references is returned as is, unchecked (the API
		// caps it); it still counts toward the total.
		if used += len(k) + len(v) + 2; used > runtime.MaxResolvedEnvBytes {
			return refResult{}, &refError{code: codeTooLarge, key: k, total: true}
		}
		res.env[k] = v
	}
	return res, nil
}

// suggestKeys is what an unknown_reference to key names among a managed
// database's published keys (PROD-4): the one key within two edits of it
// (a typo), else the one key with the same last "_" part (DATABASE_URL on
// MySQL → MYSQL_URL), else all of them. Nil when there are none (an app's
// own keys are not loaded, so nothing is suggested for it).
func suggestKeys(key string, keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	pick := func(match func(string) bool) []string {
		var out []string
		for _, k := range keys {
			if match(k) {
				out = append(out, k)
			}
		}
		return out
	}
	up := strings.ToUpper(key)
	if c := pick(func(k string) bool { return editDistance(up, k) <= 2 }); len(c) == 1 {
		return c
	}
	if i := strings.LastIndexByte(up, '_'); i >= 0 {
		tail := up[i:]
		if c := pick(func(k string) bool { return strings.HasSuffix(k, tail) }); len(c) == 1 {
			return c
		}
	}
	return slices.Clone(keys)
}

// editDistance is the Levenshtein distance of two short ASCII names; a
// name longer than 64 bytes counts as far from everything.
func editDistance(a, b string) int {
	if len(a) > 64 || len(b) > 64 {
		return 1 << 20
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

var (
	errRefNoService  = errors.New("no such service")  // unknown_reference
	errRefNoVar      = errors.New("no such variable") // unknown_reference
	errRefUnresolved = errors.New("not deployed yet") // unresolved_reference
	errRefGone       = errors.New("service deleted")  // unknown_reference
	errRefUnbound    = errors.New("saved for no one") // unknown_reference
)

// target is the service a reference of the variable key goes to: the one it
// is bound to, whatever its slug is now (errRefGone when it was deleted,
// errRefNoService for a binding to nothing), else the live one with the slug.
// A variable that has bindings but none for this name goes by the slug only
// while nobody has the consumer alone (errRefUnbound otherwise); a variable
// from before references were bound goes by the slug as it always did.
func (s refScope) target(key string, r refs.Ref) (*refTarget, error) {
	if id, bound := s.bound[key][r.Namespace]; bound {
		switch t := s.byID[id]; {
		case id == "":
			return nil, errRefNoService
		case t == nil:
			return nil, errRefGone
		default:
			return t, nil
		}
	}
	if s.ownMembers && s.bound[key] != nil {
		return nil, errRefUnbound
	}
	if t := s.services[r.Namespace]; t != nil {
		return t, nil
	}
	return nil, errRefNoService
}

// lookup is the value of one reference of the variable key, whether it is a
// secret, and the service it came from (nil for a shared variable).
func (s refScope) lookup(key string, r refs.Ref) (*refTarget, string, bool, error) {
	if r.IsShared() { // never a service, even if a row held the slug (P2-1 ruling 2)
		v, ok := s.shared[r.Key]
		if !ok {
			return nil, "", false, errRefNoVar
		}
		return nil, v, true, nil
	}
	t, err := s.target(key, r)
	if err != nil {
		return nil, "", false, err
	}
	if v, ok := t.vars[r.Key]; ok {
		return t, v, t.secret[r.Key], nil
	}
	if t.needsPassword[r.Key] {
		return t, "", false, errRefUnresolved
	}
	return t, "", false, errRefNoVar
}

// refNeeds are the keys the env's references name: of services by id for the
// bound ones, by slug for the others (GATE-SEC-1: only these rows are read).
func refNeeds(env map[string]string, bound map[string]map[string]string) (byID, bySlug map[string][]string) {
	byID, bySlug = map[string][]string{}, map[string][]string{}
	for k, v := range env {
		for _, r := range refs.Find(v) {
			if r.IsShared() {
				continue
			}
			m, name := bySlug, r.Namespace
			if id, ok := bound[k][r.Namespace]; ok {
				if id == "" {
					continue
				}
				m, name = byID, id
			}
			if !slices.Contains(m[name], r.Key) {
				m[name] = append(m[name], r.Key)
			}
		}
	}
	return byID, bySlug
}

// deployEnv is a service's variables for a deployment with every reference
// resolved (resolveRefs), and the secret values the
// references added (to scrub). Without a reference nothing more is read.
// A reference that cannot be resolved, or a value that resolves too large,
// is a non-retryable error (UnknownReference, UnresolvedReference,
// ReferenceTooLarge) naming keys only. Each activity resolves again, so a
// value changed mid-deploy can differ between the build and the container;
// by design, resolved values never travel through workflow inputs (STAFF-8). Warnings go
// to the deployment (the store drops duplicates: each activity that uses
// the env resolves it again).
func (a *Activities) deployEnv(ctx context.Context, job store.Job) (map[string]string, []string, error) {
	vars, err := a.Store.ListEnvVars(ctx, job.ServiceID)
	if err != nil {
		return nil, nil, err
	}
	raw, bound := make(map[string]string, len(vars)), map[string]map[string]string{}
	for _, v := range vars {
		raw[v.Key] = v.Value
		if v.RefTargets != nil {
			bound[v.Key] = v.RefTargets
		}
	}
	env, err := a.decryptEnv(job.ServiceID, raw)
	if err != nil {
		return nil, nil, err
	}
	named, shared := refKeys(env)
	if len(named) == 0 && len(shared) == 0 {
		return env, nil, nil
	}
	byID, bySlug := refNeeds(env, bound)
	scope, err := a.refScope(ctx, job.ProjectID, byID, bySlug, shared)
	if err != nil {
		return nil, nil, err
	}
	scope.bound = bound
	if len(bound) > 0 {
		if scope.ownMembers, err = a.Store.ServiceHasOwnMember(ctx, job.ServiceID); err != nil {
			return nil, nil, err
		}
	}
	res, err := resolveRefs(env, scope)
	var re *refError
	if errors.As(err, &re) {
		a.deployNotice(ctx, job.DeploymentID, job.ServiceID, sourceSystem, "[error] "+re.line())
		return nil, nil, temporal.NewNonRetryableApplicationError(re.Error(), refTemporalType[re.code], nil)
	}
	if err != nil {
		return nil, nil, err
	}
	for _, w := range res.warnings {
		if err := a.Store.AddDeploymentWarning(ctx, job.DeploymentID, w); err != nil {
			a.Log.Warn("could not store a deployment warning", "deploymentId", job.DeploymentID, "error", err)
		}
	}
	return res.env, res.scrub, nil
}

// refScope loads the services the references name, by id or by slug (live services of the
// project only: another project's slug, or a deleted service, is unknown)
// and the project's shared variables they name. GATE-SEC-1: only the named
// keys are read and decrypted (plus a referenced managed database's
// password, which its published URL and password variables carry), never
// every row of the project or of a referenced service.
func (a *Activities) refScope(ctx context.Context, projectID string, byID, bySlug map[string][]string, sharedKeys []string) (refScope, error) {
	scope := refScope{services: map[string]*refTarget{}, byID: map[string]*refTarget{}, shared: map[string]string{}}
	if projectID == "" {
		return scope, nil // never ListServices(""), which lists every project
	}
	if len(byID) > 0 || len(bySlug) > 0 {
		svcs, err := a.Store.ListServices(ctx, projectID)
		if err != nil {
			return refScope{}, err
		}
		for _, svc := range svcs {
			keys := slices.Clone(byID[svc.ID])
			for _, k := range bySlug[svc.Slug] {
				if svc.Slug != refs.Shared && !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
			if len(keys) == 0 {
				continue
			}
			slices.Sort(keys)
			m, managed := Managed[svc.ServiceType]
			if managed && !slices.Contains(keys, m.PasswordEnv) {
				keys = append(slices.Clone(keys), m.PasswordEnv)
			}
			user, err := a.decryptedEnvKeys(ctx, svc.ID, keys)
			if err != nil {
				return refScope{}, err
			}
			in := refTargetInput{ID: svc.ID, Slug: svc.Slug, ServiceType: svc.ServiceType, User: user, System: a.targetSystemVars(svc)}
			if managed {
				in.Password = user[m.PasswordEnv]
			}
			t := newRefTarget(in)
			scope.services[svc.Slug], scope.byID[svc.ID] = t, t
		}
	}
	if len(sharedKeys) > 0 {
		raw, err := a.Store.ProjectVarMapKeys(ctx, projectID, sharedKeys)
		if err != nil {
			return refScope{}, err
		}
		for k, v := range raw {
			plain, err := a.Secrets.Decrypt(v)
			if err != nil {
				return refScope{}, fmt.Errorf("shared variable %s: %w", k, err)
			}
			scope.shared[k] = plain
		}
	}
	return scope, nil
}

// targetSystemVars are the system variables a reference to svc can read:
// its id, name, project, private domain and (routed services) public
// domain. Nothing that belongs to one of its deployments (deployment id,
// git branch and commit): a reference is resolved when the consumer
// deploys, not when the target does.
func (a *Activities) targetSystemVars(svc store.Service) map[string]string {
	public := ""
	if !store.IsManaged(svc.ServiceType) && a.Router != nil {
		public = publicDomainOf(a.Router.RuntimeURL(svc.ID))
	}
	sys := SystemVars(store.Job{ServiceID: svc.ID, ProjectID: svc.ProjectID, ServiceName: svc.Name,
		ServiceType: store.TypeImage /* no git variables */, Slug: svc.Slug}, public, PrivateDomain(svc.Slug))
	delete(sys, VarDeploymentID)
	return sys
}
