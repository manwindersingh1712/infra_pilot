package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type upstreamLog struct {
	mu   sync.Mutex
	reqs []*http.Request
	body []byte
}

func (u *upstreamLog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.reqs, u.body = append(u.reqs, r.Clone(r.Context())), b
	u.mu.Unlock()
	w.Header().Set("X-Request-ID", "abc")
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, `{"outcome":"deployed:1"}`)
}

func (u *upstreamLog) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.reqs)
}

func TestWebhookOnlyProxy(t *testing.T) {
	up := &upstreamLog{}
	api := httptest.NewServer(up)
	defer api.Close()
	target, err := upstreamURL(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(newProxy(target))
	defer proxy.Close()

	t.Run("everything else is 404 and never reaches the API", func(t *testing.T) {
		for _, c := range [][2]string{
			{"POST", "/dev/login"}, {"GET", "/healthz"}, {"GET", "/"}, {"GET", "/webhooks/github"}, {"PUT", "/webhooks/github"},
			{"OPTIONS", "/webhooks/github"}, {"POST", "/webhooks/github/"}, {"POST", "/webhooks/github?x=1"}, {"POST", "/webhooks%2Fgithub"},
			{"POST", "//webhooks/github"}, {"POST", "/webhooks/github/../../dev/login"}, {"POST", "/x/../webhooks/github"}, {"POST", "/Webhooks/github"},
		} {
			u, err := url.Parse(proxy.URL)
			if err != nil {
				t.Fatal(err)
			}
			req := &http.Request{Method: c[0], URL: &url.URL{Scheme: "http", Host: u.Host, Opaque: "//" + u.Host + c[1]}, Header: http.Header{}}
			if !strings.HasPrefix(c[1], "//") {
				req.URL.Opaque = c[1]
			}
			res, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s: %d", c[0], c[1], res.StatusCode)
			}
		}
		if up.count() != 0 {
			t.Fatalf("%d requests reached the API", up.count())
		}
	})

	t.Run("the webhook passes unchanged without forwarding headers", func(t *testing.T) {
		body := []byte(`{"a": 1}` + "\n")
		req, _ := http.NewRequest("POST", proxy.URL+"/webhooks/github", bytes.NewReader(body))
		for k, v := range map[string]string{"X-Hub-Signature-256": "sha256=aa", "X-GitHub-Event": "push", "X-GitHub-Delivery": "d",
			"X-Forwarded-For": "127.0.0.1", "X-Forwarded-Host": "evil", "X-Forwarded-Proto": "https", "X-Forwarded-Port": "1", "Forwarded": "for=127.0.0.1",
			"Connection": "Upgrade", "Upgrade": "websocket"} {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusAccepted || string(out) != `{"outcome":"deployed:1"}` || res.Header.Get("X-Request-ID") != "abc" {
			t.Fatalf("%d %s", res.StatusCode, out)
		}
		if up.count() != 1 || !bytes.Equal(up.body, body) {
			t.Fatalf("body %q", up.body)
		}
		got := up.reqs[0]
		if got.Header.Get("X-Hub-Signature-256") != "sha256=aa" || got.Header.Get("X-GitHub-Event") != "push" || got.Header.Get("X-GitHub-Delivery") != "d" {
			t.Fatalf("headers %v", got.Header)
		}
		for k := range got.Header {
			if strings.HasPrefix(k, "X-Forwarded") || k == "Forwarded" || k == "Upgrade" {
				t.Errorf("%s reached the API", k)
			}
		}
		if got.Host != target.Host {
			t.Errorf("Host %q", got.Host)
		}
	})

	t.Run("5 MiB", func(t *testing.T) {
		before := up.count()
		for _, c := range []struct{ size, status int }{{5 << 20, 202}, {5<<20 + 1, 413}} {
			for _, chunked := range []bool{false, true} {
				var body io.Reader = bytes.NewReader(make([]byte, c.size))
				if chunked {
					body = io.MultiReader(body)
				}
				rec := httptest.NewRecorder()
				newProxy(target).ServeHTTP(rec, httptest.NewRequest("POST", "/webhooks/github", body))
				if rec.Code != c.status {
					t.Errorf("%d bytes, chunked %v: %d", c.size, chunked, rec.Code)
				}
			}
		}
		if n := up.count() - before; n != 2 {
			t.Errorf("%d requests reached the API, want 2", n)
		}
	})

	t.Run("API down", func(t *testing.T) {
		down := httptest.NewServer(http.NotFoundHandler())
		u, _ := upstreamURL(down.URL)
		down.Close()
		rec := httptest.NewRecorder()
		newProxy(u).ServeHTTP(rec, httptest.NewRequest("POST", "/webhooks/github", strings.NewReader("{}")))
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%d", rec.Code)
		}
	})
}

func TestProxyAddressesAreLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:8787": true, "[::1]:8787": true, "127.9.9.9:1": true,
		":8787": false, "0.0.0.0:8787": false, "[::]:8787": false, "192.168.1.5:8787": false, "example.com:80": false, "localhost:8787": false, "127.0.0.1": false, "": false} {
		if err := checkLoopback(addr); (err == nil) != ok {
			t.Errorf("listen %q: %v", addr, err)
		}
	}
	for u, ok := range map[string]bool{"http://127.0.0.1:8080": true, "http://[::1]:8080": true,
		"https://127.0.0.1:8080": false, "http://127.0.0.1": false, "http://10.0.0.1:80": false, "http://api.example.com:80": false,
		"http://127.0.0.1:8080/dev": false, "http://127.0.0.1:8080?x=1": false, "http://u:p@127.0.0.1:8080": false, "127.0.0.1:8080": false, "": false} {
		if _, err := upstreamURL(u); (err == nil) != ok {
			t.Errorf("upstream %q: %v", u, err)
		}
	}
}
