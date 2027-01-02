package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lucsky/cuid"
)

var (
	// ErrLastOwner: the change would leave the workspace without an owner.
	ErrLastOwner = errors.New("last owner")
	// ErrPersonalWorkspace: a personal workspace is never deleted, and its user
	// stays its owner.
	ErrPersonalWorkspace = errors.New("personal workspace")
	// ErrWorkspaceNotEmpty: the workspace still holds a project.
	ErrWorkspaceNotEmpty = errors.New("workspace not empty")
	// ErrMemberNotFound: the user to change is not a member.
	ErrMemberNotFound = errors.New("member not found")
	// ErrAlreadyMember: the invited user is a member already.
	ErrAlreadyMember = errors.New("already a member")
	// ErrInviteLimit: the workspace has MaxOpenInvites open invites.
	ErrInviteLimit = errors.New("too many open invites")
	// ErrInviteOtherEmail: the invite is for another email address.
	ErrInviteOtherEmail = errors.New("invite for another email")
)

// InviteRateError: the user made MaxInvitesPerHour invites within the hour.
type InviteRateError struct{ RetryAfter time.Duration }

func (e *InviteRateError) Error() string { return "too many invites" }

const (
	InviteTTL         = 7 * 24 * time.Hour
	MaxOpenInvites    = 20
	MaxInvitesPerHour = 20
)

// Workspace is a workspace as one of its members sees it.
type Workspace struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Personal    bool      `json:"personal"`
	Role        Role      `json:"role"`
	MemberCount int       `json:"memberCount,omitzero"` // these two are not read for a guest
	CreatedAt   Timestamp `json:"createdAt,omitzero"`
}

type WorkspaceMember struct {
	UserID   string    `json:"userId"`
	Email    string    `json:"email"`
	Name     *string   `json:"name"`
	Role     Role      `json:"role"`
	JoinedAt Timestamp `json:"joinedAt"`
}

// WorkspaceInvite never holds the token or its hash.
type WorkspaceInvite struct {
	ID             string    `json:"id"`
	Email          string    `json:"email"`
	Role           Role      `json:"role"`
	InvitedByEmail string    `json:"invitedByEmail"`
	CreatedAt      Timestamp `json:"createdAt"`
	ExpiresAt      Timestamp `json:"expiresAt"`
	Grants         []Grant   `json:"grants"` // without the targets that are gone
}

// InvitePreview is what the invited user sees before accepting.
type InvitePreview struct {
	WorkspaceName  string    `json:"workspaceName"`
	Role           Role      `json:"role"`
	InvitedByEmail string    `json:"invitedByEmail"`
	InvitedByName  *string   `json:"invitedByName"`
	ExpiresAt      Timestamp `json:"expiresAt"`
	Grants         []Grant   `json:"grants"`
}

const (
	workspaceCols = `w."id", w."name", w."personal", m."role",
		CASE WHEN m."role" = 'guest' THEN 0 ELSE (SELECT count(*)::int FROM "WorkspaceMember" c WHERE c."workspaceId" = w."id") END,
		CASE WHEN m."role" <> 'guest' THEN w."createdAt" END`
	// openInvite matches an invite i that can still be accepted.
	openInvite = `i."acceptedAt" IS NULL AND i."revokedAt" IS NULL AND i."expiresAt" > now()`
)

var workspaceFrom = ` FROM "Workspace" w ` + joinMember(`w."id"`, "$1") + ` `

func scanWorkspace(row pgx.Row) (Workspace, error) {
	var w Workspace
	var created *time.Time
	err := row.Scan(&w.ID, &w.Name, &w.Personal, &w.Role, &w.MemberCount, &created)
	if created != nil {
		w.CreatedAt.Time = *created
	}
	return w, noRows(err)
}

// ListWorkspaces returns the user's workspaces, the personal one first.
func (s *Store) ListWorkspaces(ctx context.Context, userID string) ([]Workspace, error) {
	rows, err := s.db.Query(ctx, `SELECT `+workspaceCols+workspaceFrom+`
		ORDER BY w."id" <> $2, w."createdAt", w."id"`, userID, PersonalWorkspaceID(userID))
	return collect(rows, err, scanWorkspace)
}

