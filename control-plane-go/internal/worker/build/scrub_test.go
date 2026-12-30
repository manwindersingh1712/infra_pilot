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

// Task 4 SEC-R2-2: a non-ASCII value printed ASCII-escaped (Go %+q, JSON
// \uXXXX) is scrubbed, whole and per line; a whitespace-only line of a
// multi-line value is never a redaction value.
func TestScrubberASCIIEscapedForms(t *testing.T) {
	const secret = "pässwörd-😀-value\n        \nsecond-ünïcode-line"
	sc := newScrubber([]string{secret}, nil)
	goASCII := strconv.QuoteToASCII(secret)
	for name, text := range map[string]string{
		"go %+q":          fmt.Sprintf("err: %+q", secret),
		"go %+q inner":    "v=" + goASCII[1:len(goASCII)-1],
		"json ascii":      `{"v":"p\u00e4ssw\u00f6rd-\ud83d\ude00-value\n        \nsecond-\u00fcn\u00efcode-line"}`,
		"json ascii line": `{"v":"second-\u00fcn\u00efcode-line"}`,
		"go %+q line":     fmt.Sprintf("%+q", "second-ünïcode-line"),
	} {
		got := sc.text(text)
		if strings.Contains(got, `\u00e4ss`) || strings.Contains(got, `\u00fcn`) || strings.Contains(got, `\u00efcode`) || strings.Contains(got, "äss") {
			t.Errorf("%s: escaped secret survived in %q", name, got)
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("%s: nothing redacted in %q", name, got)
		}
	}
	if got := sc.text("indent:        done"); got != "indent:        done" {
		t.Fatalf("whitespace line was a redaction value: %q", got)
	}
}

// STAFF-5: the build scrubber takes the repo URL credentials from
// gitsrc.URLSecrets with its own length policy (a 1-byte user is not masked
// on its own; userinfoRe still masks it in a URL).
func TestURLSecretsFromGitsrc(t *testing.T) {
	sc := newScrubber(urlSecrets("https://u:tok-123456789@github.com/o/r?access_token=qtok-98765432"), nil)
	got := sc.text("u said tok-123456789 and qtok-98765432 at https://u@github.com/o/r")
	if got != "u said [redacted] and [redacted] at https://****@github.com/o/r" {
		t.Fatalf("got %q", got)
	}
}

// Task 7 SEC-1: a value with a bare CR is masked per segment, through a
// stepWriter that splits lines at CR.
func TestScrubberBareCRSegments(t *testing.T) {
	sc := newScrubber([]string{"abcdefghij\rklmnopqrst"}, nil)
	r := &recordSink{}
	w := newStepWriter(r, "[build]", &sc)
	_, _ = w.Write([]byte("x abcdefghij\rklmnopqrst\n"))
	_ = w.Close()
	for _, l := range r.all() {
		if strings.Contains(l, "abcdefghij") || strings.Contains(l, "klmnopqrst") {
			t.Fatalf("segment survived: %q", r.all())
		}
	}
}

// Task 7 SEC-3: uppercase-hex escapes of a non-ASCII value are masked too.
func TestScrubberUppercaseHexEscapes(t *testing.T) {
	sc := newScrubber([]string{"pässwörd-12345"}, nil)
	for _, text := range []string{`p\u00E4ssw\u00F6rd-12345`, `p\u00e4ssw\u00f6rd-12345`} {
		if got := sc.text(text); !strings.Contains(got, "[redacted]") {
			t.Errorf("%s survived: %q", text, got)
		}
	}
}
