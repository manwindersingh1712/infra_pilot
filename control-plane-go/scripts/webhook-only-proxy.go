// Command webhook-only-proxy is what a tunnel points at while GitHub delivers
// a webhook to a development machine (CTO-6, runbook github-app.md section
// 6). The development API has POST /dev/login, so a tunnel must never reach
// its port: this proxy forwards POST /webhooks/github and nothing else, and
// both of its ends are loopback addresses.
//
//	go run ./scripts/webhook-only-proxy.go
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	webhookPath = "/webhooks/github"
	maxBody     = 5 << 20 // the API's cap
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8787", "loopback address to listen on")
	upstream := flag.String("upstream", "http://127.0.0.1:8080", "the API, on a loopback address")
	flag.Parse()
	if err := checkLoopback(*listen); err != nil {
		log.Fatalf("-listen: %v", err)
	}
	target, err := upstreamURL(*upstream)
	if err != nil {
		log.Fatalf("-upstream: %v", err)
	}
	srv := &http.Server{Addr: *listen, Handler: newProxy(target), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	log.Printf("forwarding only POST %s from http://%s to %s", webhookPath, *listen, target)
	log.Fatal(srv.ListenAndServe())
}

// checkLoopback accepts "<loopback IP>:<port>". A host name is refused: what
// it resolves to is not checked.
func checkLoopback(addr string) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsLoopback() {
		return fmt.Errorf("%q is not a loopback address with a port, such as 127.0.0.1:8787", addr)
	}
	return nil
}

func upstreamURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || *u != (url.URL{Scheme: "http", Host: u.Host}) {
		return nil, errors.New("must be http://<loopback address>:<port> and nothing more")
	}
	return u, checkLoopback(u.Host)
}

// newProxy forwards POST /webhooks/github, written exactly so in the request
// line, with a body up to maxBody. Anything else is answered here.
func newProxy(target *url.URL) http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target) // also sends the API's own Host
			for k := range r.Out.Header {
				if strings.HasPrefix(k, "X-Forwarded-") {
					r.Out.Header.Del(k)
				}
			}
			for _, k := range []string{"Forwarded", "Connection", "Upgrade"} {
				r.Out.Header.Del(k)
			}
		},
		Transport: &http.Transport{ResponseHeaderTimeout: 40 * time.Second}, // no proxy from the environment
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.RequestURI != webhookPath {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			status := http.StatusBadRequest
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			http.Error(w, http.StatusText(status), status)
			return
		}
		r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		rp.ServeHTTP(w, r)
	})
}
