package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	w.call(user, method, path, body, want)
}

// call is send that returns the answer.
func (w *boundWorld) call(user, method, path string, body any, want int) string {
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
	return rec.Body.String()
}

// stored is the variable REF as it is kept: its text and its targets.
func (w *boundWorld) stored() (string, map[string]string) {
	w.t.Helper()
	v, err := w.st.GetEnvVar(context.Background(), w.app.ID, "REF")
	mustT(w.t, err)
	plain, err := w.acts.Secrets.Decrypt(v.Value)
	mustT(w.t, err)
	return plain, v.RefTargets
}

// failsGone wants the deploy to end because the service the reference was
// saved for is deleted, with the line that says so and nothing else.
func (w *boundWorld) failsGone(ref string) {
	w.t.Helper()
	w.failsSaying(ref, "[error] Variable REF references "+ref+", but the service it was saved for no longer exists. Save the variable again in Variables. [unknown_reference]")
}

// failsUnbound wants the deploy to end because the reference was saved for a
// name no service had, on a service that someone was given alone since.
func (w *boundWorld) failsUnbound(ref string) {
	w.t.Helper()
	name, _, _ := strings.Cut(ref, ".")
	w.failsSaying(ref, "[error] Variable REF references "+ref+", but it was saved when this project had no service named "+name+". Save the variable again in Variables. [unknown_reference]")
}

