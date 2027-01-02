package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/store"
)

type wsAnswer struct {
	ID, Name, Role string
	Personal       bool
	MemberCount    int
}

type inviteAnswer struct {
	ID, Email, Role, InvitedByEmail, Token string
	ExpiresAt                              time.Time
}

func (h *roleHarness) registered(email string) (id, tok string) {
	h.t.Helper()
	u, err := h.st.CreateUser(context.Background(), email, "h", nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return u.ID, h.token(u.ID)
}

// The whole story, with the answers the UI is built on and the audit lines.
func TestWorkspaceStory(t *testing.T) {
	h := newRoleHarness(t)
	annID, ann := h.registered("ann@x.co")
	bobID, bob := h.registered("Bob@X.co")
	_, eve := h.registered("eve@x.co")

	l := decode[[]wsAnswer](t, h.send("GET", "/workspaces", ann, nil))
	if len(l) != 1 || l[0] != (wsAnswer{store.PersonalWorkspaceID(annID), "Personal", "owner", true, 1}) {
		t.Fatalf("at first %+v", l)
	}
	for _, name := range []any{"", "a", strings.Repeat("x", 101), nil, 5} {
		expectStatus(t, h.send("POST", "/workspaces", ann, obj{"name": name}), 400)
	}
	rec := h.send("POST", "/workspaces", ann, obj{"name": "  Team  "})
	expectStatus(t, rec, 200)
	ws := decode[wsAnswer](t, rec)
	if ws.Name != "Team" || ws.Role != "owner" || ws.Personal || ws.MemberCount != 1 {
		t.Fatalf("made %+v", ws)
	}
	base := "/workspaces/" + ws.ID
	expectStatus(t, h.send("PATCH", base, ann, obj{"name": "Crew"}), 200)

	// Invite.
	for _, b := range []obj{{"email": "nonsense", "role": "member"}, {"email": "bob@x.co", "role": "owner"}, {"email": "bob@x.co", "role": "x"}, {"email": "bob@x.co"}, {"role": "member"}} {
		expectStatus(t, h.send("POST", base+"/invites", ann, b), 400)
	}
	expectError(t, h.send("POST", base+"/invites", ann, obj{"email": "ANN@x.co", "role": "member"}), 409, "already_member")
	rec = h.send("POST", base+"/invites", ann, obj{"email": "bob@x.co", "role": "member"})
	expectStatus(t, rec, 200)
	inv := decode[inviteAnswer](t, rec)
	if inv.Email != "bob@x.co" || inv.Role != "member" || inv.InvitedByEmail != "ann@x.co" || len(inv.Token) != inviteTokenLen || time.Until(inv.ExpiresAt) < 6*24*time.Hour {
		t.Fatalf("invite %+v", inv)
	}
	var stored string
	if err := pool.QueryRow(context.Background(), `SELECT "tokenHash" || ' ' || i::text FROM "WorkspaceInvite" i`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, inv.Token) || !strings.HasPrefix(stored, inviteHash(inv.Token)+" ") {
		t.Fatal("the database holds the token, or not its hash")
	}
	rec = h.send("GET", base+"/invites", ann, nil)
	if got := decode[[]inviteAnswer](t, rec); len(got) != 1 || got[0].ID != inv.ID || strings.Contains(rec.Body.String(), "oken") {
		t.Fatalf("list %s", rec.Body)
	}

	// Only Bob learns what it is for.
	for _, p := range []string{"/invites/preview", "/invites/accept"} {
		rec = h.send("POST", p, eve, obj{"token": inv.Token})
		expectError(t, rec, 403, "invite_other_email")
		for _, bad := range []any{"", "short", inv.Token + "a", strings.Repeat("A", inviteTokenLen)} {
			expectError(t, h.send("POST", p, bob, obj{"token": bad}), 404, "invite_not_found")
		}
		expectStatus(t, h.send("POST", p, "", obj{"token": inv.Token}), 401)
	}
	rec = h.send("POST", "/invites/preview", bob, obj{"token": inv.Token})
	expectStatus(t, rec, 200)
	if p := decode[map[string]any](t, rec); p["workspaceName"] != "Crew" || p["role"] != "member" || p["invitedByEmail"] != "ann@x.co" || len(p) != 6 {
		t.Fatalf("preview %v", p)
	}
	rec = h.send("POST", "/invites/accept", bob, obj{"token": inv.Token})
	expectStatus(t, rec, 200)
	if got := decode[wsAnswer](t, rec); got != (wsAnswer{ws.ID, "Crew", "member", false, 2}) {
		t.Fatalf("accepted %+v", got)
	}
	expectError(t, h.send("POST", "/invites/accept", bob, obj{"token": inv.Token}), 404, "invite_not_found")

	// Members and roles.
	members := decode[[]map[string]any](t, h.send("GET", base+"/members", bob, nil))
	if len(members) != 2 || members[0]["userId"] != annID || members[0]["you"] != false || members[1]["email"] != "Bob@X.co" || members[1]["you"] != true || members[1]["role"] != "member" {
		t.Fatalf("members %v", members)
	}
	ownAnn, toBob := base+"/members/"+annID, base+"/members/"+bobID
	expectError(t, h.send("DELETE", ownAnn, ann, nil), 409, "last_owner")
	expectError(t, h.send("PATCH", ownAnn, ann, obj{"role": "admin"}), 409, "last_owner")
	expectError(t, h.send("PATCH", toBob, ann, obj{"role": "boss"}), 400, "invalid_role")
	expectStatus(t, h.send("PATCH", toBob, ann, obj{"role": "admin"}), 200)
	expectError(t, h.send("PATCH", ownAnn, bob, obj{"role": "viewer"}), 403, "role_forbidden")
	expectError(t, h.send("DELETE", ownAnn, bob, nil), 403, "role_forbidden")
	expectError(t, h.send("PATCH", toBob, bob, obj{"role": "owner"}), 403, "role_forbidden")
	expectError(t, h.send("PATCH", base+"/members/nobody", ann, obj{"role": "viewer"}), 404, "member_not_found")
	expectError(t, h.send("DELETE", base+"/members/no%20id", ann, nil), 404, "member_not_found")

	// Projects.
	rec = h.send("POST", "/projects", bob, obj{"name": "shared", "workspaceId": ws.ID})
	expectStatus(t, rec, 200)
	p := decode[map[string]any](t, rec)
	if p["workspaceId"] != ws.ID || p["role"] != "admin" || p["ownerUserId"] != bobID {
		t.Fatalf("project %v", p)
	}
	rec = h.send("POST", "/projects", ann, obj{"name": "mine"})
	if p := decode[map[string]any](t, rec); p["workspaceId"] != store.PersonalWorkspaceID(annID) || p["role"] != "owner" {
		t.Fatalf("default %v", p)
	}
	names := func(tok, q string) []string {
		out := []string{}
		for _, p := range decode[[]map[string]any](t, h.send("GET", "/projects"+q, tok, nil)) {
			out = append(out, fmt.Sprint(p["name"], " ", p["role"]))
		}
		slices.Sort(out)
		return out
	}
	if a, b, c := names(ann, ""), names(ann, "?workspaceId="+ws.ID), names(bob, ""); !slices.Equal(a, []string{"mine owner", "shared owner"}) ||
		!slices.Equal(b, []string{"shared owner"}) || !slices.Equal(c, []string{"shared admin"}) {
		t.Fatalf("lists %v %v %v", a, b, c)
	}
	for _, id := range []string{ws.ID, "nope", "no id", store.PersonalWorkspaceID(annID)} {
		expectError(t, h.send("POST", "/projects", eve, obj{"name": "sneak", "workspaceId": id}), 404, "workspace_not_found")
	}
	expectError(t, h.send("DELETE", base, ann, nil), 409, "workspace_not_empty")
	if _, err := pool.Exec(context.Background(), `DELETE FROM "Project" WHERE "workspaceId" = $1`, ws.ID); err != nil {
		t.Fatal(err)
	}

	// Revoke, leave, delete.
	inv2 := decode[inviteAnswer](t, h.send("POST", base+"/invites", ann, obj{"email": "eve@x.co", "role": "viewer"}))
	expectStatus(t, h.send("DELETE", base+"/invites/"+inv2.ID, ann, nil), 204)
	expectError(t, h.send("DELETE", base+"/invites/"+inv2.ID, ann, nil), 404, "invite_not_found")
	expectError(t, h.send("POST", "/invites/accept", eve, obj{"token": inv2.Token}), 404, "invite_not_found")
	expectStatus(t, h.send("DELETE", toBob, bob, nil), 204)
	expectError(t, h.send("GET", base+"/members", bob, nil), 404, "workspace_not_found")
	personal := "/workspaces/" + store.PersonalWorkspaceID(annID)
	expectError(t, h.send("DELETE", personal, ann, nil), 409, "personal_workspace")
	expectError(t, h.send("DELETE", personal+"/members/"+annID, ann, nil), 409, "personal_workspace")
	expectStatus(t, h.send("DELETE", base, ann, nil), 204)
	expectError(t, h.send("GET", base+"/members", ann, nil), 404, "workspace_not_found")

	log := h.logs.String()
	for _, want := range []string{"workspace invite made", "workspace invite accepted", "workspace invite revoked", "workspace role changed", "workspace member removed", "from=member to=admin"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in the log", want)
		}
	}
	for _, not := range []string{inv.Token, inv2.Token, inviteHash(inv.Token), "@x.co", "@X.co"} {
		if strings.Contains(log, not) {
			t.Errorf("the log holds %q", not)
		}
	}
}

