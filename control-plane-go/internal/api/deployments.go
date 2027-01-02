package api

import (
	"encoding/json"
	"net/http"

	"infrapilot/internal/refs"
	"infrapilot/internal/store"
)

// deploymentAnswer is a deployment with a link to its commit (Plan 5).
type deploymentAnswer struct {
	store.Deployment
	CommitURL *string `json:"commitUrl"`
}

// nestedWarning replaces the worker's warning that names another service's
// variable, for who sees the service alone.
const nestedWarning = "A referenced value holds another reference, which was used as written. References are resolved one level only."

// answerDeployment is a deployment as the caller may see it. A role on the
// deployment alone shows its state, details and logs, and nothing of the
// service's settings, source and ports.
func answerDeployment(d store.Deployment) deploymentAnswer {
	a := deploymentAnswer{Deployment: d, CommitURL: commitURL(d)}
	if !d.ProjectRole.AtLeast(store.RoleViewer) {
		a.Warnings = make([]string, len(d.Warnings))
		for i, w := range d.Warnings {
			if a.Warnings[i] = w; refs.IsNestedWarning(w) {
				a.Warnings[i] = nestedWarning
			}
		}
	}
	if !d.ServiceRole.AtLeast(store.RoleViewer) {
		for i, w := range a.Warnings { // a copy: no role on the service, none on the project
			a.Warnings[i] = store.WithoutPushCommit(w)
		}
		a.CommitURL, a.ContainerID, a.HostPort, a.VolumePath = nil, nil, nil, nil
		if d.BuildInfo != nil {
			var info struct {
				Builder   json.RawMessage `json:"builder"`
				Providers json.RawMessage `json:"providers"`
			}
			a.BuildInfo = nil
			if json.Unmarshal(d.BuildInfo, &info) == nil && info.Builder != nil {
				a.BuildInfo, _ = json.Marshal(info)
			}
		}
	}
	return a
}

// deploymentService is what every viewer of a deployment knows of its service.
type deploymentService struct {
	ID          string `json:"id"`
	ProjectID   string `json:"projectId"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	ServiceType string `json:"serviceType"`
}

// getDeployment is GET /deployments/{id}: one deployment with its service.
func (s *Server) getDeployment(w http.ResponseWriter, r *http.Request) {
	d, ok := s.ownedDeployment(w, r)
	if !ok {
		return
	}
	svc, err := s.Store.GetServiceFor(r.Context(), d.ServiceID, userID(r), store.RoleGuest)
	if s.refused(w, r, err, "deployment not found") {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		deploymentAnswer
		Service deploymentService `json:"service"`
	}{answerDeployment(d), deploymentService{svc.ID, svc.ProjectID, svc.Name, svc.Slug, svc.ServiceType}})
}

// listDeployments returns the 50 newest deployments the caller can see, optionally for
// one service. A serviceId that cannot be a stored id answers like a service
// with no deployments (never reaches Postgres: NUL bytes and invalid UTF-8
// would be a 500).
func (s *Server) listDeployments(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("serviceId")
	if serviceID != "" && !idShape.MatchString(serviceID) {
		writeJSON(w, http.StatusOK, []store.Deployment{})
		return
	}
	deps, err := s.Store.ListDeploymentsFor(r.Context(), userID(r), serviceID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]deploymentAnswer, 0, len(deps))
	for _, d := range deps {
		out = append(out, answerDeployment(d))
	}
	writeJSON(w, http.StatusOK, out)
}
