package cloud

import (
	"context"
	"errors"
	"testing"
)

// A rotation leaves its session only when the CLI names another model than
// the one on file: a CLI that can't say, a full id and the account's
// default all carry it on, and a session with nothing on file doesn't.
func TestFamilyMovedOnlyWhenTheCLINamesAnotherModel(t *testing.T) {
	for _, test := range []struct {
		name, model, createdOn, now string
		err                         error
		want                        bool
	}{
		{name: "the same model", model: "opus", createdOn: "claude-opus-5-5", now: "claude-opus-5-5"},
		{name: "a newer model", model: "opus", createdOn: "claude-opus-5-5", now: "claude-opus-5-6", want: true},
		{name: "a session from before #2018", model: "opus", now: "claude-opus-5-5", want: true},
		{name: "a CLI that can't say", model: "opus", createdOn: "claude-opus-5-5", err: errors.New("no init")},
		{name: "a full id", model: "claude-opus-5-5", now: "claude-opus-5-6"},
		{name: "the account's default", now: "claude-opus-5-6"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cloud := &Runtime{Resolve: func(context.Context, string) (string, error) { return test.now, test.err }}
			session := &cliSession{cloud: cloud, ctx: context.Background(), model: test.model, createdOn: test.createdOn}
			if got := session.familyMoved(); got != test.want {
				t.Errorf("familyMoved() = %v, want %v", got, test.want)
			}
		})
	}
	session := &cliSession{cloud: &Runtime{}, ctx: context.Background(), model: "opus"}
	if session.familyMoved() {
		t.Error("a runtime with no Resolve moved a session")
	}
}

// A start records its session without waiting for the resolution, which is
// kept once it comes, and only beside the session it was asked for.
func TestTheResolutionIsKeptBesideItsOwnSession(t *testing.T) {
	for _, test := range []struct {
		name, current, want string
	}{
		{"its own session", "session_01Synthetic", "claude-opus-5-5"},
		{"a later session", "session_02Synthetic", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			cloud := &Runtime{Dir: t.TempDir(), Resolve: func(context.Context, string) (string, error) { return "claude-opus-5-5", nil }}
			if err := cloud.update("loop-1", func(current *state) { current.SessionID = test.current }); err != nil {
				t.Fatal(err)
			}
			created := make(chan string, 1)
			created <- "session_01Synthetic"
			session := &cliSession{cloud: cloud, loopID: "loop-1", ctx: context.Background(), model: "opus"}
			session.keepResolved(context.Background(), created)
			current, err := cloud.load("loop-1")
			if err != nil {
				t.Fatal(err)
			}
			if current.Resolved != test.want {
				t.Errorf("the state keeps %q, want %q", current.Resolved, test.want)
			}
		})
	}
}