func TestInviteRoutesLimits(t *testing.T) {
	h := newRoleHarness(t)
	_, tok := h.newUser()
	var codes []int
	for range inviteBurst + 1 {
		codes = append(codes, h.do("POST", "/invites/preview", tok, obj{"token": "x"}).Code)
	}
	if codes[inviteBurst-1] != 404 || codes[inviteBurst] != 429 {
		t.Errorf("per address: %v", codes)
	}
	codes = nil
	for range workspaceBurst + 1 {
		codes = append(codes, h.send("POST", "/workspaces", tok, obj{"name": "ws"}).Code)
	}
	if codes[workspaceBurst-1] != 200 || codes[workspaceBurst] != 429 {
		t.Errorf("workspaces per user: %v", codes)
	}
	ws := decode[[]wsAnswer](t, h.send("GET", "/workspaces", tok, nil))[1].ID
	for i := range store.MaxInvitesPerHour {
		expectStatus(t, h.send("POST", "/workspaces/"+ws+"/invites", tok, obj{"email": fmt.Sprintf("u%d@x.co", i), "role": "viewer"}), 200)
	}
	rec := h.send("POST", "/workspaces/"+ws+"/invites", tok, obj{"email": "more@x.co", "role": "viewer"})
	expectError(t, rec, 429, "too_many_requests")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
}