// WorkspaceFor returns a workspace the user is a member of. ErrNotFound for a
// stranger, ErrRoleForbidden for a role below minRole.
func (s *Store) WorkspaceFor(ctx context.Context, id, userID string, minRole Role) (Workspace, error) {
	w, err := scanWorkspace(s.db.QueryRow(ctx, `SELECT `+workspaceCols+workspaceFrom+`WHERE w."id" = $2`, userID, id))
	if err != nil {
		return Workspace{}, err
	}
	if err := allow(&w.Role, minRole); err != nil {
		return Workspace{}, err
	}
	return w, nil
}

// CreateWorkspace makes a workspace owned by the user, in one statement.
func (s *Store) CreateWorkspace(ctx context.Context, userID, name string) (Workspace, error) {
	id := cuid.New()
	_, err := s.db.Exec(ctx,
		`WITH w AS (INSERT INTO "Workspace" ("id", "name") VALUES ($1, $2) RETURNING "id")
		 INSERT INTO "WorkspaceMember" ("workspaceId", "userId", "role") SELECT "id", $3, 'owner' FROM w`, id, name, userID)
	if isForeignKeyViolation(err) {
		return Workspace{}, ErrNoSuchUser
	}
	if err != nil {
		return Workspace{}, err
	}
	return s.WorkspaceFor(ctx, id, userID, RoleOwner)
}

// inWorkspace runs fn in a transaction that holds the workspace's lock, after
// checking the user's role under it.
func (s *Store) inWorkspace(ctx context.Context, id, userID string, minRole Role, fn func(tx *Store, w Workspace) error) error {
	return s.InTxRetry(ctx, func(tx *Store) error {
		w, err := tx.LockWorkspace(ctx, id, userID, minRole)
		if err != nil {
			return err
		}
		return fn(tx, w)
	})
}

func (s *Store) RenameWorkspace(ctx context.Context, id, userID, name string, minRole Role) (Workspace, error) {
	var out Workspace
	err := s.inWorkspace(ctx, id, userID, minRole, func(tx *Store, w Workspace) error {
		out = w
		out.Name = name
		_, err := tx.db.Exec(ctx, `UPDATE "Workspace" SET "name" = $2 WHERE "id" = $1`, id, name)
		return err
	})
	return out, err
}

// DeleteWorkspace deletes an empty, shared workspace with its members, invites
// and GitHub links. A project that is being created holds the workspace's row,
// so this waits for it and then finds it; one that comes later finds no
// workspace.
func (s *Store) DeleteWorkspace(ctx context.Context, id, userID string, minRole Role) error {
	return s.inWorkspace(ctx, id, userID, minRole, func(tx *Store, w Workspace) error {
		if w.Personal {
			return ErrPersonalWorkspace
		}
		var used bool
		if err := tx.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "Project" WHERE "workspaceId" = $1)`, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return ErrWorkspaceNotEmpty
		}
		_, err := tx.db.Exec(ctx, `DELETE FROM "Workspace" WHERE "id" = $1`, id)
		return err
	})
}

const memberSelect = `SELECT u."id", u."email", u."name", m."role", m."createdAt"
	FROM "WorkspaceMember" m JOIN "User" u ON u."id" = m."userId" WHERE m."workspaceId" = $1 `

func scanMember(row pgx.Row) (WorkspaceMember, error) {
	var m WorkspaceMember
	err := row.Scan(&m.UserID, &m.Email, &m.Name, &m.Role, &m.JoinedAt.Time)
	return m, noRows(err)
}

// ListMembers lists a workspace's members, oldest first. The caller checks
// access.
func (s *Store) ListMembers(ctx context.Context, workspaceID string) ([]WorkspaceMember, error) {
	rows, err := s.db.Query(ctx, memberSelect+`ORDER BY m."createdAt", u."id"`, workspaceID)
	return collect(rows, err, scanMember)
}

// lockedMember reads a member to be changed by an actor of role actor, with
// the workspace locked. It refuses what no role may do: only an owner touches
// an owner, the user of a personal workspace stays its owner, and the last
// owner stays.
func (s *Store) lockedMember(ctx context.Context, w Workspace, targetID string) (WorkspaceMember, error) {
	t, err := scanMember(s.db.QueryRow(ctx, memberSelect+`AND m."userId" = $2`, w.ID, targetID))
	if errors.Is(err, ErrNotFound) {
		return t, ErrMemberNotFound
	}
	if err != nil || t.Role != RoleOwner {
		return t, err
	}
	if w.Role != RoleOwner {
		return t, ErrRoleForbidden
	}
	if w.Personal && w.ID == PersonalWorkspaceID(targetID) {
		return t, ErrPersonalWorkspace
	}
	var others bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "WorkspaceMember"
		WHERE "workspaceId" = $1 AND "role" = 'owner' AND "userId" <> $2)`, w.ID, targetID).Scan(&others); err != nil {
		return t, err
	}
	if !others {
		return t, ErrLastOwner
	}
	return t, nil
}

