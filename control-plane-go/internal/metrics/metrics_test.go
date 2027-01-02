package metrics

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWorkerMetricsAreExposed(t *testing.T) {
	m := NewWorker()
	m.ObserveBuild(2 * time.Second)
	m.DeploymentFinished("deployed", 30*time.Second)
	m.SetOutbox(map[string]int{"pending": 3, "dead": 1})

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`cp_deployments_total{outcome="deployed"} 1`,
		`cp_build_duration_seconds_count 1`,
		`cp_deploy_duration_seconds_count 1`,
		`cp_outbox_events{status="pending"} 3`,
		`cp_outbox_events{status="dead"} 1`,
		`go_goroutines`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestNilWorkerIsSafe(t *testing.T) {
	var m *Worker
	m.ObserveBuild(time.Second)
	m.DeploymentFinished("failed", time.Second)
	m.SetOutbox(nil)
}

func TestOutboxLagIsExposed(t *testing.T) {
	m := NewWorker()
	m.SetOutboxLag(42 * time.Second)

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if want := "cp_outbox_oldest_pending_age_seconds 42"; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("missing %q", want)
	}

	var nilWorker *Worker
	nilWorker.SetOutboxLag(time.Second)
}

func TestUnknownOutcomeIsIgnored(t *testing.T) {
	m := NewWorker()
	m.DeploymentFinished("whatever-"+time.Now().String(), time.Second)
	m.DeploymentFinished(OutcomeFailed, 0)

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	if strings.Contains(body, "whatever") || !strings.Contains(body, `cp_deployments_total{outcome="failed"} 1`) {
		t.Fatalf("body:\n%s", body)
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:9091": true, "localhost:9091": true, "[::1]:9091": true,
		"0.0.0.0:9091": false, "[::]:9091": false, ":9091": false, "10.0.0.5:9091": false,
		"example.com:9091": false, "garbage": false,
	} {
		if got := isLoopbackAddr(addr); got != want {
			t.Errorf("isLoopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestServeBindFailureReturnsErrorWithoutSuccessLine(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	if err := Serve(context.Background(), l.Addr().String(), NewWorker().Handler(), log); err == nil {
		t.Fatal("Serve on a busy port must fail")
	}
	if strings.Contains(buf.String(), "metrics listening") {
		t.Fatalf("success line printed on bind failure: %s", buf.String())
	}
}

func TestServeWarnsOnNonLoopback(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, "0.0.0.0:0", NewWorker().Handler(), log) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "metrics listening") {
		t.Fatalf("log = %s", out)
	}
}

func TestAPIObserveBoundsMethodLabel(t *testing.T) {
	m := NewAPI()
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "M0", "M1", "get", "PROPFIND"} {
		m.Observe("unmatched", method, 404, time.Millisecond)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`cp_http_requests_total{method="GET",route="unmatched",status="404"} 1`,
		`cp_http_requests_total{method="DELETE",route="unmatched",status="404"} 1`,
		`cp_http_requests_total{method="OTHER",route="unmatched",status="404"} 4`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	for _, bad := range []string{`method="M0"`, `method="M1"`, `method="get"`, `method="PROPFIND"`} {
		if strings.Contains(body, bad) {
			t.Errorf("unbounded method label %s leaked", bad)
		}
	}
}

func TestGithubWebhookBoundsEventLabel(t *testing.T) {
	(*API)(nil).GithubWebhook("push", "deployed")
	m := NewAPI()
	for _, e := range []string{"push", "installation", "installation_repositories", "ping", "", "star", "x1", "x2"} {
		m.GithubWebhook(e, "o")
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	for _, want := range []string{`event="push",outcome="o"} 1`, `event="unverified",outcome="o"} 1`, `event="other",outcome="o"} 3`} {
		if !strings.Contains(rec.Body.String(), "cp_github_webhooks_total{"+want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(rec.Body.String(), `event="star"`) {
		t.Error("unsigned event name became a label")
	}
}

func TestTeardownActivityFailuresAreCountedPerStep(t *testing.T) {
	m := NewWorker()
	m.TeardownActivityFailed(StepCancel)
	m.TeardownActivityFailed(StepTeardown)
	m.TeardownActivityFailed(StepTeardown)
	m.TeardownActivityFailed("whatever-" + time.Now().String())
	var nilWorker *Worker
	nilWorker.TeardownActivityFailed(StepCancel)

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`cp_teardown_activity_failures_total{step="cancel"} 1`,
		`cp_teardown_activity_failures_total{step="teardown"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "whatever") {
		t.Error("unknown step leaked into the label set")
	}
}

func TestServicesNotRunningIsExposed(t *testing.T) {
	m := NewWorker()
	m.SetServicesNotRunning(3)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if want := "cp_services_not_running 3"; !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("missing %q", want)
	}
	var nilWorker *Worker
	nilWorker.SetServicesNotRunning(1)
}

func TestBuildersGauge(t *testing.T) {
	m := NewWorker()
	m.SetBuilders(3)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if want := "cp_builders 3"; !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("missing %q", want)
	}
	var nilWorker *Worker
	nilWorker.SetBuilders(1)
}