// A user who owns both workspaces still cannot reach something of B through
// A's path, nor tie the two together.
func TestIDsOfAnotherWorkspaceInThePath(t *testing.T) {
	h := newRoleHarness(t)
	a, b := h.world(), h.world()
	uid, tok := a.id[store.RoleOwner], a.tok[store.RoleOwner]
	h.member(b.ws, uid, store.RoleOwner)
	before := h.snapshot()
	link := obj{"installationId": b.n, "repoId": b.n, "branch": "main"}
	for name, c := range map[string]struct {
		method, url string
		body        any
		code        int
		err         string
	}{
		"invite":          {"DELETE", "/workspaces/" + a.ws + "/invites/" + b.invite, nil, 404, "invite_not_found"},
		"member":          {"DELETE", "/workspaces/" + a.ws + "/members/" + b.target, nil, 404, "member_not_found"},
		"role":            {"PATCH", "/workspaces/" + a.ws + "/members/" + b.target, obj{"role": "viewer"}, 404, "member_not_found"},
		"detect run":      {"GET", "/services/" + a.app + "/detect/" + b.detect, nil, 404, ""},
		"convert":         {"POST", "/services/" + a.legacy + "/convert", obj{"detectRunId": b.legacyDetect}, 404, "detect_run_not_found"},
		"connection":      {"POST", "/services/connections", obj{"sourceId": a.app, "targetId": b.db}, 404, "Service not found"},
		"create from B's": {"POST", "/services", obj{"projectId": a.project, "github": link}, 404, "github_installation_not_found"},
		"link B's":        {"PATCH", "/services/" + a.app + "/settings", obj{"github": obj{"installationId": b.n, "repoId": b.n}}, 404, "github_installation_not_found"},
	} {
		rec := h.send(c.method, c.url, tok, c.body)
		if rec.Code != c.code || c.err != "" && rec.Body.String() != `{"error":"`+c.err+`"}`+"\n" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	// The canvas ignores or refuses ids of another project; either way B stays.
	h.send("PUT", "/projects/"+a.project+"/canvas", tok, obj{"services": []obj{{"id": b.app, "positionX": 77, "positionY": 77}}})
	if h.snapshot() != before {
		t.Error("something changed")
	}
}

func TestListsAreFiltered(t *testing.T) {
	h := newRoleHarness(t)
	a, b := h.world(), h.world()
	_, tok := h.newUser()
	h.member(a.ws, func() string { id, _ := h.srv.Signer.Verify(tok); return id }(), store.RoleViewer)
	svcs := decode[[]map[string]any](t, h.send("GET", "/services", tok, nil))
	deps := decode[[]map[string]any](t, h.send("GET", "/deployments", tok, nil))
	if len(svcs) != 4 || len(deps) != 1 || deps[0]["id"] != a.dep {
		t.Fatalf("%d services, deployments %v", len(svcs), deps)
	}
	for _, s := range svcs {
		if s["projectId"] != a.project {
			t.Errorf("service of another workspace: %v", s)
		}
	}
	for _, u := range []string{"/services?projectId=" + b.project, "/deployments?serviceId=" + b.app} {
		if rec := h.send("GET", u, tok, nil); rec.Code == 200 && rec.Body.String() != "[]\n" || rec.Code != 200 && rec.Code != 404 {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body)
		}
	}
}