// SetMemberRole changes the target's role and returns them with the role they
// had. Only an owner makes or changes an owner. Who can no longer invite loses
// the invites they made, and a guest, who can no longer manage it, their own
// GitHub account as in RemoveMember.
func (s *Store) SetMemberRole(ctx context.Context, workspaceID, actorID, targetID string, role, minRole Role) (m WorkspaceMember, was Role, err error) {
	if !role.Valid() {
		return m, "", errors.New("set member role: invalid role")
	}
	err = s.inWorkspace(ctx, workspaceID, actorID, minRole, func(tx *Store, w Workspace) error {
		if role == RoleOwner && w.Role != RoleOwner {
			return ErrRoleForbidden
		}
		var err error
		m, err = scanMember(tx.db.QueryRow(ctx, memberSelect+`AND m."userId" = $2`, workspaceID, targetID))
		if err == nil && m.Role == role {
			was = role // nothing changes, which the last owner may do too
			return nil
		}
		if m, err = tx.lockedMember(ctx, w, targetID); err != nil {
			return err
		}
		was, m.Role = m.Role, role
		if _, err := tx.db.Exec(ctx, `UPDATE "WorkspaceMember" SET "role" = $3 WHERE "workspaceId" = $1 AND "userId" = $2`,
			workspaceID, targetID, role); err != nil {
			return err
		}
		if role.AtLeast(RoleAdmin) {
			return nil
		}
		if role == RoleGuest {
			if err := tx.unlinkPersonalInstallations(ctx, workspaceID, targetID); err != nil {
				return err
			}
		}
		return tx.revokeInvitesOf(ctx, workspaceID, targetID)
	})
	if err != nil {
		return WorkspaceMember{}, "", err
	}
	return m, was, nil
}

// RemoveMember removes the target, who may be the actor (leaving), and revokes
// the open invites they made: an invite must not outlive its maker's access.
// Their own GitHub account goes with them: they could not disconnect it any
// more. An organisation's stays.
func (s *Store) RemoveMember(ctx context.Context, workspaceID, actorID, targetID string, minRole Role) error {
	return s.inWorkspace(ctx, workspaceID, actorID, minRole, func(tx *Store, w Workspace) error {
		t, err := tx.lockedMember(ctx, w, targetID)
		if err != nil {
			return err
		}
		if _, err := tx.db.Exec(ctx, `DELETE FROM "WorkspaceMember" WHERE "workspaceId" = $1 AND "userId" = $2`, workspaceID, targetID); err != nil {
			return err
		}
		// Nor may one that is still open for them bring them back.
		if _, err := tx.db.Exec(ctx, `UPDATE "WorkspaceInvite" SET "revokedAt" = now()
			WHERE "workspaceId" = $1 AND "email" = $2 AND "acceptedAt" IS NULL AND "revokedAt" IS NULL`, workspaceID, InviteEmail(t.Email)); err != nil {
			return err
		}
		if err := tx.unlinkPersonalInstallations(ctx, workspaceID, targetID); err != nil {
			return err
		}
		return tx.revokeInvitesOf(ctx, workspaceID, targetID)
	})
}

func (s *Store) revokeInvitesOf(ctx context.Context, workspaceID, userID string) error {
	_, err := s.db.Exec(ctx, `UPDATE "WorkspaceInvite" SET "revokedAt" = now()
		WHERE "workspaceId" = $1 AND "invitedByUserId" = $2 AND "acceptedAt" IS NULL AND "revokedAt" IS NULL`, workspaceID, userID)
	return err
}

// InviteEmail is how an email is stored in an invite and compared with a
// user's. Only ASCII letters are folded: Unicode folding would make different
// mailboxes equal (the Kelvin sign and k).
func InviteEmail(email string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r - 'A' + 'a'
		}
		return r
	}, email)
}

