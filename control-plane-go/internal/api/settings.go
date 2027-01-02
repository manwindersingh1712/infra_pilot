package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
)

// settingsInvalid is a 400 invalid_settings answer: the field (its JSON
// name) and a message that gives the field, the rule and its unit, never the
// value.
type settingsInvalid struct {
	Field   string
	Message string
}

func (e *settingsInvalid) Error() string { return e.Message }

func writeSettingsInvalid(w http.ResponseWriter, e *settingsInvalid) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_settings", "field": e.Field, "message": e.Message})
}

// msgTargetPortLegacy is Product D4 (Task 8): a target port needs the
// auto-detected (app) build.
const msgTargetPortLegacy = "target port applies only to auto-detected services; switch this service to auto-detect first"

// settingsPatch is a partial ServiceSettings: a key that is present sets the
// field, JSON null clears it (a NOT NULL setting goes back to its default:
// builder auto, restartPolicy on_failure, restartMaxRetries 10).
type settingsPatch map[string]json.RawMessage

// stringFields and intFields are the settings a PATCH may change. image
// (Plan 4 P2-7) is taken out first by takeImage: image services only, never
// cleared.
var (
	stringFields = map[string]func(*store.ServiceSettings) **string{
		"rootDirectory":    func(s *store.ServiceSettings) **string { return &s.RootDirectory },
		"builder":          func(s *store.ServiceSettings) **string { return &s.Builder },
		"dockerfilePath":   func(s *store.ServiceSettings) **string { return &s.DockerfilePath },
		"buildCommand":     func(s *store.ServiceSettings) **string { return &s.BuildCommand },
		"startCommand":     func(s *store.ServiceSettings) **string { return &s.StartCommand },
		"preDeployCommand": func(s *store.ServiceSettings) **string { return &s.PreDeployCommand },
		"healthcheckPath":  func(s *store.ServiceSettings) **string { return &s.HealthcheckPath },
	}
	intFields = map[string]func(*store.ServiceSettings) **int{
		"healthcheckTimeout": func(s *store.ServiceSettings) **int { return &s.HealthcheckTimeout },
		"restartMaxRetries":  func(s *store.ServiceSettings) **int { return &s.RestartMaxRetries },
		"targetPort":         func(s *store.ServiceSettings) **int { return &s.TargetPort },
	}
)

var jsonNull = []byte("null")

// apply merges p into cur. A value of the wrong JSON type is a
// settingsInvalid naming the field; an unknown key is errUnknownSetting.
func (p settingsPatch) apply(cur store.ServiceSettings) (store.ServiceSettings, error) {
	out := cur
	// Sorted, so the first bad field reported is always the same one.
	for _, key := range slices.Sorted(maps.Keys(p)) {
		raw := p[key]
		isNull := bytes.Equal(bytes.TrimSpace(raw), jsonNull)
		if f, ok := stringFields[key]; ok {
			dst := f(&out)
			if isNull {
				*dst = nil
				continue
			}
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return out, &settingsInvalid{Field: key, Message: key + " must be a string or null"}
			}
			*dst = &v
			continue
		}
		if f, ok := intFields[key]; ok {
			dst := f(&out)
			if isNull {
				*dst = nil
				continue
			}
			var v int
			if err := json.Unmarshal(raw, &v); err != nil {
				return out, &settingsInvalid{Field: key, Message: key + " must be a whole number or null"}
			}
			*dst = &v
			continue
		}
		if key == "restartPolicy" {
			if isNull {
				out.RestartPolicy = ""
				continue
			}
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return out, &settingsInvalid{Field: key, Message: key + " must be a string or null"}
			}
			out.RestartPolicy = v
			continue
		}
		return out, errUnknownSetting
	}
	return out, nil
}

var errUnknownSetting = errors.New("unknown setting")

// Messages of the source fields (Task 11 fix round 1, PROD-1).
const (
	msgRepoURLInvalid = "repoUrl must be a public https:// repository URL"
	msgBranchInvalid  = "branch is not a valid branch name"
	msgSourceNotRepo  = " applies only to services built from a repository"
)

// Messages of the image setting (Plan 4 P2-7).
const (
	msgImageInvalid   = "image must be a public image such as nginx:alpine or ghcr.io/owner/app:tag"
	msgImageForbidden = "image must come from a public registry (not an IP address, localhost or an internal host)"
	msgImageNotImage  = "image applies only to image services"
)

