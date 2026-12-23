package cloud

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// A model family, such as opus, is a name the CLI resolves to a model id
// as it creates a session, and the session keeps that id (#1281). A newer
// CLI can resolve the same name to a newer model, so the runtime keeps
// what the family resolved to beside each session, and a rotation asks
// again: a family that has moved gets a session of its own rather than a
// /clear (#2018).

// resolveWithin bounds one resolution: the CLI names the model within a
// couple of seconds, and nothing it does needs an answer from the API.
const resolveWithin = 15 * time.Second

// modelIDPrefix starts every full Claude model id, which resolves to
// itself.
const modelIDPrefix = "claude-"

// resolvedNow is the model id the hub's CLI resolves the loop's model to
// now, "" for a model that can't move, a full id or the account's default,
// and when the CLI can't say.
func (session *cliSession) resolvedNow(ctx context.Context) string {
	if session.cloud.Resolve == nil || session.model == "" || strings.HasPrefix(session.model, modelIDPrefix) {
		return ""
	}
	bounded, cancel := context.WithTimeout(ctx, resolveWithin)
	defer cancel()
	resolved, err := session.cloud.Resolve(bounded, session.model)
	if err != nil {
		// a caller that gave up has its own cause to log
		if ctx.Err() == nil {
			slog.Default().Warn("cloud: the CLI didn't say what the loop's model resolves to", "loop", session.loopID, "model", session.model, "err", err)
		}
		return ""
	}
	return resolved
}

// keepResolved asks what the loop's model resolves to as a session is
// created, and keeps the answer beside the session once created names it.
// The start waits on neither, so a slow CLI holds up no turn and leaves no
// session unrecorded. ctx ends it when the start fails.
func (session *cliSession) keepResolved(ctx context.Context, created <-chan string) {
	resolved := session.resolvedNow(ctx)
	if resolved == "" {
		return
	}
	select {
	case <-ctx.Done():
	case sessionID := <-created:
		if err := session.cloud.update(session.loopID, func(current *state) {
			if current.SessionID == sessionID {
				current.Resolved = resolved
			}
		}); err != nil {
			slog.Default().Warn("cloud: what the loop's model resolves to wasn't kept", "loop", session.loopID, "session", sessionID, "err", err)
		}
	}
}

// familyMoved says whether a rotation must leave the loop's session for
// its model's sake: the model resolves to another id now than when the
// session was created, or the hub holds no id for the session, so what it
// runs on isn't known. It holds none for a session created before #2018,
// and for one whose own resolution failed or was cut short. A CLI that
// can't say what the model resolves to now moves nothing.
func (session *cliSession) familyMoved() bool {
	now := session.resolvedNow(session.ctx)
	if now == "" || now == session.createdOn {
		return false
	}
	why := "its model resolves to another id than its session was created on"
	if session.createdOn == "" {
		why = "the hub has no record of the model id its session was created on"
	}
	slog.Default().Info("cloud: a rotation starts a session of its own", "loop", session.loopID, "why", why,
		"model", session.model, "created_on", session.createdOn, "now", now)
	return true
}