// CreateInvite stores an invite for the SHA-256 hash of its token and revokes
// an older open one for the same address. An owner is never invited. The
// grants, at most MaxInviteGrants on different targets, are made when it is
// accepted; ErrTargetNotFound: one names nothing of this workspace.
func (s *Store) CreateInvite(ctx context.Context, workspaceID, actorID, email string, role Role, tokenHash string, minRole Role, grants ...NewGrant) (WorkspaceInvite, error) {
	if !role.Valid() || role == RoleOwner {
		return WorkspaceInvite{}, errors.New("create invite: invalid role")
	}
	email = InviteEmail(email)
	var out WorkspaceInvite
	err := s.inWorkspace(ctx, workspaceID, actorID, minRole, func(tx *Store, _ Workspace) error {
		members, err := tx.ListMembers(ctx, workspaceID)
		if err != nil {
			return err
		}
		for _, m := range members {
			if InviteEmail(m.Email) == email {
				return ErrAlreadyMember
			}
		}
		stored, err := tx.checkInviteGrants(ctx, workspaceID, grants)
		if err != nil {
			return err
		}
		// The hour counts over all workspaces, so the user's row is locked too.
		if _, err := tx.db.Exec(ctx, `SELECT 1 FROM "User" WHERE "id" = $1 FOR NO KEY UPDATE`, actorID); err != nil {
			return err
		}
		var made int
		var wait float64
		if err := tx.db.QueryRow(ctx,
			`SELECT count(*)::int, COALESCE(EXTRACT(EPOCH FROM min("createdAt") + interval '1 hour' - now()), 0)::float8
			 FROM "WorkspaceInvite" WHERE "invitedByUserId" = $1 AND "createdAt" > now() - interval '1 hour'`, actorID).Scan(&made, &wait); err != nil {
			return err
		}
		if made >= MaxInvitesPerHour {
			return &InviteRateError{RetryAfter: time.Duration(wait * float64(time.Second))}
		}
		if _, err := tx.db.Exec(ctx, `UPDATE "WorkspaceInvite" SET "revokedAt" = now()
			WHERE "workspaceId" = $1 AND "email" = $2 AND "acceptedAt" IS NULL AND "revokedAt" IS NULL`, workspaceID, email); err != nil {
			return err
		}
		var open int
		if err := tx.db.QueryRow(ctx, `SELECT count(*)::int FROM "WorkspaceInvite" i WHERE i."workspaceId" = $1 AND `+openInvite, workspaceID).Scan(&open); err != nil {
			return err
		}
		if open >= MaxOpenInvites {
			return ErrInviteLimit
		}
		out, err = scanInvite(tx.db.QueryRow(ctx,
			`WITH i AS (INSERT INTO "WorkspaceInvite" ("id", "workspaceId", "email", "role", "tokenHash", "invitedByUserId", "expiresAt", "grants")
			   VALUES ($1, $2, $3, $4, $5, $6, now() + $7::bigint * interval '1 millisecond', $8) RETURNING *)
			 SELECT `+inviteCols+` FROM i JOIN "User" u ON u."id" = i."invitedByUserId"`,
			cuid.New(), workspaceID, email, role, tokenHash, actorID, InviteTTL.Milliseconds(), stored))
		if err != nil {
			return err
		}
		of, err := tx.inviteGrants(ctx, out.ID)
		out.Grants = of[out.ID]
		return err
	})
	return out, err
}

const inviteCols = `i."id", i."email", i."role", u."email", i."createdAt", i."expiresAt"`

func scanInvite(row pgx.Row) (WorkspaceInvite, error) {
	var i WorkspaceInvite
	err := row.Scan(&i.ID, &i.Email, &i.Role, &i.InvitedByEmail, &i.CreatedAt.Time, &i.ExpiresAt.Time)
	return i, noRows(err)
}

// ListInvites lists the invites that can still be accepted, newest first. The
// caller checks access.
func (s *Store) ListInvites(ctx context.Context, workspaceID string) ([]WorkspaceInvite, error) {
	rows, err := s.db.Query(ctx, `SELECT `+inviteCols+` FROM "WorkspaceInvite" i JOIN "User" u ON u."id" = i."invitedByUserId"
		WHERE i."workspaceId" = $1 AND `+openInvite+` ORDER BY i."createdAt" DESC, i."id" DESC`, workspaceID)
	list, err := collect(rows, err, scanInvite)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, v := range list {
		ids[i] = v.ID
	}
	grants, err := s.inviteGrants(ctx, ids...)
	for i := range list {
		list[i].Grants = grants[list[i].ID]
	}
	return list, err
}

// ErrInviteNotFound: no open invite of this id or token.
var ErrInviteNotFound = errors.New("invite not found")

