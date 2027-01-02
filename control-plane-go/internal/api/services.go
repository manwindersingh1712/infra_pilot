package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/imageref"
	"infrapilot/internal/refs"
	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

const (
	maskedValue  = store.MaskedValue
	maxEnvValue  = runtime.MaxEnvValueBytes
	maxLegacyKey = 1024 // longest key a delete will look up (Node-era rows were unchecked)
)

// publicService passes the repo URL through gitsrc.RedactURL so a token in the
// userinfo or query never reaches a response. Handlers answer a service with
// writeService or serviceAnswers, which use it.
func publicService(s store.Service) store.Service {
	if s.RepoURL != nil {
		redacted := gitsrc.RedactURL(*s.RepoURL)
		s.RepoURL = &redacted
	}
	return s
}

// ownedService returns the live service the path's {id} names when the caller's
// role allows the route. A malformed, missing, deleted and foreign id all
// answer the same 404; a role that is too low is 403.
func (s *Server) ownedService(w http.ResponseWriter, r *http.Request) (store.Service, bool) {
	id, ok := pathID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "service_not_found")
		return store.Service{}, false
	}
	svc, err := s.Store.GetServiceAt(r.Context(), id, userID(r), routeRoles[r.Pattern].level, requiredRole(r))
	return svc, !s.refused(w, r, err, "service_not_found")
}

// ownedProject returns the project when the caller's role on it allows the
// route, or answers 404 or 403. A malformed id answers like a missing one.
func (s *Server) ownedProject(w http.ResponseWriter, r *http.Request, projectID string) (store.Project, bool) {
	if !idShape.MatchString(projectID) {
		writeError(w, http.StatusNotFound, "Project not found")
		return store.Project{}, false
	}
	p, err := s.Store.GetProjectFor(r.Context(), projectID, userID(r), requiredRole(r))
	return p, !s.refused(w, r, err, "Project not found")
}

