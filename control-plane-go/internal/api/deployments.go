package api

import (
	"net/http"

	"infrapilot/internal/store"
)

// deploymentAnswer is a deployment with a link to its commit (Plan 5).
type deploymentAnswer struct {
	store.Deployment
	CommitURL *string `json:"commitUrl"`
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
		out = append(out, deploymentAnswer{Deployment: d, CommitURL: commitURL(d)})
	}
	writeJSON(w, http.StatusOK, out)
}
