package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// API holds HTTP metrics. A nil *API is valid and records nothing.
type API struct {
	reg      *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	webhooks *prometheus.CounterVec
}

func NewAPI() *API {
	reg := prometheus.NewRegistry()
	m := &API{
		reg: reg,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cp_http_requests_total", Help: "HTTP requests by route pattern, method and status.",
		}, []string{"route", "method", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "cp_http_request_duration_seconds", Help: "HTTP request duration by route pattern.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route"}),
		webhooks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cp_github_webhooks_total", Help: "GitHub webhook requests by event and outcome.",
		}, []string{"event", "outcome"}),
	}
	reg.MustRegister(m.requests, m.duration, m.webhooks,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Observe records one request. route is the mux pattern (never the raw path,
// which would explode label cardinality with IDs).
func (m *API) Observe(route, method string, status int, d time.Duration) {
	if m == nil {
		return
	}
	m.requests.WithLabelValues(route, normaliseMethod(method), strconv.Itoa(status)).Inc()
	m.duration.WithLabelValues(route).Observe(d.Seconds())
}

// GithubWebhook counts one webhook request. outcome is one of the API's fixed
// words, never text from the request; event comes from an unsigned header, so
// only the handled ones are labels. "" is a request refused before its
// signature was checked.
func (m *API) GithubWebhook(event, outcome string) {
	if m == nil {
		return
	}
	switch event {
	case "push", "installation", "installation_repositories", "ping":
	case "":
		event = "unverified"
	default:
		event = "other"
	}
	m.webhooks.WithLabelValues(event, outcome).Inc()
}

// normaliseMethod bounds the method label: Go's server accepts any token as a
// method, so a raw r.Method would let a client mint unbounded series.
func normaliseMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodHead, http.MethodOptions:
		return method
	}
	return "OTHER"
}

func (m *API) Handler() http.Handler { return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{}) }