// createService creates a service from one of these bodies (Plan 4 Task 11):
//
//   - {projectId, repoUrl, branch?, name?}: an app built from the repo
//     (Dockerfile or Railpack, decided at build time); name defaults to the
//     repo's last path segment without .git, slugified.
//   - {projectId, github: {installationId, repoId, branch}, autoDeploy?,
//     name?}: an app built from a repository of one of the workspace's GitHub
//     installations (Plan 5 Task 4), linked to it, with auto-deploy on
//     (CTO-8) unless autoDeploy is false. autoDeploy on any other body is
//     400 invalid_request.
//   - {projectId, database, name?}: a managed database (redis, mongodb,
//     postgres, mysql).
//   - {projectId, image, name?}: an image service (Plan 4 P2-7): the image
//     is checked with imageref.Check (shape; registry host not an IP
//     literal, localhost, a single label or REGISTRY_HOST; no DNS here, the
//     worker resolves before every pull). 400 invalid_image or
//     image_host_forbidden; name defaults to the image's last path
//     component.
//   - {projectId, name?} (or serviceType "app" without a repo): an empty
//     service, an app without a repo (P2-7 carry-forward). It deploys once
//     Settings gives it a repo; until then deploy answers 409
//     repo_url_required.
//
// serviceType is still read: "app" and the managed and image types as above,
// while the Node-era build types (docker, nodejs, nextjs, react) answer 400
// service_type_retired for new services.
func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID   string        `json:"projectId"`
		Name        *string       `json:"name"`
		ServiceType *string       `json:"serviceType"`
		RepoURL     *string       `json:"repoUrl"`
		Branch      *string       `json:"branch"`
		Image       *string       `json:"image"`
		Database    *string       `json:"database"`
		Github      *githubSource `json:"github"`
		AutoDeploy  *bool         `json:"autoDeploy"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	typ, code := createType(body.ServiceType, body.RepoURL, body.Image, body.Database, body.Github != nil)
	if code == "" && (body.ProjectID == "" || body.AutoDeploy != nil && body.Github == nil || body.Github != nil &&
		(body.Branch != nil || body.Github.InstallationID <= 0 || body.Github.RepoID <= 0)) {
		code = "invalid_request"
	}
	if code != "" {
		writeError(w, http.StatusBadRequest, code)
		return
	}
	if typ == store.TypeImage {
		if body.Image == nil {
			writeError(w, http.StatusBadRequest, "image_required")
			return
		}
		if code := imageProblem(*body.Image, s.RegistryHost); code != "" {
			writeError(w, http.StatusBadRequest, code)
			return
		}
	}
	badGithubBranch := func() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "field": "branch"})
	}
	if body.Github != nil && gitsrc.ValidBranch(body.Github.Branch) != nil {
		badGithubBranch()
		return
	}
	branch := "main"
	if body.Branch != nil {
		branch = *body.Branch
	}
	switch {
	case body.Branch != nil && typ != store.TypeApp:
		// STAFF-3 (P2-7 fix round): a branch does not apply to a database
		// or an image service.
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	case body.RepoURL == nil && body.Branch != nil:
		// A branch names a repo; an empty app service has none.
		writeError(w, http.StatusBadRequest, "repo_url_required")
		return
	case body.RepoURL != nil && (gitsrc.ValidRepoURL(*body.RepoURL) != nil || gitsrc.LiteralHostForbidden(*body.RepoURL)):
		// CTO-4: a literal IP or localhost host is refused here, without
		// DNS; the worker resolves every other host before each clone.
		writeError(w, http.StatusBadRequest, "invalid_repo_url")
		return
	case gitsrc.ValidBranch(branch) != nil:
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	var name string
	autoName := body.Name == nil
	if body.Name != nil {
		var ok bool
		if name, ok = cleanName(*body.Name); !ok {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	project, ok := s.ownedProject(w, r, body.ProjectID)
	if !ok {
		return
	}
	in := store.NewService{ProjectID: body.ProjectID, ServiceType: typ, RepoURL: body.RepoURL, Branch: branch,
		Image: body.Image, AutoName: autoName}
	if body.Github != nil {
		repo, ok := s.readGithubSource(w, r, project.ID, *body.Github, badGithubBranch)
		if !ok {
			return
		}
		in.RepoURL, in.Branch = &repo.HTMLURL, body.Github.Branch
		in.GithubRepoID, in.GithubInstallationID = &repo.ID, &body.Github.InstallationID
		in.AutoDeploy = body.AutoDeploy == nil || *body.AutoDeploy
	}
	if autoName {
		name = defaultServiceName(typ, in.RepoURL, body.Image)
	}
	in.Name = name
	svc, err := s.Store.CreateService(r.Context(), in)
	switch {
	case errors.Is(err, store.ErrNameTaken):
		// P2-1: another live service of the project has the same slug (a
		// typed name; a defaulted one gets -2, -3, ... in the store).
		writeError(w, http.StatusConflict, "name_taken")
		return
	case errors.Is(err, store.ErrNameReserved):
		writeNameReserved(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeService(w, r, svc, nil)
}

// renameService is PATCH /services/{id} (P2-1, CTO-5 ruling): body {name}
// only (any other key, a missing or non-string name is 400 invalid_request),
// the name cleaned and validated like a project's (cleanName), owner-checked
// (404). The store sets the name and recomputes the slug in one transaction;
// 409 name_taken when another live service of the project has that slug.
// A cosmetic rename keeps the stored slug; a reserved name is 400
// name_reserved (CTO P2-1 rulings 2-3). The private domain (<slug>.internal,
// P2-3) changes on the next deploy. Answers 200 with the service.
func (s *Server) renameService(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	var raw string
	rawName, has := body["name"]
	if !has || len(body) != 1 || json.Unmarshal(rawName, &raw) != nil {
		// A JSON null leaves raw empty, which cleanName refuses below.
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	name, ok := cleanName(raw)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	updated, err := s.Store.RenameServiceIf(r.Context(), svc.ID, name, func(tx *store.Store, _, slug string) error {
		// The slug is an address that other services of the project use, and a
		// freed one can be taken: it is the project's to change.
		if !svc.ProjectRole.AtLeast(store.RoleMember) {
			return store.ErrRoleForbidden
		}
		return s.rewriteBound(r.Context(), tx, svc, slug, requestID(r))
	})
	switch {
	case errors.Is(err, store.ErrRoleForbidden):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "role_forbidden", "field": "name"})
		return
	case errors.Is(err, store.ErrNameTaken):
		writeError(w, http.StatusConflict, "name_taken")
		return
	case errors.Is(err, store.ErrNameReserved):
		writeNameReserved(w)
		return
	case errors.Is(err, store.ErrNotFound):
		// Deleted between the access check and the update.
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	referencedBy := &[]string{}
	if updated.Slug != svc.Slug {
		referencedBy = s.referencingServices(r, svc)
	}
	s.writeService(w, r, updated, func(a serviceAnswer) any {
		return renameAnswer{serviceAnswer: a, ReferencedBy: referencedBy}
	})
}

// renameAnswer is the renamed service plus referencedBy (GATE-STAFF-1): the
// names of the project's other live services, of those the caller can see,
// that still need a hand: a variable of theirs references the old slug and
// is not bound to the renamed service (written before references were bound,
// or when no service had the name), so it does not follow the rename. Nil (omitted) when the scan did
// not finish (RC-SEC-1 cap, or a read error): the UI then shows its generic
// text.
type renameAnswer struct {
	serviceAnswer
	ReferencedBy *[]string `json:"referencedBy,omitempty"`
}

// The most rows and stored bytes a rename reads to compute referencedBy
// (RC-SEC-1). Variables are capped at 32 KiB each; past either cap the
// answer omits referencedBy. Variables so tests can lower them.
var (
	referenceScanMaxRows  = 5000
	referenceScanMaxBytes = 8 << 20
)

// referencingServices lists, sorted without regard to case, the names of
// the other services of old's project that the caller can see with a variable that holds
// ${{<old.Slug>.…}}. Only names leave this function. Rows are decrypted one
// at a time, and a service's remaining rows are skipped once it matched.
// It runs after the rename committed, so it never fails the request: a
// read error or the scan cap gives nil (logged, no value), and a value
// that does not decrypt is skipped with one WARN per service naming the
// key (RC-STAFF-1).
func (s *Server) referencingServices(r *http.Request, old store.Service) *[]string {
	ctx := r.Context()
	matched := map[string]bool{}
	warned := map[string]bool{}
	complete, err := s.Store.ScanProjectEnvVars(ctx, old.ProjectID, old.ID, referenceScanMaxRows, referenceScanMaxBytes,
		func(v store.EnvVar) bool {
			serviceID, key, value := v.ServiceID, v.Key, v.Value
			if store.IsSystemVarKey(key) {
				return true // never resolved (P2-2)
			}
			plain, err := s.Secrets.Decrypt(value)
			if err != nil {
				if !warned[serviceID] {
					warned[serviceID] = true
					s.Log.Warn("rename: could not decrypt a variable, skipped for referencedBy",
						"requestId", requestID(r), "serviceId", serviceID, "key", key)
				}
				return true
			}
			for _, ref := range refs.Find(plain) {
				if _, bound := v.RefTargets[ref.Namespace]; !bound && !ref.IsShared() && ref.Namespace == old.Slug {
					matched[serviceID] = true
					return false
				}
			}
			return true
		})
	if err != nil {
		s.Log.Warn("rename: could not list referencing services", "requestId", requestID(r), "serviceId", old.ID, "error", err)
		return nil
	}
	if !complete {
		s.Log.Warn("rename: too many variables to list referencing services", "requestId", requestID(r), "serviceId", old.ID)
		return nil
	}
	out := []string{}
	if len(matched) > 0 {
		svcs, err := s.Store.ListServicesFor(ctx, userID(r), old.ProjectID, store.RoleViewer)
		if err != nil {
			s.Log.Warn("rename: could not list referencing services", "requestId", requestID(r), "serviceId", old.ID, "error", err)
			return nil
		}
		for _, other := range svcs {
			if matched[other.ID] {
				out = append(out, other.Name)
			}
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return &out
}

// writeNameReserved answers a typed name whose slug is reserved ("shared",
// CTO P2-1 ruling 2): 400, not 409, because no other service holds it.
func writeNameReserved(w http.ResponseWriter) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name_reserved", "message": "This name is reserved."})
}

// createType picks the new service's type from the create body, or the
// error code to answer: at most one of repoUrl, image, database and github names the
// source; serviceType, when present, must agree with it. A body with none of
// them is an empty app service (Plan 4 P2-7: created without a repo; its
// deploy answers 409 repo_url_required until a repo is set in Settings), or
// the type serviceType names.
func createType(serviceType, repoURL, image, database *string, github bool) (string, string) {
	sources := 0
	if github {
		sources++
	}
	for _, p := range []*string{repoURL, image, database} {
		if p != nil {
			sources++
		}
	}
	if sources > 1 {
		return "", "invalid_request"
	}
	typ := store.TypeApp
	switch {
	case database != nil:
		if !store.IsManaged(*database) {
			return "", "invalid_request"
		}
		typ = *database
	case image != nil:
		typ = store.TypeImage
	}
	if serviceType == nil {
		return typ, ""
	}
	switch t := *serviceType; {
	case store.IsLegacyBuildType(t):
		return "", "service_type_retired"
	case !store.ValidServiceType(t):
		return "", "invalid_request"
	case sources == 0:
		return t, ""
	case t != typ:
		return "", "invalid_request"
	}
	return typ, ""
}

// maxDefaultNameBytes bounds a name derived from a repo URL or a type.
const maxDefaultNameBytes = 63

// defaultServiceName is the name of a service created without one: an app's
// repo's last path segment without .git, an image's last path component
// (P2-7), slugified (lowercase letters, digits and single dashes; "app" when
// nothing is left); otherwise the type ("redis", and "app" for an empty
// service).
func defaultServiceName(typ string, repoURL, image *string) string {
	var seg string
	switch {
	case typ == store.TypeImage && image != nil:
		ref, err := imageref.Parse(*image)
		if err != nil {
			return typ
		}
		seg = ref.Path[strings.LastIndex(ref.Path, "/")+1:]
	case store.NeedsRepo(typ) && repoURL != nil:
		seg = *repoURL
		if u, err := url.Parse(seg); err == nil {
			seg = u.Path
		}
		seg = strings.TrimRight(seg, "/")
		seg = seg[strings.LastIndex(seg, "/")+1:]
		if strings.HasSuffix(strings.ToLower(seg), ".git") {
			seg = seg[:len(seg)-len(".git")]
		}
	default:
		return typ
	}
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(seg) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= maxDefaultNameBytes {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return store.TypeApp
	}
	return slug
}

// imageProblem is the 400 code for an image service's image, "" when it is
// acceptable: invalid_image (shape) or image_host_forbidden (registry host,
// SEC-5). No DNS here; the worker resolves before every pull.
func imageProblem(image, registryHost string) string {
	_, err := imageref.Check(image, registryHost)
	switch {
	case errors.Is(err, imageref.ErrInvalid):
		return "invalid_image"
	case err != nil:
		return "image_host_forbidden"
	}
	return ""
}

// getService is GET /services/{id} (P2-7 carry-forward): one service of the
// caller's, as the list returns it; 404 service_not_found otherwise.
func (s *Server) getService(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	s.writeService(w, r, svc, nil)
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("projectId")
	if projectID != "" && !idShape.MatchString(projectID) {
		// Cannot be a stored id: same answer as a project with no services.
		writeJSON(w, http.StatusOK, []store.Service{})
		return
	}
	svcs, err := s.Store.ListServicesFor(r.Context(), userID(r), projectID, requiredRole(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out, err := s.serviceAnswers(r, svcs...)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// deployService records a queued deployment and its outbox event atomically.
// Managed services skip the build (the workflow decides; the event type is
// kept for compatibility with Node-era rows).
func (s *Server) deployService(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CommitSha *string `json:"commitSha"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if body.CommitSha != nil && gitsrc.ValidRef(*body.CommitSha) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	// Plan 4 Part 1 gate STAFF-4/PROD-G3: the old Node/Next/React builder was
	// removed, so a deploy of such a service would only queue a deployment
	// certain to fail in the worker (whose builder_removed stays the backstop).
	if store.IsRemovedBuildType(svc.ServiceType) {
		writeError(w, http.StatusConflict, "builder_removed")
		return
	}
	// P2-7: an empty service (an app without a repo) has nothing to build
	// until Settings gives it a repo.
	if store.NeedsRepo(svc.ServiceType) && svc.RepoURL == nil {
		writeError(w, http.StatusConflict, "repo_url_required")
		return
	}
	sha, event := defaultRef(svc), store.EventBuildRequested
	if store.IsManaged(svc.ServiceType) || svc.ServiceType == store.TypeImage {
		// No build: a managed database runs its stock image, an image
		// service pulls its own (P2-7).
		sha, event = "latest", store.EventDeployRequested
	}
	if body.CommitSha != nil {
		sha = *body.CommitSha
	}

	ctx := r.Context()
	var dep store.Deployment
	err := s.Store.InTx(ctx, func(tx *store.Store) error {
		var err error
		dep, err = tx.QueueDeployment(ctx, store.QueueInput{ServiceID: svc.ID, Ref: sha, Event: event, Trigger: store.TriggerManual})
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		// Deleted between the access check and the insert.
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deploymentId": dep.ID, "status": dep.Status})
}

// defaultRef is the revision a deploy builds when the caller names none: the
// tip of the service's branch (the builder treats a ref equal to the branch as
// the tip), or HEAD when the branch name cannot double as an image tag (for
// example "feature/x"). The Node API's placeholder "main" is not sent any
// more, so the builder's legacy rule for it can go after cutover.
func defaultRef(svc store.Service) string {
	if gitsrc.ValidRef(svc.Branch) == nil {
		return svc.Branch
	}
	return "HEAD"
}

// maxRevealKeys is the most keys one filtered reveal may name.
const maxRevealKeys = 50

// parseRevealKeys splits the comma separated keys parameter. Blank entries are
// dropped and duplicates collapse, but more than maxRevealKeys entries is
// refused. The result is never nil, so an empty list reveals nothing.
func parseRevealKeys(raw string) (map[string]bool, bool) {
	set := map[string]bool{}
	n := 0
	for _, k := range strings.Split(raw, ",") {
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		if n++; n > maxRevealKeys {
			return nil, false
		}
		set[k] = true
	}
	return set, true
}

func (s *Server) getServiceEnv(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	reveal := wantsReveal(r)
	// keys=A,B narrows a reveal to those keys. Without a keys parameter every
	// value is revealed.
	var only map[string]bool
	if _, filtered := q["keys"]; reveal && filtered {
		var ok bool
		if only, ok = parseRevealKeys(q.Get("keys")); !ok {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	vars, err := s.Store.ListEnvVars(r.Context(), svc.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	known, err := s.knownReferences(r.Context(), svc, userID(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for i := range vars {
		masked := !reveal || (only != nil && !only[vars[i].Key])
		plain, err := s.Secrets.Decrypt(vars[i].Value)
		if err != nil {
			if masked { // the masked list never failed on a bad row; it still does not
				vars[i].Value = maskedValue
				continue
			}
			s.internalError(w, r, err)
			return
		}
		// P2-6 PROD-2: a value made only of references is listed as written;
		// PROD-1: every value lists the names it references (names only).
		// A masked value never names what the caller cannot see.
		vars[i].Reference = refs.IsPure(plain)
		for _, rf := range refs.Find(plain) {
			if masked && !known(rf) {
				vars[i].Reference = false
				continue
			}
			if !slices.Contains(vars[i].References, rf.String()) {
				vars[i].References = append(vars[i].References, rf.String())
			}
		}
		if masked && !vars[i].Reference {
			plain = maskedValue
		}
		vars[i].Value = plain
	}
	if reveal {
		// Audit trail only: never the keys or values.
		s.Log.Info("env revealed", "serviceId", svc.ID, "userId", userID(r), "requestId", requestID(r),
			"filtered", only != nil, "revealedKeys", len(only))
	}
	writeJSON(w, http.StatusOK, vars)
}

// errInvalidPortVariable aborts setServiceEnv's transaction for a PORT that is
// not a port.
var errInvalidPortVariable = errors.New("invalid_port_variable")

func (s *Server) setServiceEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string  `json:"key"`
		Value *string `json:"value"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if body.Value == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	// The worker writes KEY=VALUE lines to a docker env file, so a value with a
	// line break would not deploy, and a NUL byte would make Postgres fail
	// (500). The masked placeholder is refused so a UI that echoes a listed
	// value back cannot overwrite a real secret.
	if !runtime.ValidEnvKey(body.Key) ||
		len(*body.Value) > maxEnvValue ||
		strings.ContainsAny(*body.Value, "\r\n\x00") || *body.Value == maskedValue {
		writeError(w, http.StatusBadRequest, "invalid_env_var")
		return
	}
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	if store.ReservedEnvKey(svc.ServiceType, body.Key) {
		writeError(w, http.StatusBadRequest, "reserved_env_var")
		return
	}
	// Plan 4 P2-2: INFRAPILOT_* are the system variables the worker sets
	// (any letter case is refused; see store.IsSystemVarKey). The delete
	// route stays lenient so a Node-era row can be removed.
	if store.IsSystemVarKey(body.Key) {
		writeError(w, http.StatusBadRequest, "reserved_variable")
		return
	}
	enc, err := s.Secrets.Encrypt(*body.Value)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// The type check and the write run under the service's row lock (Plan 4
	// Part 1 gate SEC-G1/STAFF-2), so a PORT write racing a conversion
	// (which takes the same lock) sees the type the write lands on.
	ctx := r.Context()
	var ev store.EnvVar
	err = s.Store.InTx(ctx, func(tx *store.Store) error {
		// The services the value names are locked with this one, so a rename
		// of one of them comes wholly before or after this write.
		live, err := tx.LockReferenceTargets(ctx, svc.ID, svc.ProjectID, referencedSlugs(*body.Value))
		if err != nil {
			return err
		}
		cur, err := tx.GetServiceForUpdate(ctx, svc.ID)
		if err != nil {
			return err
		}
		// Plan 4 Task 8 PROD-3: app and image services listen on PORT, so a
		// value that is not a port (ASCII digits, 1..65535) is refused here;
		// the worker's deploy-time check stays as the backstop. Legacy types
		// pass PORT through untouched.
		if body.Key == "PORT" && (cur.ServiceType == store.TypeApp || cur.ServiceType == store.TypeImage) {
			if _, ok := runtime.ParsePort(*body.Value); !ok {
				return errInvalidPortVariable
			}
		}
		targets, err := s.mayReference(ctx, tx, svc, userID(r), body.Key, *body.Value, live)
		if err != nil {
			return err
		}
		ev, err = tx.UpsertBoundEnvVar(ctx, svc.ID, body.Key, enc, targets)
		return err
	})
	var forbidden *referenceForbidden
	switch {
	case errors.As(err, &forbidden):
		forbidden.write(w)
		return
	case errors.Is(err, errInvalidPortVariable):
		writeError(w, http.StatusBadRequest, "invalid_port_variable")
		return
	case errors.Is(err, store.ErrNotFound):
		// Deleted between the access check and the lock.
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	ev.Value = maskedValue
	if refs.IsPure(*body.Value) { // P2-6 PROD-2
		ev.Value, ev.Reference = *body.Value, true
	}
	writeJSON(w, http.StatusOK, ev)
}

func (s *Server) deleteServiceEnv(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	// Only the generated password is protected here: an auth-disabling row
	// (SEC-2) written before the set path refused it can still be removed.
	if store.ManagedPasswordKey(svc.ServiceType, r.PathValue("key")) {
		writeError(w, http.StatusBadRequest, "reserved_env_var")
		return
	}
	// Node-era rows may hold keys the write path now refuses, so the delete is
	// lenient: only what Postgres could not store is answered as "nothing there".
	if key := r.PathValue("key"); key != "" && len(key) <= maxLegacyKey && utf8.ValidString(key) &&
		!strings.ContainsRune(key, 0) {
		if err := s.Store.DeleteEnvVar(r.Context(), svc.ID, key); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// parsePurgeData reads the purgeData query values: none or one empty value is
// "unset" (set=false); true and false are accepted; anything else, including a
// repeated parameter, is not ok. The delete must not commit on a bad value.
func parsePurgeData(vals []string) (purge, set, ok bool) {
	switch {
	case len(vals) == 0, len(vals) == 1 && vals[0] == "":
		return false, false, true
	case len(vals) == 1 && vals[0] == "true":
		return true, true, true
	case len(vals) == 1 && vals[0] == "false":
		return false, true, true
	}
	return false, false, false
}

// deleteService hides the service at once and queues TeardownWorkflow to
// remove its containers and route (and its data volume with ?purgeData=true).
// The soft delete and the outbox event commit together. Cancelling in-flight
// deploy-<id> workflows and failing the service's open deployments is the
// teardown workflow's job (Plan 2 Task 12): the API holds no Temporal client.
func (s *Server) deleteService(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	purge, set, ok := parsePurgeData(r.URL.Query()["purgeData"])
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_purge_data")
		return
	}
	// A managed database is only deleted on an explicit choice: a bare DELETE
	// must never destroy data, and "keep" must be a deliberate answer.
	if !set && store.IsManaged(svc.ServiceType) {
		writeError(w, http.StatusBadRequest, "purge_choice_required")
		return
	}
	ctx := r.Context()
	err := s.Store.InTx(ctx, func(tx *store.Store) error {
		if err := tx.SoftDeleteService(ctx, svc.ID); err != nil {
			return err
		}
		_, err := tx.CreateOutboxEvent(ctx, store.EventTeardownRequested,
			map[string]any{"serviceId": svc.ID, "purgeData": purge})
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		// A concurrent delete won; exactly one teardown event is written.
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"deleted": true})
}
