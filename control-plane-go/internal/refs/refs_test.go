package refs

import (
	"errors"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"plain", nil},
		{"${{db.DATABASE_URL}}", []string{"db.DATABASE_URL"}},
		{"${{ db.DATABASE_URL }}", []string{"db.DATABASE_URL"}},
		{"${{\tshared.API_KEY  }}", []string{"shared.API_KEY"}},
		{"postgres://${{db.PGUSER}}:${{db.PGPASSWORD}}@x", []string{"db.PGUSER", "db.PGPASSWORD"}},
		{"${{my-api.a.b-c}}", []string{"my-api.a.b-c"}},
		{"${{DB.URL}}", []string{"DB.URL"}},
		{"${{db}}", nil},
		{"${{db.}}", nil},
		{"${{.X}}", nil},
		{"${db.X}", nil},
		{"${{db.X}", nil},
		{"$${{db.X}}", []string{"db.X"}},
		// STAFF-3: the whitespace class is [\t\n\f\r ] (Go's \s), spelled out
		// identically in cp-ui; NBSP, \v and U+3000 are not spaces here.
		{"${{\u00a0db.X}}", nil},
		{"${{db.X\u00a0}}", nil},
		{"${{\vdb.X}}", nil},
		{"${{\u3000db.X}}", nil},
		{"${{\f db.X \r}}", []string{"db.X"}},
	}
	for _, c := range cases {
		var got []string
		for _, r := range Find(c.in) {
			got = append(got, r.String())
			if c.in[r.Start:r.Start+3] != Open || c.in[r.End-2:r.End] != "}}" {
				t.Errorf("%q: offsets %d..%d", c.in, r.Start, r.End)
			}
		}
		if len(got) != len(c.want) {
			t.Fatalf("%q: got %v, want %v", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%q: got %v, want %v", c.in, got, c.want)
			}
		}
	}
	if !(Ref{Namespace: Shared}).IsShared() || (Ref{Namespace: "db"}).IsShared() {
		t.Fatal("IsShared")
	}
}

func TestReplace(t *testing.T) {
	got, err := Replace("a ${{db.U}}:${{ db.P }} b", func(r Ref) (string, error) { return "<" + r.Key + ">", nil })
	if err != nil || got != "a <U>:<P> b" {
		t.Fatalf("%q %v", got, err)
	}
	boom := errors.New("boom")
	if _, err := Replace("${{db.U}}", func(Ref) (string, error) { return "", boom }); err != boom {
		t.Fatalf("err %v", err)
	}
	if got, _ := Replace("no refs ${{", nil); got != "no refs ${{" {
		t.Fatalf("%q", got)
	}
	if Expr("db", "DATABASE_URL") != "${{db.DATABASE_URL}}" {
		t.Fatal(Expr("db", "DATABASE_URL"))
	}
}

// Plan 4 P2-6 SEC-1: the result never grows past the limit, and the check
// runs before the builder grows.
func TestReplaceLimit(t *testing.T) {
	big := strings.Repeat("v", 1000)
	lookup := func(Ref) (string, error) { return big, nil }
	if got, err := ReplaceLimit("a${{db.X}}b", 1002, lookup); err != nil || len(got) != 1002 {
		t.Fatalf("at the limit: %d %v", len(got), err)
	}
	for _, in := range []string{"a${{db.X}}bc", "${{db.X}}${{db.X}}", strings.Repeat("x", 1003) + "${{db.X}}"} {
		if _, err := ReplaceLimit(in, 1002, lookup); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("%.30q: err %v", in, err)
		}
	}
	// A value without references is not checked (the API caps written values).
	if got, err := ReplaceLimit("plain text", 3, nil); err != nil || got != "plain text" {
		t.Fatalf("%q %v", got, err)
	}
	// Lookup stops at the first reference that crosses the limit.
	calls := 0
	_, err := ReplaceLimit(strings.Repeat("${{a.B}}", 4096), 32<<10, func(Ref) (string, error) {
		calls++
		return strings.Repeat("s", 32<<10), nil
	})
	if !errors.Is(err, ErrTooLarge) || calls != 2 {
		t.Fatalf("err %v after %d lookups", err, calls)
	}
}

func TestIsPure(t *testing.T) {
	for in, want := range map[string]bool{
		"${{db.DATABASE_URL}}":          true,
		"${{ db.PGUSER }}${{shared.X}}": true,
		"":                              false,
		"plain":                         false,
		" ${{db.X}}":                    false,
		"${{db.X}}/app":                 false,
		"postgres://${{db.U}}:pw@h":     false,
		"${{db.X}} ${{db.Y}}":           false,
		"${{db}}":                       false,
		"$${{db.X}}":                    false,
	} {
		if got := IsPure(in); got != want {
			t.Errorf("IsPure(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestRename(t *testing.T) {
	for _, c := range [][2]string{
		{"plain", "plain"},
		{"${{db.X}}", "${{pg.X}}"},
		{"a ${{ db.X }}${{db.Y.Z}} ${{dbx.X}} ${{shared.db}} ${{api.db}} db.X ${{db}} $${{db.Q}}", "a ${{ pg.X }}${{pg.Y.Z}} ${{dbx.X}} ${{shared.db}} ${{api.db}} db.X ${{db}} $${{pg.Q}}"},
	} {
		if got := Rename(c[0], "db", "pg"); got != c[1] {
			t.Errorf("Rename(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}