// Losing the membership or the role counts from the next request.
func TestRemovalIsImmediate(t *testing.T) {
	h := newRoleHarness(t)
	w := h.world()
	tok, owner := w.tok[store.RoleMember], w.tok[store.RoleOwner]
	member := "/workspaces/" + w.ws + "/members/" + w.id[store.RoleMember]
	url := "/services/" + w.app + "/env?reveal=true"
	rec := h.send("GET", url, tok, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "hunter2-secret") {
		t.Fatalf("member: %d %s", rec.Code, rec.Body)
	}
	expectStatus(t, h.send("PATCH", member, owner, obj{"role": "viewer"}), 200)
	expectError(t, h.send("GET", url, tok, nil), 403, "role_forbidden")
	if rec = h.send("GET", "/services/"+w.app+"/env", tok, nil); rec.Code != 200 || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("viewer, masked: %d %s", rec.Code, rec.Body)
	}
	expectStatus(t, h.send("DELETE", member, owner, nil), 204)
	expectError(t, h.send("GET", "/services/"+w.app+"/env", tok, nil), 404, "service_not_found")
}

// A service shows its GitHub link to every member, not only to who linked it.
func TestMembersSeeTheGithubLink(t *testing.T) {
	h := newRoleHarness(t)
	w := h.world()
	rec := h.send("POST", "/services", w.tok[store.RoleMember], obj{"projectId": w.project, "github": obj{"installationId": w.n, "repoId": w.n, "branch": "main"}})
	expectStatus(t, rec, 200)
	id := decode[ghService](t, rec).ID
	if svc := decode[ghService](t, h.send("GET", "/services/"+id, w.tok[store.RoleViewer], nil)); !svc.linked(w.n, w.n) || !svc.Github.Connected {
		t.Fatalf("for a viewer: %+v", svc.Github)
	}
}