// takeImage removes image from patch and validates it: image services only,
// a string (null and "" are refused: an image service always has one),
// imageref.Check (shape and registry host, no DNS). Errors are
// *settingsInvalid naming the field, never the value.
func takeImage(patch settingsPatch, serviceType, registryHost string) (*string, error) {
	raw, has := patch["image"]
	if !has {
		return nil, nil
	}
	delete(patch, "image")
	if serviceType != store.TypeImage {
		return nil, &settingsInvalid{Field: "image", Message: msgImageNotImage}
	}
	var v string
	if bytes.Equal(bytes.TrimSpace(raw), jsonNull) || json.Unmarshal(raw, &v) != nil {
		return nil, &settingsInvalid{Field: "image", Message: msgImageInvalid}
	}
	switch imageProblem(v, registryHost) {
	case "":
		return &v, nil
	case "image_host_forbidden":
		return nil, &settingsInvalid{Field: "image", Message: msgImageForbidden}
	}
	return nil, &settingsInvalid{Field: "image", Message: msgImageInvalid}
}

// buildOnlyFields are the settings the worker ignores for an image service
// (Plan 4 P2-7 fix round, CTO ruling 4): the API refuses a value for them
// instead of storing it silently. null and "" still clear a stored value.
// The names are the tenant-facing words of the message.
var buildOnlyFields = []struct{ key, words string }{
	{"builder", "builder"},
	{"buildCommand", "build command"},
	{"dockerfilePath", "Dockerfile path"},
	{"rootDirectory", "root directory"},
	{"startCommand", "start command"},
}

// refuseBuildOnly answers the first build-only key of patch that sets a
// value on an image service; nil for any other service type.
func refuseBuildOnly(patch settingsPatch, serviceType string) *settingsInvalid {
	if serviceType != store.TypeImage {
		return nil
	}
	for _, f := range buildOnlyFields {
		raw, has := patch[f.key]
		if !has {
			continue
		}
		var v string
		if t := bytes.TrimSpace(raw); bytes.Equal(t, jsonNull) || (json.Unmarshal(t, &v) == nil && v == "") {
			continue
		}
		return &settingsInvalid{Field: f.key, Message: f.words + msgSourceNotRepo}
	}
	return nil
}

// sourcePatch is the repoUrl/branch part of a settings PATCH; nil means
// not in the body.
type sourcePatch struct{ repoURL, branch *string }

func (p sourcePatch) set() bool { return p.repoURL != nil || p.branch != nil }

// takeSource removes repoUrl and branch from patch and validates them: a
// string (null is refused: a repo service always has a repo and a branch),
// a valid public https URL (no literal IP or localhost host) and a valid
// branch name. A service that is not built from a repo (image) refuses
// both. Errors are *settingsInvalid naming the field, never the value.
func takeSource(patch settingsPatch, serviceType string) (sourcePatch, error) {
	var out sourcePatch
	for _, key := range []string{"repoUrl", "branch"} {
		raw, has := patch[key]
		if !has {
			continue
		}
		delete(patch, key)
		if !store.NeedsRepo(serviceType) {
			return out, &settingsInvalid{Field: key, Message: key + msgSourceNotRepo}
		}
		var v string
		if bytes.Equal(bytes.TrimSpace(raw), jsonNull) || json.Unmarshal(raw, &v) != nil {
			msg := msgRepoURLInvalid
			if key == "branch" {
				msg = msgBranchInvalid
			}
			return out, &settingsInvalid{Field: key, Message: msg}
		}
		switch key {
		case "repoUrl":
			if gitsrc.ValidRepoURL(v) != nil || gitsrc.LiteralHostForbidden(v) {
				return out, &settingsInvalid{Field: key, Message: msgRepoURLInvalid}
			}
			out.repoURL = &v
		case "branch":
			if gitsrc.ValidBranch(v) != nil {
				return out, &settingsInvalid{Field: key, Message: msgBranchInvalid}
			}
			out.branch = &v
		}
	}
	return out, nil
}

// takeUnchangedSource is the first field of patch that would change where the
// service's code comes from, for a caller who is no member of its project: a
// role on the service alone does not reach other repositories and images. What
// the service has already is taken out, so a form may send it back.
func takeUnchangedSource(patch settingsPatch, svc store.Service) string {
	if svc.ProjectRole.AtLeast(store.RoleMember) {
		return ""
	}
	for key, have := range map[string]*string{"repoUrl": publicService(svc).RepoURL, "image": svc.Settings.Image} {
		raw, has := patch[key]
		if !has {
			continue
		}
		var v *string
		if json.Unmarshal(raw, &v) != nil || v == nil || have == nil || *v != *have {
			return key
		}
		delete(patch, key)
	}
	if _, has := patch["github"]; has {
		return "github"
	}
	return ""
}

