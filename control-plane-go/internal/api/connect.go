package api

import (
	"net/http"

	"infrapilot/internal/published"
	"infrapilot/internal/store"
)

// connectInfo is the answer of GET /services/{id}/connect (Plan 4 P2-5): a
// managed database's published variables (published.Vars) with the private
// domain as the host, masked unless ?reveal=true.
type connectInfo struct {
	ServiceType string          `json:"serviceType"`
	Host        string          `json:"host"`
	Port        int             `json:"port"`
	User        string          `json:"user"`
	Database    string          `json:"database"` // "" when the URL names none (redis, mongodb)
	HasPassword bool            `json:"hasPassword"`
	Revealed    bool            `json:"revealed"`
	Variables   []published.Var `json:"variables"`
	// Local is the development URL on 127.0.0.1 (EXPOSE_MANAGED_PORTS and a
	// live deployment that published a port), else null. URL is "" without
	// a password.
	Local *connectLocal `json:"local"`
}

type connectLocal struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	URL  string `json:"url"`
}

// getServiceConnect answers a managed database's connection variables.
// Masked for every member of the workspace; 400 connect_not_applicable
// for a service that is not a managed database. Only the generated password
// is decrypted, and it leaves the API only with ?reveal=true, which a viewer may not use and which writes
// getServiceEnv's audit line (no keys, no values).
func (s *Server) getServiceConnect(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.ownedService(w, r)
	if !ok {
		return
	}
	if !store.IsManaged(svc.ServiceType) {
		writeError(w, http.StatusBadRequest, "connect_not_applicable")
		return
	}
	reveal := wantsReveal(r)
	vars, err := s.Store.ListEnvVars(r.Context(), svc.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	password := ""
	for _, v := range vars {
		if !store.ManagedPasswordKey(svc.ServiceType, v.Key) {
			continue
		}
		if password, err = s.Secrets.Decrypt(v.Value); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	out := connectInfo{
		ServiceType: svc.ServiceType,
		Host:        published.PrivateDomain(svc.Slug),
		Port:        published.PortNumber(svc.ServiceType),
		User:        published.User(svc.ServiceType),
		Database:    published.Database(svc.ServiceType),
		HasPassword: password != "",
		Revealed:    reveal,
	}
	if reveal {
		out.Variables = published.Vars(svc.ServiceType, svc.Slug, password)
	} else {
		out.Variables = published.Masked(svc.ServiceType, svc.Slug, password != "")
	}
	if out.Variables == nil {
		out.Variables = []published.Var{}
	}
	if s.ExposeManagedPorts {
		live, err := s.Store.ListLiveDeployments(r.Context(), svc.ID, "")
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		// The newest live deployment that published a port (the list is
		// oldest first).
		for i := len(live) - 1; i >= 0; i-- {
			d := live[i]
			if d.Status != store.StatusDeployed || d.HostPort == nil {
				continue
			}
			out.Local = &connectLocal{Host: published.LocalHost, Port: *d.HostPort}
			switch {
			case password == "":
			case reveal:
				out.Local.URL = published.URL(svc.ServiceType, published.LocalHost, *d.HostPort, password)
			default:
				out.Local.URL = published.MaskedURL(svc.ServiceType, published.LocalHost, *d.HostPort)
			}
			break
		}
	}
	if reveal {
		// Audit trail only: never the keys or values.
		s.Log.Info("connection revealed", "serviceId", svc.ID, "userId", userID(r), "requestId", requestID(r))
	}
	writeJSON(w, http.StatusOK, out)
}
