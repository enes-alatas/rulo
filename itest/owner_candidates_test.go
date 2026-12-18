//go:build integration

package itest

import (
	"net/http"
	"strconv"
	"testing"
)

// The owner picker's list: every user, name-sorted, with whether owner_dm
// would reach them on the loop's surface, by the rule the loop's own view
// applies to its owner. It is an admin's, as naming the owner is, and it
// names no chat account (ADR-0075).
func TestOwnerCandidatesSayWhoTheLoopWouldReach(t *testing.T) {
	t.Parallel()
	tg := startFakeTelegram(t, "alpha")
	srv := startTelegramServer(t, t.TempDir(), tg)
	srv.createLoop("alpha", map[string]any{"tg_bot_token": "alpha"})

	noa := srv.signedInAs("noa", "member")
	srv.confirmLink(tg, "alpha", user{ID: 9191, First: "Noa", Username: "noa"}, noa, "noa")
	mia := srv.signedInAs("mia", "member")
	blocked := user{ID: 9192, First: "Mia", Username: "mia"}
	srv.confirmLink(tg, "alpha", blocked, mia, "mia")
	srv.mustJSON("POST", "/api/telegram/senders/"+strconv.FormatInt(blocked.ID, 10)+"/block", nil, nil)
	srv.signedInAs("zed", "member")

	var candidates []map[string]any
	srv.mustJSON("GET", "/api/loops/alpha/owner/candidates", nil, &candidates)
	want := []map[string]any{
		{"user": "admin", "reach": "no_link"},
		{"user": "mia", "reach": "blocked"},
		{"user": "noa", "reach": ""},
		{"user": "zed", "reach": "no_link"},
	}
	if len(candidates) != len(want) {
		t.Fatalf("candidates = %v, want %v", candidates, want)
	}
	for i, row := range want {
		if len(candidates[i]) != 2 || candidates[i]["user"] != row["user"] || candidates[i]["reach"] != row["reach"] {
			t.Fatalf("candidate %d = %v, want %v and nothing else", i, candidates[i], row)
		}
	}

	if resp, body := srv.asCookie("GET", "/api/loops/alpha/owner/candidates", noa, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a member listing owner candidates = %d %s, want 403", resp.StatusCode, body)
	}
}
