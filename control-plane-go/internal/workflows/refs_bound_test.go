package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/api"
	"infrapilot/internal/auth"
	"infrapilot/internal/logs"
	"infrapilot/internal/metrics"
	"infrapilot/internal/store"
)

// boundWorld is an app and the database "db" of one project, written to
// through the API and deployed by the worker's activity.
type boundWorld struct {
	env
	t            *testing.T
	job          store.Job
	app, db      store.Service
	owner, guest string
	handler      http.Handler
	signer       *auth.Signer
	log          *buildLogWriter
	otherPW      string
}

func newBoundWorld(t *testing.T) *boundWorld {
	t.Helper()
	w := &boundWorld{env: newEnv(t), t: t, log: &buildLogWriter{}, otherPW: "sentinel-other-pw-9c1e"} // gitleaks:allow
	w.acts.BuildLogs = w.log
	w.job, w.db = refJob(t, w.env)
	ctx := context.Background()
	var err error
	w.app, err = w.st.GetService(ctx, w.job.ServiceID)
	mustT(t, err)
	p := w.project()
	w.owner = p[0]
	guest, err := w.st.CreateUser(ctx, "guest@test.local", "h", nil)
	mustT(t, err)
	w.guest = guest.ID
	w.exec(`INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,'guest')`, p[1], w.guest)
	w.grant(w.app.ID)
	w.signer, err = auth.NewSigner("test-secret")
	mustT(t, err)
	w.handler = api.NewHandler(api.Deps{Store: w.st, Secrets: w.acts.Secrets, Signer: w.signer, Metrics: metrics.NewAPI(), Log: slog.New(slog.DiscardHandler)})
	return w
}

func (w *boundWorld) exec(q string, args ...any) {
	w.t.Helper()
	_, err := pool.Exec(context.Background(), q, args...)
	mustT(w.t, err)
}

// project is the project's owner and workspace.
func (w *boundWorld) project() (out [2]string) {
	w.t.Helper()
	mustT(w.t, pool.QueryRow(context.Background(), `SELECT "ownerUserId", "workspaceId" FROM "Project" WHERE "id" = $1`, w.job.ProjectID).Scan(&out[0], &out[1]))
	return out
}

func (w *boundWorld) grant(serviceID string) {
	w.t.Helper()
	w.exec(`INSERT INTO "AccessGrant" ("id","workspaceId","userId","serviceId","role") VALUES ($1,$2,$3,$1,'member')`, serviceID, w.project()[1], w.guest)
}

func (w *boundWorld) rename(s store.Service, name string) {
	w.t.Helper()
	_, err := w.st.RenameService(context.Background(), s.ID, name)
	mustT(w.t, err)
}

// send calls the API and wants the status.
func (w *boundWorld) send(user, method, path string, body any, want int) {
	w.t.Helper()
	tok, err := w.signer.Sign(user)
	mustT(w.t, err)
	b, err := json.Marshal(body)
	mustT(w.t, err)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, r)
	if rec.Code != want {
		w.t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, want)
	}
	if strings.Contains(rec.Body.String(), "refTargets") || strings.Contains(rec.Body.String(), "RefTargets") {
		w.t.Fatalf("the answer has the targets: %s", rec.Body)
	}
}

func (w *boundWorld) write(user, value string, want int) {
	w.t.Helper()
	w.send(user, "POST", "/services/"+w.app.ID+"/env", map[string]string{"key": "REF", "value": value}, want)
}

// deploys runs the container and wants REF to hold part.
func (w *boundWorld) deploys(part string) {
	w.t.Helper()
	n := len(w.docker.specs)
	if _, err := w.run(w.t, w.acts.RunContainer, RunInput{Job: w.job, Network: "n"}); err != nil {
		w.t.Fatal(err)
	}
	if got := w.docker.specs[n].Env["REF"]; !strings.Contains(got, part) {
		w.t.Fatalf("REF %q has no %q", got, part)
	}
}

// fails wants the deploy to end like one with an unknown service, whoever has
// the slug now, and nothing of that service anywhere.
func (w *boundWorld) fails(ref string) {
	w.t.Helper()
	calls, before := len(w.docker.calls), len(entriesOf(w.log, sourceSystem))
	_, err := w.run(w.t, w.acts.RunContainer, RunInput{Job: w.job, Network: "n"})
	if err == nil {
		w.t.Fatal("the reference resolved")
	}
	ae := appErrOf(w.t, err)
	if !ae.NonRetryable() || ae.Type() != "UnknownReference" || !strings.Contains(err.Error(), "unknown_reference: REF -> "+ref) {
		w.t.Fatalf("err %v", err)
	}
	if len(w.docker.calls) != calls {
		w.t.Fatal("docker was called")
	}
	slug, _, _ := strings.Cut(ref, ".")
	want := "[error] Variable REF references " + ref + ", but there is no service named " + slug + " in this project. Fix the reference in Variables. [unknown_reference]"
	lines := entriesOf(w.log, sourceSystem)[before:]
	if len(lines) != 1 || lines[0] != want {
		w.t.Fatalf("log %q, want %q", lines, want)
	}
	if all := err.Error() + w.logBuf.String(); strings.Contains(all, w.otherPW) || strings.Contains(all, sentinelPW) {
		w.t.Fatalf("a secret leaked: %s", all)
	}
}