// updateSettings is PATCH /services/{id}/settings: a partial ServiceSettings
// (JSON null clears a field) merged into the stored settings, normalized
// (svcconfig.Normalize: "" is null, paths cleaned) and validated
// (svcconfig.Validate) before it is stored. The read, merge and write run in
// one transaction with the service row locked (STAFF-4), so two concurrent
// PATCHes of different fields both survive. Answers 200 with the service.
//
// Commands (build, start, pre-deploy) are stored in plain text and shown to
// the owner; secrets belong in variables, referenced as $VAR (STAFF-7 /
// SEC-2).
func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) {
	var patch settingsPatch
	if err := decodeJSON(w, r, &patch); err != nil {
		writeDecodeError(w, err, "invalid_request")
		return
	}
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	if store.IsManaged(svc.ServiceType) {
		// A managed database has no build, and ignores the deploy settings.
		writeError(w, http.StatusBadRequest, "settings_not_supported")
		return
	}
	if field := takeUnchangedSource(patch, svc); field != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "role_forbidden", "field": field})
		return
	}
	// Source fields (fix round 1, PROD-1) are taken out of the patch and
	// checked like create's: repoUrl through ValidRepoURL and
	// LiteralHostForbidden, branch through ValidBranch.
	src, serr := takeSource(patch, svc.ServiceType)
	var inv *settingsInvalid
	if errors.As(serr, &inv) {
		writeSettingsInvalid(w, inv)
		return
	}
	gh, gerr := takeGithub(patch, svc.ServiceType)
	if errors.As(gerr, &inv) {
		writeSettingsInvalid(w, inv)
		return
	}
	image, ierr := takeImage(patch, svc.ServiceType, s.RegistryHost)
	if errors.As(ierr, &inv) {
		writeSettingsInvalid(w, inv)
		return
	}
	if inv := refuseBuildOnly(patch, svc.ServiceType); inv != nil {
		writeSettingsInvalid(w, inv)
		return
	}
	// Shape errors (unknown key, wrong JSON type) answer before the lock.
	if _, err := patch.apply(store.ServiceSettings{}); errors.Is(err, errUnknownSetting) {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	} else if errors.As(err, &inv) {
		writeSettingsInvalid(w, inv)
		return
	}
	// Product D4 (Task 8): a legacy type may clear targetPort, never set it.
	if raw, has := patch["targetPort"]; has && store.IsLegacyBuildType(svc.ServiceType) &&
		!bytes.Equal(bytes.TrimSpace(raw), jsonNull) {
		writeSettingsInvalid(w, &settingsInvalid{Field: "targetPort", Message: msgTargetPortLegacy})
		return
	}

	// GitHub is read before the service row is locked; applySource checks
	// the service again under the lock.
	var repo github.Repo
	if gh.link != nil {
		repoURL := svc.RepoURL
		if src.repoURL != nil {
			repoURL = src.repoURL
		}
		if inv := gh.branchProblem(repoURL, src); inv != nil {
			writeSettingsInvalid(w, inv)
			return
		}
		missing := msgBranchNotInRepo
		if gh.link.checkDefault = repoURL == nil && gh.link.Branch == ""; gh.link.checkDefault {
			missing = msgDefaultNotInRepo
		}
		repo, ok = s.readGithubSource(w, r, svc.ProjectID, *gh.link, func() {
			writeSettingsInvalid(w, &settingsInvalid{Field: "branch", Message: missing})
		})
		if !ok {
			return
		}
	}

	ctx := r.Context()
	var updated store.Service
	err := s.Store.InTx(ctx, func(tx *store.Store) error {
		cur, err := tx.GetServiceForUpdate(ctx, svc.ID)
		if err != nil {
			return err
		}
		merged, err := patch.apply(cur.Settings)
		if err != nil {
			return err
		}
		if image != nil {
			merged.Image = image
		}
		svcconfig.Normalize(&merged)
		if err := svcconfig.Validate(merged); err != nil {
			var fe *svcconfig.FieldError
			if errors.As(err, &fe) {
				return &settingsInvalid{Field: fe.Field, Message: fe.Field + " " + fe.Reason}
			}
			return &settingsInvalid{Message: "invalid settings"}
		}
		if err := tx.UpdateServiceSettings(ctx, svc.ID, merged); err != nil {
			return err
		}
		if err := applySource(ctx, tx, cur, src, gh, repo); err != nil {
			return err
		}
		// R2-1: a preview of the old settings or source is superseded, and
		// a finished one can no longer convert the service (Task 13 STAFF-2).
		if err := tx.DeleteDetectRuns(ctx, svc.ID); err != nil {
			return err
		}
		updated, err = tx.GetService(ctx, svc.ID)
		return err
	})
	switch {
	case errors.As(err, &inv):
		writeSettingsInvalid(w, inv)
		return
	case errors.Is(err, errInstallationGone):
		writeError(w, http.StatusNotFound, "github_installation_not_found")
		return
	case errors.Is(err, store.ErrNotFound):
		// Deleted between the access check and the lock.
		writeError(w, http.StatusNotFound, "service_not_found")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.writeService(w, r, updated, nil)
}