// The state names the workspace, the role is read again when it comes back,
// and only admins get one.
func TestConnectBelongsToTheWorkspace(t *testing.T) {
	h := newRoleHarness(t)
	w := h.world()
	status := "/github/status?workspaceId=" + w.ws
	for _, role := range []store.Role{store.RoleViewer, store.RoleMember} {
		n := len(h.srv.GitHub.States.(*fakeTickets).m)
		m := decode[map[string]any](t, h.send("GET", status, w.tok[role], nil))
		if m["canManage"] != false || m["installUrl"] != "" || m["authorizeUrl"] != "" || len(m["installations"].([]any)) != 1 || len(h.srv.GitHub.States.(*fakeTickets).m) != n {
			t.Errorf("%s: %v", role, m)
		}
	}
	m := decode[map[string]any](t, h.send("GET", status, w.tok[store.RoleAdmin], nil))
	if m["canManage"] != true || m["workspaceId"] != w.ws || !strings.Contains(m["installUrl"].(string), "state=") {
		t.Fatalf("admin: %v", m)
	}
	connect := func(role store.Role, state string) int {
		return h.send("POST", "/github/installations", w.tok[role], obj{"code": ghCode, "state": state, "installationId": w.connectable}).Code
	}
	// Demoted between the two steps.
	state := h.connectState(w.id[store.RoleAdmin], w.ws)
	h.member(w.ws, w.id[store.RoleAdmin], store.RoleMember)
	if code := connect(store.RoleAdmin, state); code != 403 {
		t.Errorf("demoted: %d", code)
	}
	if code := connect(store.RoleOwner, h.connectState(w.id[store.RoleMember], w.ws)); code != 400 {
		t.Errorf("another user's state: %d", code)
	}
	if code := connect(store.RoleOwner, h.connectState(w.id[store.RoleOwner], w.ws)); code != 200 {
		t.Errorf("owner: %d", code)
	}
	// It is the workspace's: not in the owner's personal one, and not to be
	// taken there either.
	personal := decode[ghStatus](t, h.send("GET", "/github/status", w.tok[store.RoleOwner], nil))
	if len(personal.Installations) != 0 {
		t.Errorf("personal: %+v", personal)
	}
	own := store.PersonalWorkspaceID(w.id[store.RoleOwner])
	if code := connect(store.RoleOwner, h.connectState(w.id[store.RoleOwner], own)); code != 409 {
		t.Errorf("to the personal workspace: %d", code)
	}
	if !strings.Contains(h.logs.String(), "workspaceId="+w.ws) {
		t.Error("the log does not name the workspace")
	}
}

// A shared workspace gets no account its user did not name: the other members
// would read its private repositories.
func TestConnectASharedWorkspaceAsksFirst(t *testing.T) {
	g := newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	g.gh.visible = []int64{77, 79}
	expectStatus(t, g.connect(tok, g.state(tok), 77), 200)
	expectStatus(t, g.do("DELETE", "/github/installations/77", tok, nil), 204)
	rec := g.do("POST", "/workspaces", tok, map[string]string{"name": "Team"})
	expectStatus(t, rec, 200)
	ws := decode[map[string]any](t, rec)["id"].(string)
	state := func() string {
		t.Helper()
		m := decode[map[string]any](t, g.do("GET", "/github/status?workspaceId="+ws, tok, nil))
		u, err := url.Parse(m["authorizeUrl"].(string))
		if err != nil || u.Query().Get("state") == "" {
			t.Fatalf("no state for %s: %v", uid, m)
		}
		return u.Query().Get("state")
	}
	rec = g.connect(tok, state(), nil)
	expectStatus(t, rec, 200)
	if st := decode[ghStatus](t, rec); len(st.Linked) != 0 || !slices.Equal(st.Skipped, []ghSkipped{{77, "acct-77", "needs_choice"}, {79, "acct-79", "needs_choice"}}) {
		t.Fatalf("without an id: %+v", st)
	}
	expectStatus(t, g.connect(tok, state(), 79), 200)
	rec = g.connect(tok, state(), nil) // held now: refreshed
	if st := decode[ghStatus](t, rec); !slices.Equal(st.Linked, []int64{79}) {
		t.Fatalf("held: %+v", st)
	}
}