// takeDB gives the slug "db" to a new database, as its project would.
func (w *boundWorld) takeDB() store.Service {
	w.t.Helper()
	w.rename(w.db, "old")
	other := addService(w.t, w.env, w.job.ProjectID, "db", store.TypePostgres)
	seedVar(w.t, w.env, other.ID, store.PostgresPasswordEnv, w.otherPW)
	return other
}

const dbRef = "${{db.DATABASE_URL}}"

func TestBoundReferenceWhenAnotherServiceTakesTheSlug(t *testing.T) {
	w := newBoundWorld(t)
	w.write(w.guest, dbRef, 403)
	w.grant(w.db.ID)
	w.write(w.guest, dbRef, 200)
	w.deploys(sentinelPW)
	other := w.takeDB()
	w.fails("db.DATABASE_URL")
	// Writing it again keeps it, and binds it to nothing new.
	w.write(w.guest, "x"+dbRef, 200)
	w.fails("db.DATABASE_URL")
	w.write(w.guest, "${{db.PGPASSWORD}}", 403)
	// The service has its name back: the reference means it again.
	w.rename(other, "newer")
	w.fails("db.DATABASE_URL")
	w.rename(w.db, "db")
	w.deploys(sentinelPW)
	// Somebody who may use the other one binds to it.
	w.rename(w.db, "old")
	w.rename(other, "db")
	w.grant(other.ID)
	w.write(w.guest, dbRef, 200)
	w.deploys(w.otherPW)
}

func TestBoundSelfReferenceAfterARename(t *testing.T) {
	w := newBoundWorld(t)
	w.send(w.guest, "POST", "/services/"+w.app.ID+"/env", map[string]string{"key": "TOKEN", "value": "own-token"}, 200)
	ref := w.app.Slug + ".TOKEN"
	w.write(w.guest, "${{"+ref+"}}", 200)
	w.deploys("own-token")
	w.send(w.owner, "PATCH", "/services/"+w.app.ID, map[string]string{"name": "moved"}, 200)
	w.fails(ref)
	other := addService(t, w.env, w.job.ProjectID, w.app.Slug, store.TypeApp)
	seedVar(t, w.env, other.ID, "TOKEN", w.otherPW)
	w.fails(ref)
}

func TestBoundReferenceThatWasKept(t *testing.T) {
	w := newBoundWorld(t)
	w.write(w.owner, dbRef+"${{later.X}}", 200)
	w.write(w.guest, dbRef, 200) // from the project, so what it names now
	w.deploys(sentinelPW)
	w.takeDB()
	w.fails("db.DATABASE_URL")

	// A kept reference to nothing stays one.
	w.write(w.owner, "${{later.X}}", 200)
	w.write(w.guest, "a${{later.X}}", 200)
	later := addService(t, w.env, w.job.ProjectID, "later", store.TypeApp)
	seedVar(t, w.env, later.ID, "X", w.otherPW)
	w.fails("later.X")
	w.write(w.guest, "b${{later.X}}", 200)
	w.fails("later.X")
}

// A reference of the project goes by the slug, as before.
func TestReferenceOfTheProjectGoesByTheSlug(t *testing.T) {
	w := newBoundWorld(t)
	w.grant(w.db.ID)
	w.write(w.guest, dbRef, 200)
	w.takeDB()
	w.fails("db.DATABASE_URL")
	w.write(w.owner, dbRef, 200)
	w.deploys(w.otherPW)
}

func TestReferenceFromBeforeTheColumn(t *testing.T) {
	w := newBoundWorld(t)
	w.exec(`INSERT INTO "EnvVar" ("id","serviceId","key","value") VALUES ('before',$1,'REF',$2)`, w.app.ID, mustEnc(t, w.env, dbRef))
	w.deploys(sentinelPW)
	w.takeDB()
	w.deploys(w.otherPW)
}

// A shared reference that was there resolves in a bound row too.
func TestBoundRowKeepsSharedReferences(t *testing.T) {
	w := newBoundWorld(t)
	_, err := w.st.SetProjectVar(context.Background(), w.job.ProjectID, "REGION", mustEnc(t, w.env, "eu-west"))
	mustT(t, err)
	w.write(w.owner, "${{shared.REGION}}", 200)
	w.write(w.guest, "in ${{shared.REGION}} "+dbRef, 403)
	w.write(w.guest, "in ${{shared.REGION}}", 200)
	w.deploys("in eu-west")
}

// Every sentence about a reference that fails is hidden from who may not see
// the project, and no other line is.
func TestReferenceErrorsAreRecognised(t *testing.T) {
	scope := refScopeFixture("a-password-of-the-db")
	hidden := func(msg string) bool {
		return logs.HideReference(logs.Entry{Source: sourceSystem, Message: "[error] " + msg, Timestamp: logs.FormatTime(time.Now())}).Message == logs.HiddenReferenceError
	}
	for _, v := range []string{"${{nope.X}}", "${{db.NOPE}}", "${{shared.NOPE}}", "${{fresh.DATABASE_URL}}"} {
		_, err := resolveRefs(map[string]string{"A": v}, scope)
		re, _ := err.(*refError) //nolint:errorlint // returned as is
		if re == nil || !hidden(re.line()) || !hidden(re.line()[:60]) {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, msg := range []string{(&refError{code: codeTooLarge, key: "A"}).line(), (&refError{code: codeTooLarge, key: "A", total: true}).line(), msgInvalidPortVar, msgInvalidSpec} {
		if hidden(msg) {
			t.Errorf("hidden: %s", msg)
		}
	}
}