// failsSaying wants the deploy to end as an unknown reference with this one
// line, hidden from who may not see the project, and nothing else.
func (w *boundWorld) failsSaying(ref, want string) {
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
	lines := entriesOf(w.log, sourceSystem)[before:]
	if len(lines) != 1 || lines[0] != want {
		w.t.Fatalf("log %q, want %q", lines, want)
	}
	for _, msg := range []string{want, want[:50]} {
		if got := logs.HideReference(logs.Entry{Source: sourceSystem, Message: msg}).Message; got != logs.HiddenReferenceError {
			w.t.Fatalf("not hidden: %q", got)
		}
	}
	if all := err.Error() + w.logBuf.String(); strings.Contains(all, w.otherPW) || strings.Contains(all, sentinelPW) {
		w.t.Fatalf("a secret leaked: %s", all)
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
	// The reference stays with the service it was saved for, never the one
	// that has the slug now.
	other := w.takeDB()
	w.deploys(sentinelPW)
	// Writing it again keeps it, and binds it to nothing new.
	w.write(w.guest, "x"+dbRef, 200)
	w.deploys(sentinelPW)
	w.write(w.guest, "${{db.PGPASSWORD}}", 403)
	w.rename(other, "newer")
	w.deploys(sentinelPW)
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
	// It follows its own service, and its text says the new name.
	w.deploys("own-token")
	if text, targets := w.stored(); text != "${{moved.TOKEN}}" || len(targets) != 1 || targets["moved"] != w.app.ID {
		t.Fatalf("stored %q %v", text, targets)
	}
	other := addService(t, w.env, w.job.ProjectID, w.app.Slug, store.TypeApp)
	seedVar(t, w.env, other.ID, "TOKEN", w.otherPW)
	w.deploys("own-token")
}

func TestBoundReferenceThatWasKept(t *testing.T) {
	w := newBoundWorld(t)
	w.write(w.owner, dbRef+"${{later.X}}", 200)
	w.write(w.guest, dbRef, 200) // from the project, so what it names now
	w.deploys(sentinelPW)
	w.takeDB()
	w.deploys(sentinelPW)

	// A kept reference to nothing stays one.
	w.write(w.owner, "${{later.X}}", 200)
	w.write(w.guest, "a${{later.X}}", 200)
	later := addService(t, w.env, w.job.ProjectID, "later", store.TypeApp)
	seedVar(t, w.env, later.ID, "X", w.otherPW)
	w.fails("later.X")
	w.write(w.guest, "b${{later.X}}", 200)
	w.fails("later.X")
}

// A project member's reference is bound to what has the name when it is saved.
func TestReferenceOfTheProjectIsBoundWhenSaved(t *testing.T) {
	w := newBoundWorld(t)
	w.grant(w.db.ID)
	w.write(w.guest, dbRef, 200)
	other := w.takeDB()
	w.deploys(sentinelPW)
	w.write(w.owner, dbRef, 200)
	if _, targets := w.stored(); len(targets) != 1 || targets["db"] != other.ID {
		t.Fatalf("targets %v", targets)
	}
	w.deploys(w.otherPW)
}

// A project member's reference follows its service through a rename: it
// resolves, its text is rewritten, and nobody is asked to fix it.
func TestMemberReferenceFollowsARename(t *testing.T) {
	w := newBoundWorld(t)
	w.write(w.owner, "a ${{ db.DATABASE_URL }} b ${{db.PGHOST}} ${{shared.NOPE}}${{api.X}}", 200)
	w.write(w.owner, "url=${{ db.DATABASE_URL }} host=${{db.PGHOST}}", 200)
	if _, targets := w.stored(); len(targets) != 1 || targets["db"] != w.db.ID {
		t.Fatalf("targets %v", targets)
	}
	w.deploys(sentinelPW)
	answer := w.call(w.owner, "PATCH", "/services/"+w.db.ID, map[string]string{"name": "pg"}, 200)
	if !strings.Contains(answer, `"referencedBy":[]`) {
		t.Fatalf("answer %s", answer)
	}
	if text, targets := w.stored(); text != "url=${{ pg.DATABASE_URL }} host=${{pg.PGHOST}}" || len(targets) != 1 || targets["pg"] != w.db.ID {
		t.Fatalf("stored %q %v", text, targets)
	}
	w.deploys(sentinelPW)
	w.deploys("host=pg.internal")
	// Another service takes the old name: the reference does not move to it.
	other := addService(t, w.env, w.job.ProjectID, "db", store.TypePostgres)
	seedVar(t, w.env, other.ID, store.PostgresPasswordEnv, w.otherPW)
	w.deploys(sentinelPW)
	// A rename by the store alone (no rewrite): the old text still resolves.
	w.rename(w.db, "third")
	w.deploys(sentinelPW)
	if text, _ := w.stored(); !strings.Contains(text, "pg.PGHOST") {
		t.Fatalf("stored %q", text)
	}
}

// A rename leaves alone what it cannot rewrite, and says who needs a hand.
func TestRenameListsOnlyUnboundReferences(t *testing.T) {
	w := newBoundWorld(t)
	// From before the column: goes by the slug, so the rename breaks it.
	w.exec(`INSERT INTO "EnvVar" ("id","serviceId","key","value") VALUES ('before',$1,'REF',$2)`, w.app.ID, mustEnc(t, w.env, dbRef))
	answer := w.call(w.owner, "PATCH", "/services/"+w.db.ID, map[string]string{"name": "pg"}, 200)
	if !strings.Contains(answer, `"referencedBy":["`+w.app.Name+`"]`) {
		t.Fatalf("answer %s", answer)
	}
	if text, targets := w.stored(); text != dbRef || targets != nil {
		t.Fatalf("stored %q %v", text, targets)
	}
	w.fails("db.DATABASE_URL")
	// A variable that already holds another reference under the new name
	// keeps its text, and still resolves by the id.
	w.write(w.owner, "${{pg.DATABASE_URL}}", 200)
	w.exec(`UPDATE "EnvVar" SET "refTargets" = jsonb_build_object('pg', $2::text, 'db', '') WHERE "serviceId" = $1 AND "key" = 'REF'`, w.app.ID, w.db.ID)
	w.send(w.owner, "PATCH", "/services/"+w.db.ID, map[string]string{"name": "db"}, 200)
	if text, _ := w.stored(); text != "${{pg.DATABASE_URL}}" {
		t.Fatalf("stored %q", text)
	}
	w.deploys(sentinelPW)
}

// A reference whose service was deleted does not go to the next one with
// that name, and the log says what to do.
func TestBoundReferenceToADeletedService(t *testing.T) {
	w := newBoundWorld(t)
	w.write(w.owner, dbRef, 200)
	w.deploys(sentinelPW)
	w.exec(`UPDATE "Service" SET "deletedAt" = now() WHERE "id" = $1`, w.db.ID)
	w.failsGone("db.DATABASE_URL")
	other := addService(t, w.env, w.job.ProjectID, "db", store.TypePostgres)
	seedVar(t, w.env, other.ID, store.PostgresPasswordEnv, w.otherPW)
	w.failsGone("db.DATABASE_URL")
	// Saved again, it means the new one.
	w.write(w.owner, dbRef, 200)
	w.deploys(w.otherPW)
}

// A project member may reference a name nobody has yet: it resolves once a
// service takes it. Not on a service somebody has been given alone: whoever
// wrote it may be limited to that service by now, and the reference would
// read, into a service they control, whatever takes the name later. There it
// fails until it is saved again (and bound); when nobody has the service
// alone any more it goes by the name as before.
func TestMemberReferenceToANameNobodyHasYet(t *testing.T) {
	w := newBoundWorld(t) // the guest has a member grant on the app
	w.write(w.owner, "${{later.X}} "+dbRef, 200)
	if _, targets := w.stored(); len(targets) != 1 || targets["db"] != w.db.ID {
		t.Fatalf("targets %v", targets)
	}
	w.failsUnbound("later.X") // the same line whether or not something has the name
	later := addService(t, w.env, w.job.ProjectID, "later", store.TypeApp)
	seedVar(t, w.env, later.ID, "X", "later-value")
	w.failsUnbound("later.X")
	if strings.Contains(w.logBuf.String(), "later-value") {
		t.Fatal("the value was read")
	}
	// A viewer of the service alone cannot change it: as before.
	w.exec(`UPDATE "AccessGrant" SET "role" = 'viewer' WHERE "serviceId" = $1`, w.app.ID)
	w.deploys("later-value ")
	w.exec(`UPDATE "AccessGrant" SET "role" = 'member' WHERE "serviceId" = $1`, w.app.ID)
	w.failsUnbound("later.X")
	// Saved again by a project member: bound to the service, and it resolves.
	w.write(w.owner, "${{later.X}} "+dbRef, 200)
	if _, targets := w.stored(); targets["later"] != later.ID {
		t.Fatalf("targets %v", targets)
	}
	w.deploys("later-value ")
}

// A row from before references were bound (no targets at all) still goes by
// the name on a service somebody was given alone, until bind-references ran.
func TestUnboundRowOnASharedServiceStillGoesByTheName(t *testing.T) {
	w := newBoundWorld(t)
	w.write(w.owner, dbRef, 200)
	w.exec(`UPDATE "EnvVar" SET "refTargets" = NULL WHERE "serviceId" = $1`, w.app.ID)
	w.deploys(sentinelPW)
}

// A rename and a write of a variable that names the renamed service, at the
// same time: the variable is never lost and never bound to a name it does not
// say. Whatever the order, it ends bound to the database under the name it
// has, or unbound under a name the database no longer has.
func TestRenameAndVariableWriteAtTheSameTime(t *testing.T) {
	w := newBoundWorld(t)
	names := []string{"db", "pg"}
	for i := range 40 {
		from, to := names[i%2], names[(i+1)%2]
		value := "v" + strconv.Itoa(i) + " ${{" + from + ".DATABASE_URL}}"
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.send(w.owner, "PATCH", "/services/"+w.db.ID, map[string]string{"name": to}, 200)
		}()
		w.write(w.owner, value, 200)
		<-done
		text, targets := w.stored()
		switch id, bound := targets[to]; {
		case !strings.HasPrefix(text, "v"+strconv.Itoa(i)+" "):
			t.Fatalf("round %d: the write was lost: %q", i, text)
		case bound && (id != w.db.ID || len(targets) != 1 || !strings.Contains(text, "${{"+to+".DATABASE_URL}}")):
			t.Fatalf("round %d: bound wrongly: %q %v", i, text, targets)
		case !bound && (len(targets) != 0 || !strings.Contains(text, "${{"+from+".DATABASE_URL}}")):
			t.Fatalf("round %d: unbound wrongly: %q %v", i, text, targets)
		}
		if bound := len(targets) == 1; bound {
			w.deploys(sentinelPW)
		} else {
			// Saved for a name nothing had, on a service the guest has alone.
			w.failsUnbound(from + ".DATABASE_URL")
		}
	}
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
	scope.bound = map[string]map[string]string{"A": {"gone": "deleted-id", "never": ""}, "B": {}}
	scope.ownMembers = true
	for _, v := range []string{"${{nope.X}}", "${{db.NOPE}}", "${{shared.NOPE}}", "${{fresh.DATABASE_URL}}", "${{gone.X}}", "${{never.X}}", "B=${{db.DATABASE_URL}}"} {
		key := "A"
		if k, rest, ok := strings.Cut(v, "=$"); ok {
			key, v = k, "$"+rest
		}
		_, err := resolveRefs(map[string]string{key: v}, scope)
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