// Seeing an organisation's installation is not enough to link it.
func TestConnectOrganisationNeedsItsAdmin(t *testing.T) {
	g := newGithubHarness(t)
	_, tok := g.user("a@x.co")
	g.gh.visible = []int64{77, 78}
	for _, role := range []string{"member", "billing_manager", "pending", "-"} {
		g.gh.orgRole["acct-78"] = role
		rec := g.connect(tok, g.state(tok), 78)
		expectStatus(t, rec, 403)
		if m := decode[map[string]string](t, rec); m["error"] != "github_installation_forbidden" || m["reason"] != "not_org_admin" || m["message"] == "" {
			t.Errorf("%s: %v", role, m)
		}
	}
	if st := g.linkAll(tok); !slices.Equal(st.Linked, []int64{77}) || !slices.Equal(st.Skipped, []ghSkipped{{78, "acct-78", "not_org_admin"}}) {
		t.Errorf("link-all %+v", st)
	}
	const path = "/user/memberships/orgs/acct-78"
	g.gh.set(path, 403, nil, `{"message":"Resource not accessible by integration"}`)
	rec := g.connect(tok, g.state(tok), 78)
	if m := decode[map[string]string](t, rec); rec.Code != 403 || m["reason"] != "org_unreadable" || !strings.Contains(m["message"], "Members: read") {
		t.Errorf("without the permission: %d %v", rec.Code, m)
	}
	if st := g.linkAll(tok); !slices.Equal(st.Skipped, []ghSkipped{{78, "acct-78", "org_unreadable"}}) {
		t.Errorf("link-all without the permission: %+v", st)
	}
	g.gh.set(path, 502, nil, ``)
	expectError(t, g.connect(tok, g.state(tok), nil), 503, "github_unavailable")
}

// What was linked before the rule stays, and a new visit keeps it up to date
// without asking; once disconnected it needs an administrator again.
func TestLinkedOrganisationKeepsWorking(t *testing.T) {
	g := newGithubHarness(t)
	uid, tok := g.user("a@x.co")
	g.gh.visible = []int64{78}
	g.gh.orgRole["acct-78"] = "member"
	if err := g.st.LinkInstallation(context.Background(), uid, store.PersonalWorkspaceID(uid), store.GithubInstallation{
		InstallationID: 78, AccountLogin: "old-name", AccountType: "Organization", LinkedByGithubUserID: 1, LinkedByLogin: "first"}); err != nil {
		t.Fatal(err)
	}
	g.gh.suspend[78] = true
	st := g.linkAll(tok)
	if !slices.Equal(st.Linked, []int64{78}) || st.Installations[0].AccountLogin != "acct-78" || st.Installations[0].LinkedByLogin != "first" || !st.Installations[0].Suspended {
		t.Fatalf("status %+v", st)
	}
	if slices.ContainsFunc(g.gh.called(), func(c string) bool { return strings.Contains(c, "memberships") }) {
		t.Error("GitHub was asked about the organisation")
	}
	expectStatus(t, g.do("DELETE", "/github/installations/78", tok, nil), 204)
	expectStatus(t, g.connect(tok, g.state(tok), 78), 403)
}

