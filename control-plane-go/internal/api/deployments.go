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

// listDeployments returns the caller's 50 newest deployments, optionally for
// one service. A serviceId that cannot be a stored id answers like a service
// with no deployments (never reaches Postgres: NUL bytes and invalid UTF-8
// would be a 500).
func (s *Server) listDeployments(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("serviceId")
	if serviceID != "" && !idShape.MatchString(serviceID) {
		writeJSON(w, http.StatusOK, []store.Deployment{})
		return
	}
	deps, err := s.Store.ListDeploymentsForOwner(r.Context(), userID(r), serviceID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// One read of the caller's services gives every row its repo URL; a
	// service deleted in between leaves the link out.
	repoURLs := map[string]*string{}
	if len(deps) > 0 {
		svcs, err := s.Store.ListServicesForOwner(r.Context(), userID(r), "")
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, v := range svcs {
			repoURLs[v.ID] = v.RepoURL
		}
	}
	out := make([]deploymentAnswer, 0, len(deps))
	for _, d := range deps {
		out = append(out, deploymentAnswer{Deployment: d, CommitURL: commitURL(repoURLs[d.ServiceID], d)})
	}
	writeJSON(w, http.StatusOK, out)
}
