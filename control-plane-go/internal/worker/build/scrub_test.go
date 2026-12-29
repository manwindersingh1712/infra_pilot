package build

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// noScrub has nothing to scrub; hints() still applies the one-line form and
// the caps.
var noScrub = newScrubber(nil, nil)

func TestScrubberSecretsAndPaths(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	sc := newScrubber([]string{"sekret-value-1", "short", ""}, []scrubPath{
		{Path: dir, Label: "<builds>"}, {Path: repo, Label: "<repo>"}, {Path: "/", Label: "<root>"}, {Path: "", Label: "<none>"},
	})
	got := sc.text("a sekret-value-1 b short " + repo + "/x " + dir + "/y /etc https://bob:pw@host/r \x1b[31m\u202e")
	want := "a [redacted] b short <repo>/x <builds>/y /etc https://****@host/r  [31m "
	if got != want {
		t.Fatalf("text = %q\nwant  %q", got, want)
	}
}

// SEC-3: a value printed Go-quoted, JSON-escaped or across lines is still
// scrubbed.
func TestScrubberEscapedForms(t *testing.T) {
	const secret = "pa\"ss<wörd>\\with-quote&\nsecond-line-here\r\nthird"
	sc := newScrubber([]string{secret}, nil)
	quoted := strconv.Quote(secret)
	jsonHTML, _ := json.Marshal(secret)
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(secret)
	for name, text := range map[string]string{
		"literal":        "x " + secret + " y",
		"go quoted":      fmt.Sprintf("err: %q", secret),
		"quoted inner":   "v=" + quoted[1:len(quoted)-1],
		"json":           `{"v":` + string(jsonHTML) + `}`,
		"json no escape": `{"v":` + strings.TrimSpace(b.String()) + `}`,
		"one line":       "log: second-line-here",
	} {
		got := sc.text(text)
		for _, part := range []string{"wörd", "second-line-here", "with-quote"} {
			if strings.Contains(got, part) {
				t.Errorf("%s: %q survived in %q", name, part, got)
			}
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("%s: nothing redacted in %q", name, got)
		}
	}
	// A line under minSecretLen ("third") is not scrubbed on its own.
	if got := sc.text("third"); got != "third" {
		t.Fatalf("short line scrubbed: %q", got)
	}
}

func TestSecretForms(t *testing.T) {
	if secretForms("1234567") != nil {
		t.Fatal("under minSecretLen")
	}
	if got := secretForms("plainvalue"); !slices.Equal(got, []string{"plainvalue"}) {
		t.Fatalf("forms = %q", got)
	}
}

func TestScrubberHintsCapsAndDedupe(t *testing.T) {
	var in []string
	for i := range 100_000 {
		in = append(in, fmt.Sprintf("line %d", i%50), "line 0")
	}
	in = append([]string{"", "  \n "}, in...)
	got := noScrub.hints(in)
	if len(got) != maxHints || got[0] != "line 0" || got[1] != "line 1" {
		t.Fatalf("hints = %q", got)
	}
	if long := noScrub.hint(strings.Repeat("é", 400)); len([]rune(long)) != maxHintRunes {
		t.Fatalf("hint of %d runes", len([]rune(long)))
	}
	if cmd := noScrub.command(strings.Repeat("é", 3000)); len(cmd) > maxCommandBytes || !strings.HasSuffix(cmd, "é") {
		t.Fatalf("command of %d bytes", len(cmd))
	}
}