// The ticket is checked again when it is used, and an open stream ends when
// its user loses access.
func TestStreamEndsWithTheMembership(t *testing.T) {
	sf := newStreamFixture(t, func(d *Deps) { d.Stream.Recheck = 20 * time.Millisecond })
	ctx := context.Background()
	u, err := sf.hs.st.CreateUser(ctx, "viewer@x.co", "h", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws := store.PersonalWorkspaceID(sf.user)
	join := func() {
		if _, err := pool.Exec(ctx, `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,'viewer')`, ws, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	remove := func() {
		if err := sf.hs.st.RemoveMember(ctx, ws, sf.user, u.ID, store.RoleAdmin); err != nil {
			t.Fatal(err)
		}
	}
	ticket := func() string {
		rec := sf.hs.do("POST", "/logs/deployments/"+sf.dep.ID+"/stream-ticket", sf.hs.token(u.ID), nil)
		expectStatus(t, rec, 200)
		return decode[map[string]string](t, rec)["ticket"]
	}
	join()
	unused := ticket()
	remove()
	if code, body := sf.get(t, sf.dep.ID, unused); code != 401 && code != 404 || strings.Contains(body, "event:") {
		t.Errorf("ticket of a removed member: %d %q", code, body)
	}
	join()
	resp, _ := sf.open(t, ticket())
	rd := &sseReader{t: t, rd: bufio.NewReader(resp.Body)}
	if fr := rd.next(); fr.event != "history" {
		t.Fatal(fr)
	}
	time.Sleep(100 * time.Millisecond) // several checks that pass
	remove()
	if fr := rd.next(); fr.event != "end" || !strings.Contains(fr.data, "access_removed") {
		t.Fatalf("after the removal: %+v", fr)
	}
	waitFor(t, "the subscription's release", func() bool { return sf.hs.live.active.Load() == 0 })
}

// An open stream of somebody with one grant ends with the grant.
func TestStreamEndsWithTheGrant(t *testing.T) {
	sf := newStreamFixture(t, func(d *Deps) { d.Stream.Recheck = 20 * time.Millisecond })
	ctx := context.Background()
	u, err := sf.hs.st.CreateUser(ctx, "guest@x.co", "h", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws, tok, owner := store.PersonalWorkspaceID(sf.user), sf.hs.token(u.ID), sf.hs.token(sf.user)
	if _, err := pool.Exec(ctx, `INSERT INTO "WorkspaceMember" ("workspaceId","userId","role") VALUES ($1,$2,'guest')`, ws, u.ID); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, sf.hs.do("POST", "/logs/deployments/"+sf.dep.ID+"/stream-ticket", tok, nil), 404)
	grants := "/workspaces/" + ws + "/members/" + u.ID + "/grants"
	rec := sf.hs.do("PUT", grants, owner, obj{"target": obj{"type": "deployment", "id": sf.dep.ID}, "role": "viewer"})
	expectStatus(t, rec, 200)
	id, _ := decode[map[string]any](t, rec)["id"].(string)
	ticket := decode[map[string]string](t, sf.hs.do("POST", "/logs/deployments/"+sf.dep.ID+"/stream-ticket", tok, nil))["ticket"]
	unused := decode[map[string]string](t, sf.hs.do("POST", "/logs/deployments/"+sf.dep.ID+"/stream-ticket", tok, nil))["ticket"]
	resp, _ := sf.open(t, ticket)
	rd := &sseReader{t: t, rd: bufio.NewReader(resp.Body)}
	if fr := rd.next(); fr.event != "history" {
		t.Fatal(fr)
	}
	expectStatus(t, sf.hs.do("DELETE", grants+"/"+id, owner, nil), 204)
	if fr := rd.next(); fr.event != "end" || !strings.Contains(fr.data, "access_removed") {
		t.Fatalf("after the removal: %+v", fr)
	}
	if code, body := sf.get(t, sf.dep.ID, unused); code != 401 || strings.Contains(body, "event:") {
		t.Errorf("a ticket from before: %d %q", code, body)
	}
}

// A missing user is no member of anything: their valid token opens nothing.
func TestTokenOfADeletedUser(t *testing.T) {
	h := newRoleHarness(t)
	tok := h.token("gone")
	for _, c := range [][2]string{{"POST", "/projects"}, {"POST", "/workspaces"}, {"GET", "/github/status"}} {
		rec := h.send(c[0], c[1], tok, obj{"name": "name"})
		expectError(t, rec, 401, "unauthorized")
	}
	if _, err := h.st.ListWorkspaces(context.Background(), "gone"); err != nil || errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}
