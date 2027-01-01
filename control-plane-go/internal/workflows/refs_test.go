package workflows

import (
	"errors"
	"fmt"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

// refScopeFixture: a postgres "db" with a password, a postgres "fresh"
// without one, an app "api" with a user variable, a system variable and a
// nested reference, and two shared variables.
func refScopeFixture(pw string) refScope {
	db := newRefTarget(refTargetInput{
		Slug: "db", ServiceType: store.TypePostgres, Password: pw,
		User:   map[string]string{"DATABASE_URL": "user-db-url", "EXTRA": "extra-value", "PGHOST": "shadowed-host"},
		System: map[string]string{"INFRAPILOT_PRIVATE_DOMAIN": "db.internal", "INFRAPILOT_SERVICE_ID": "svc-db"},
	})
	// STAFF-1: fresh has user rows named like its published URL and
	// password; they must never stand in before its first deploy.
	fresh := newRefTarget(refTargetInput{Slug: "fresh", ServiceType: store.TypePostgres,
		User: map[string]string{"DATABASE_URL": "user-url", "PGPASSWORD": "user-pw"}})
	api := newRefTarget(refTargetInput{
		Slug: "api", ServiceType: store.TypeApp,
		User: map[string]string{
			"TOKEN": "api-token-value", "NESTED": "x ${{db.PGPASSWORD}} y",
			"INFRAPILOT_PUBLIC_DOMAIN": "user-row-shadowed",
		},
		System: map[string]string{"INFRAPILOT_PUBLIC_DOMAIN": "api.example.com", "INFRAPILOT_PRIVATE_DOMAIN": "api.internal"},
	})
	return refScope{
		services: map[string]*refTarget{"db": db, "fresh": fresh, "api": api},
		shared:   map[string]string{"API_KEY": "shared-api-key", "REGION": "eu"},
	}
}

// Plan 4 P2-6: the resolution table.
func TestResolveRefsTable(t *testing.T) {
	const pw = "sentinel-db-pw-9d" // gitleaks:allow
	scope := refScopeFixture(pw)
	cases := []struct {
		name, in, want string
		code           string // "" = resolves
	}{
		{"literal", "plain", "plain", ""},
		{"simple", "${{db.DATABASE_URL}}", "postgresql://postgres:" + pw + "@db.internal:5432/app", ""},
		{"spaces", "${{  db.PGUSER }}", "postgres", ""},
		{"multiple", "postgres://${{db.PGUSER}}:${{db.PGPASSWORD}}@${{db.PGHOST}}/x", "postgres://postgres:" + pw + "@db.internal/x", ""},
		{"shared", "k=${{shared.API_KEY}};r=${{ shared.REGION }}", "k=shared-api-key;r=eu", ""},
		{"system var of the target", "https://${{api.INFRAPILOT_PUBLIC_DOMAIN}}", "https://api.example.com", ""},
		{"user var of an app", "${{api.TOKEN}}", "api-token-value", ""},
		{"user-only key of a db", "${{db.EXTRA}}", "extra-value", ""},
		{"published shadows a user var", "${{db.PGHOST}}", "db.internal", ""},
		{"published shadows a user DATABASE_URL", "${{db.DATABASE_URL}}", "postgresql://postgres:" + pw + "@db.internal:5432/app", ""},
		{"system shadows a user var", "${{api.INFRAPILOT_PUBLIC_DOMAIN}}", "api.example.com", ""},
		{"unknown service", "${{nope.X}}", "", "unknown_reference"},
		{"wrong case slug", "${{DB.PGUSER}}", "", "unknown_reference"},
		{"unknown var", "${{db.NOPE}}", "", "unknown_reference"},
		{"unknown shared", "${{shared.NOPE}}", "", "unknown_reference"},
		{"db without password: url", "${{fresh.DATABASE_URL}}", "", "unresolved_reference"},
		{"db without password: password", "${{fresh.PGPASSWORD}}", "", "unresolved_reference"},
		{"db without password: host resolves", "${{fresh.PGHOST}}", "fresh.internal", ""},
		{"db without password: typo", "${{fresh.DATABASE_UR}}", "", "unknown_reference"},
		{"db without password: user DATABASE_URL row never stands in", "${{fresh.DATABASE_URL}}", "", "unresolved_reference"},
		{"db without password: user PGPASSWORD row never stands in", "x${{fresh.PGPASSWORD}}", "", "unresolved_reference"},
		{"malformed stays literal", "${{db}} and ${db.X}", "${{db}} and ${db.X}", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := resolveRefs(map[string]string{"MY_VAR": c.in}, scope)
			if c.code != "" {
				var re *refError
				if !errors.As(err, &re) || re.code != c.code {
					t.Fatalf("err %v, want %s", err, c.code)
				}
				if strings.Contains(err.Error(), pw) || !strings.HasPrefix(err.Error(), c.code+": MY_VAR -> ") {
					t.Fatalf("message %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.env["MY_VAR"] != c.want {
				t.Fatalf("got %q, want %q", res.env["MY_VAR"], c.want)
			}
		})
	}
}

func TestResolveRefsMessages(t *testing.T) {
	scope := refScopeFixture("pw-long-enough")
	_, err := resolveRefs(map[string]string{"A": "${{db.NOPE}}"}, scope)
	if err == nil || err.Error() != "unknown_reference: A -> db.NOPE" {
		t.Fatalf("%v", err)
	}
	_, err = resolveRefs(map[string]string{"URL": "${{ fresh.DATABASE_URL }}"}, scope)
	if err == nil || err.Error() != "unresolved_reference: URL -> fresh.DATABASE_URL (fresh has not been deployed yet; deploy it first)" {
		t.Fatalf("%v", err)
	}
	// PROD-4: the [error] sentence says which case it is.
	_, err = resolveRefs(map[string]string{"A": "${{nope.X}}"}, scope)
	if re := (*refError)(nil); !errors.As(err, &re) || re.line() != "Variable A references nope.X, but there is no service named nope in this project. Fix the reference in Variables. [unknown_reference]" {
		t.Fatalf("%v", err)
	}
	_, err = resolveRefs(map[string]string{"A": "${{db.NOPE}}"}, scope)
	if re := (*refError)(nil); !errors.As(err, &re) || re.line() != "Variable A references db.NOPE, but the service db has no variable NOPE. It publishes DATABASE_URL, PGHOST, PGPORT, PGUSER, PGPASSWORD, PGDATABASE. Fix the reference in Variables. [unknown_reference]" {
		t.Fatalf("%v", err)
	}
	// The first failing key in key order wins, so the message is stable.
	_, err = resolveRefs(map[string]string{"B": "${{x.Y}}", "A": "${{z.Y}}"}, scope)
	if err == nil || err.Error() != "unknown_reference: A -> z.Y" {
		t.Fatalf("%v", err)
	}
}

// A referenced value that itself holds a reference is used as written, with
// a warning naming keys only.
func TestResolveRefsNestedIsLiteral(t *testing.T) {
	const pw = "sentinel-db-pw-9d" // gitleaks:allow
	res, err := resolveRefs(map[string]string{"N": "${{api.NESTED}}"}, refScopeFixture(pw))
	if err != nil {
		t.Fatal(err)
	}
	if res.env["N"] != "x ${{db.PGPASSWORD}} y" {
		t.Fatalf("got %q", res.env["N"])
	}
	if len(res.warnings) != 1 || !strings.Contains(res.warnings[0], "N") || !strings.Contains(res.warnings[0], "api.NESTED") ||
		strings.Contains(res.warnings[0], pw) {
		t.Fatalf("warnings %q", res.warnings)
	}
}

// STAFF-2 (a): the secret parts a reference resolved to are in the scrub
// list; non-secret parts (host, port, user, system variables) are not.
func TestResolveRefsScrubList(t *testing.T) {
	const pw = "sentinel-db-pw-9d" // gitleaks:allow
	res, err := resolveRefs(map[string]string{
		"URL": "${{db.DATABASE_URL}}", "P": "${{db.PGPASSWORD}}", "H": "${{db.PGHOST}}", "U": "${{db.PGUSER}}",
		"K": "${{shared.API_KEY}}", "T": "${{api.TOKEN}}", "D": "${{api.INFRAPILOT_PUBLIC_DOMAIN}}", "E": "${{db.EXTRA}}",
	}, refScopeFixture(pw))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{pw, "postgresql://postgres:" + pw + "@db.internal:5432/app", "shared-api-key", "api-token-value", "extra-value"} {
		if !slices.Contains(res.scrub, want) {
			t.Errorf("scrub lacks %q: %q", want, res.scrub)
		}
	}
	for _, not := range []string{"db.internal", "postgres", "api.example.com"} {
		if slices.Contains(res.scrub, not) {
			t.Errorf("scrub holds the non-secret %q", not)
		}
	}
}

// Values without a reference never need the scope (no store reads).
func TestRefSlugs(t *testing.T) {
	bySlug, shared := refKeys(map[string]string{"A": "${{db.X}} ${{shared.Y}}", "B": "${{api.Z}}${{db.Q}}${{db.X}}", "C": "plain"})
	if len(bySlug) != 2 || !slices.Equal(bySlug["db"], []string{"Q", "X"}) || !slices.Equal(bySlug["api"], []string{"Z"}) || !slices.Equal(shared, []string{"Y"}) {
		t.Fatalf("%v %v", bySlug, shared)
	}
	bySlug, shared = refKeys(map[string]string{"A": "plain"})
	if len(bySlug) != 0 || len(shared) != 0 {
		t.Fatalf("%v %v", bySlug, shared)
	}
}

// A reference to a database's URL also scrubs its bare password and the
// URL-escaped form, which the URL carries inside a larger value.
func TestResolveRefsScrubsPasswordOfReferencedDB(t *testing.T) {
	// STAFF-2: the escaped form is the published URL's own (every byte
	// outside unreserved), so sub-delims such as $ + ; are escaped too.
	for pw, esc := range map[string]string{
		"p@ss-sentinel-77": "p%40ss-sentinel-77", // gitleaks:allow
		"a$b+c;d=e&f,g":    "a%24b%2Bc%3Bd%3De%26f%2Cg",
	} {
		res, err := resolveRefs(map[string]string{"URL": "${{db.DATABASE_URL}}"}, refScopeFixture(pw))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.env["URL"], ":"+esc+"@") {
			t.Fatalf("URL %q lacks %q", res.env["URL"], esc)
		}
		for _, want := range []string{pw, esc} {
			if !slices.Contains(res.scrub, want) {
				t.Errorf("scrub lacks %q: %q", want, res.scrub)
			}
		}
	}
}

// Plan 4 P2-6 SEC-1: a value's resolution stops as soon as it would pass
// 32 KiB; 4,096 references to a 32 KiB value never build ~128 MiB.
func TestResolveRefsTooLarge(t *testing.T) {
	big := strings.Repeat("s", runtime.MaxEnvValueBytes)
	scope := refScope{
		services: map[string]*refTarget{"a": newRefTarget(refTargetInput{Slug: "a", ServiceType: store.TypeApp, User: map[string]string{"B": big}})},
		shared:   map[string]string{"BIG": big, "SMALL": "tiny"},
	}
	value := strings.Repeat("${{a.B}}", runtime.MaxEnvValueBytes/len("${{a.B}}"))
	var before, after goruntime.MemStats
	goruntime.GC()
	goruntime.ReadMemStats(&before)
	start := time.Now()
	_, err := resolveRefs(map[string]string{"HUGE": value, "OK": "${{shared.SMALL}}"}, scope)
	elapsed := time.Since(start)
	goruntime.ReadMemStats(&after)
	var re *refError
	if !errors.As(err, &re) || re.code != codeTooLarge || err.Error() != "reference_too_large: HUGE (longer than 32 KiB once its references are resolved)" {
		t.Fatalf("err %v", err)
	}
	if re.line() != "Variable HUGE is longer than 32 KiB once its references are resolved. Reference smaller values or split it into several variables. [reference_too_large]" {
		t.Fatalf("line %q", re.line())
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 8<<20 || elapsed > 2*time.Second {
		t.Fatalf("allocated %d bytes in %s", grown, elapsed)
	}
	// Exactly 32 KiB is fine; literal text that pushes it over is not.
	if res, err := resolveRefs(map[string]string{"X": "${{shared.BIG}}"}, scope); err != nil || len(res.env["X"]) != runtime.MaxEnvValueBytes {
		t.Fatalf("at the limit: %v", err)
	}
	if _, err := resolveRefs(map[string]string{"X": "${{shared.BIG}}!"}, scope); !errors.As(err, &re) || re.code != codeTooLarge {
		t.Fatalf("over by one: %v", err)
	}
	// The whole resolved env is capped at 1 MiB: 40 variables of 32 KiB.
	env := map[string]string{}
	for i := range 40 {
		env[fmt.Sprintf("V%02d", i)] = "${{shared.BIG}}"
	}
	_, err = resolveRefs(env, scope)
	if !errors.As(err, &re) || re.code != codeTooLarge || !re.total || re.key != "V31" ||
		re.line() != "Variable V31 brings this service's variables over 1 MiB in total once references are resolved. Reference smaller values. [reference_too_large]" {
		t.Fatalf("total: %v", err)
	}
}

// P2-6 re-review RR-1: each secret enters the scrub list once, however
// many references resolve to it, in first-seen order.
func TestResolveRefsScrubListHasNoDuplicates(t *testing.T) {
	const pw = "sentinel-db-pw-dup" // gitleaks:allow
	env := map[string]string{}
	for i := range 500 {
		env[fmt.Sprintf("K%03d", i)] = "${{db.PGPASSWORD}} ${{shared.API_KEY}} ${{db.DATABASE_URL}}"
	}
	res, err := resolveRefs(env, refScopeFixture(pw))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, v := range res.scrub {
		if seen[v] {
			t.Fatalf("duplicate %q in the scrub list (%d entries)", v, len(res.scrub))
		}
		seen[v] = true
	}
	if !seen[pw] || !seen["shared-api-key"] || len(res.scrub) > 6 {
		t.Fatalf("scrub %q", res.scrub)
	}
}

// Part 2 gate PROD-4: an unknown key of a managed database names what it
// publishes (names only, never a value).
func TestResolveRefsSuggestsPublishedKeys(t *testing.T) {
	my := newRefTarget(refTargetInput{Slug: "my", ServiceType: store.TypeMySQL, Password: "pw-long-enough"})
	fresh := newRefTarget(refTargetInput{Slug: "fresh", ServiceType: store.TypePostgres})
	api := newRefTarget(refTargetInput{Slug: "api", ServiceType: store.TypeApp, User: map[string]string{"TOKEN": "t"}})
	scope := refScope{services: map[string]*refTarget{"my": my, "fresh": fresh, "api": api}}
	for _, c := range []struct{ ref, want string }{
		{"${{my.DATABASE_URL}}", "Variable A references my.DATABASE_URL, but the service my has no variable DATABASE_URL. Did you mean MYSQL_URL? Fix the reference in Variables. [unknown_reference]"},
		{"${{my.MYSQLPASWORD}}", "Variable A references my.MYSQLPASWORD, but the service my has no variable MYSQLPASWORD. Did you mean MYSQLPASSWORD? Fix the reference in Variables. [unknown_reference]"},
		{"${{my.NOPE}}", "Variable A references my.NOPE, but the service my has no variable NOPE. It publishes MYSQL_URL, MYSQLHOST, MYSQLPORT, MYSQLUSER, MYSQLPASSWORD, MYSQLDATABASE. Fix the reference in Variables. [unknown_reference]"},
		// Before its first deploy the URL and password are still named (they become available).
		{"${{fresh.POSTGRES_URL}}", "Variable A references fresh.POSTGRES_URL, but the service fresh has no variable POSTGRES_URL. Did you mean DATABASE_URL? Fix the reference in Variables. [unknown_reference]"},
		// An app's own keys are not loaded: no suggestion.
		{"${{api.NOPE}}", "Variable A references api.NOPE, but the service api has no variable NOPE. Fix the reference in Variables. [unknown_reference]"},
	} {
		_, err := resolveRefs(map[string]string{"A": c.ref}, scope)
		re := (*refError)(nil)
		if !errors.As(err, &re) || re.line() != c.want {
			t.Errorf("%s: %v\n got %q\nwant %q", c.ref, err, lineOf(re), c.want)
		}
		if err != nil && strings.Contains(err.Error(), "Did you mean") {
			t.Errorf("Error() carries the suggestion: %v", err)
		}
	}
}

func lineOf(re *refError) string {
	if re == nil {
		return ""
	}
	return re.line()
}
