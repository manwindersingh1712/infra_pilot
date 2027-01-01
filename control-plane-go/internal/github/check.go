package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// Check calls GET /app with the App JWT: whether GitHub accepts this server's
// App id, key and clock.
func (a *App) Check(ctx context.Context) error {
	const op = "get app"
	auth, err := a.JWT()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if _, err := a.do(ctx, call{op: op, method: http.MethodGet, path: "/app", want: http.StatusOK, token: auth, appJWT: true, out: &out}); err != nil {
		return err
	}
	if out.ID != a.ID {
		return errUnexpected(op)
	}
	return nil
}

// LogCheck is the startup self-check of both binaries (ruling T2-2): one
// Check, an ERROR when it fails. It never stops the process, GitHub may be
// down, and takes up to 10 s, so run it beside the startup. Silent when ctx
// ends first.
func (a *App) LogCheck(ctx context.Context, logger *slog.Logger) {
	err := a.Check(ctx)
	switch {
	case ctx.Err() != nil:
	case err == nil:
		logger.Info("github app authenticated", "appId", a.ID)
	// GET /app names no installation, so a 403 or 404 is about the App too.
	case errors.Is(err, ErrAppAuth), errors.Is(err, ErrAccessRevoked):
		logger.Error("github app authentication failed", "appId", a.ID, "err", err,
			"hint", "check GITHUB_APP_ID, the private key file and this server's clock")
	default:
		logger.Error("github app check failed", "appId", a.ID, "err", err)
	}
}