// RevokeInvite revokes an open invite of this workspace; another workspace's
// is ErrInviteNotFound.
func (s *Store) RevokeInvite(ctx context.Context, workspaceID, actorID, inviteID string, minRole Role) error {
	return s.inWorkspace(ctx, workspaceID, actorID, minRole, func(tx *Store, _ Workspace) error {
		tag, err := tx.db.Exec(ctx, `UPDATE "WorkspaceInvite" SET "revokedAt" = now()
			WHERE "id" = $1 AND "workspaceId" = $2 AND "acceptedAt" IS NULL AND "revokedAt" IS NULL`, inviteID, workspaceID)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrInviteNotFound
		}
		return err
	})
}

// invite is an open invite as its token's holder finds it.
type invite struct {
	id, workspaceID string
	InvitePreview
}

// inviteByToken finds an open invite for the user. ErrInviteNotFound covers
// an unknown, used, revoked and expired token alike.
func (s *Store) inviteByToken(ctx context.Context, userID, tokenHash string) (invite, error) {
	var v invite
	var email, own string
	err := s.db.QueryRow(ctx,
		`SELECT i."id", i."workspaceId", w."name", i."role", b."email", b."name", i."expiresAt", i."email", me."email"
		 FROM "WorkspaceInvite" i JOIN "Workspace" w ON w."id" = i."workspaceId"
		 JOIN "User" b ON b."id" = i."invitedByUserId" JOIN "User" me ON me."id" = $1
		 WHERE i."tokenHash" = $2 AND `+openInvite, userID, tokenHash).
		Scan(&v.id, &v.workspaceID, &v.WorkspaceName, &v.Role, &v.InvitedByEmail, &v.InvitedByName, &v.ExpiresAt.Time, &email, &own)
	if errors.Is(err, pgx.ErrNoRows) {
		return invite{}, ErrInviteNotFound
	}
	if err != nil {
		return invite{}, err
	}
	if InviteEmail(own) != email {
		return invite{}, ErrInviteOtherEmail
	}
	return v, nil
}

// PreviewInvite shows an open invite to the user it is for.
func (s *Store) PreviewInvite(ctx context.Context, userID, tokenHash string) (InvitePreview, error) {
	v, err := s.inviteByToken(ctx, userID, tokenHash)
	if err != nil {
		return InvitePreview{}, err
	}
	grants, err := s.inviteGrants(ctx, v.id)
	v.Grants = grants[v.id]
	return v.InvitePreview, err
}

// AcceptInvite makes the user a member with the invite's role and grants and
// uses the invite up. It returns the grants it made: one whose target is gone
// by then is left out. An existing member keeps their role and the invite stays open
// (ErrAlreadyMember).
func (s *Store) AcceptInvite(ctx context.Context, userID, tokenHash string) (Workspace, []Grant, error) {
	var out Workspace
	var made []Grant
	err := s.InTxRetry(ctx, func(tx *Store) error {
		v, err := tx.inviteByToken(ctx, userID, tokenHash)
		if err != nil {
			return err
		}
		// Locked before the invite is used: a removal or a deletion that
		// revokes it holds the same lock.
		if _, err := tx.db.Exec(ctx, `SELECT 1 FROM "Workspace" WHERE "id" = $1 FOR UPDATE`, v.workspaceID); err != nil {
			return err
		}
		var role Role
		var invitedBy string
		var stored []byte
		err = tx.db.QueryRow(ctx, `UPDATE "WorkspaceInvite" i SET "acceptedAt" = now()
			WHERE i."id" = $1 AND `+openInvite+` RETURNING i."role", i."invitedByUserId", i."grants"`, v.id).Scan(&role, &invitedBy, &stored)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInviteNotFound
		}
		if err != nil {
			return err
		}
		tag, err := tx.db.Exec(ctx, `INSERT INTO "WorkspaceMember" ("workspaceId", "userId", "role") VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, v.workspaceID, userID, role)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrAlreadyMember // rolls the invite back
		}
		var grants []NewGrant
		if err := json.Unmarshal(stored, &grants); err != nil {
			return err
		}
		made = nil
		for _, in := range grants {
			g, _, err := tx.putGrant(ctx, v.workspaceID, userID, invitedBy, in)
			if errors.Is(err, ErrTargetNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			made = append(made, g)
		}
		out, err = tx.WorkspaceFor(ctx, v.workspaceID, userID, RoleGuest)
		return err
	})
	return out, made, err
}
