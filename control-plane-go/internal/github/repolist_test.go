package github

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAllRepos(t *testing.T) {
	tok := NewToken(fakeToken, time.Time{})
	for name, c := range map[string]struct {
		total, pages int // pages GitHub has; total is what it claims
		want         int
		truncated    bool
	}{
		"none":                       {0, 1, 1, false},
		"one page":                   {1, 1, 1, false},
		"three":                      {201, 3, 3, false},
		"ten":                        {1000, 10, 10, false},
		"more than are read":         {1001, 11, 10, true},
		"a total that does not help": {0, 3, 3, false},
	} {
		a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page > 10 {
				t.Errorf("%s: page %d read", name, page)
			}
			if page < c.pages {
				w.Header().Set("Link", `<https://api.github.com/x>; rel="next"`)
			}
			list := ""
			if page <= c.pages {
				list = repoJSON(page)
			}
			if page > 1 { // moved to the next page while the list was read
				list = repoJSON(page-1) + "," + repoJSON(page)
				if page > c.pages {
					list = ""
				}
			}
			writeJSON(w, 200, fmt.Sprintf(`{"total_count":%d,"repositories":[%s]}`, c.total, list))
		})
		repos, truncated, err := a.AllRepos(context.Background(), tok)
		if err != nil || len(repos) != c.want || truncated != c.truncated {
			t.Errorf("%s: %d repos, truncated %t, %v", name, len(repos), truncated, err)
			continue
		}
		for i, r := range repos {
			if r.ID != int64(i+1) {
				t.Errorf("%s: order %v", name, repos)
				break
			}
		}
	}
	// One failed page fails the list.
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "3" {
			w.WriteHeader(502)
			return
		}
		writeJSON(w, 200, `{"total_count":400,"repositories":[`+repoJSON(1)+`]}`)
	})
	if _, _, err := a.AllRepos(context.Background(), tok); err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("a failed page: %v", err)
	}
}

// Only the two list calls take more than 1 MiB, and they stop at 4.
func TestListBodyCap(t *testing.T) {
	tok := NewToken(fakeToken, time.Time{})
	size := 0
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		pad := strings.Repeat("x", size)
		switch {
		case strings.HasSuffix(r.URL.Path, "/branches"):
			writeJSON(w, 200, `[{"name":"main","pad":"`+pad+`"}]`)
		case r.URL.Path == "/installation/repositories":
			writeJSON(w, 200, `{"total_count":1,"repositories":[{"id":1,"description":"`+pad+`"}]}`)
		default:
			writeJSON(w, 200, `{"id":42,"description":"`+pad+`"}`)
		}
	})
	ctx := context.Background()
	lists := map[string]func() error{
		"repos":    func() error { _, _, err := a.AllRepos(ctx, tok); return err },
		"branches": func() error { _, _, _, err := a.ListBranches(ctx, tok, "o/r", 1); return err },
	}
	size = 3 << 20
	for name, call := range lists {
		if err := call(); err != nil {
			t.Errorf("%s of 3 MiB: %v", name, err)
		}
	}
	if _, err := a.Repo(ctx, tok, 42); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("one repository of 3 MiB: %v", err)
	}
	size = 4 << 20
	for name, call := range lists {
		if err := call(); err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%s over 4 MiB: %v", name, err)
		}
	}
}

func TestHasBranch(t *testing.T) {
	tok := NewToken(fakeToken, time.Time{})
	a := fakeApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/branches/feature/x", "/repositories/42/branches/main":
			writeJSON(w, 200, `{"name":"`+strings.SplitN(r.URL.Path, "/branches/", 2)[1]+`"}`)
		case "/repos/o/r/branches/master": // renamed to main
			http.Redirect(w, r, "/repositories/42/branches/main", http.StatusMovedPermanently)
		case "/repos/o/r/branches/down":
			w.WriteHeader(503)
		case "/repos/o/r/branches/denied":
			w.WriteHeader(403)
		default:
			w.WriteHeader(404)
		}
	})
	for branch, want := range map[string]bool{"feature/x": true, "nope": false, "master": false} {
		if ok, err := a.HasBranch(context.Background(), tok, "o/r", branch); ok != want || err != nil {
			t.Errorf("%s: %t %v", branch, ok, err)
		}
	}
	for _, branch := range []string{"down", "denied", "", "../../../user", "a/../b", "a?x", "a#x", "a%2e"} {
		if ok, err := a.HasBranch(context.Background(), tok, "o/r", branch); ok || err == nil {
			t.Errorf("%q: %t %v", branch, ok, err)
		}
	}
	if _, err := a.HasBranch(context.Background(), tok, "o/r/x", "main"); err == nil {
		t.Error("a bad repository name was accepted")
	}
}
