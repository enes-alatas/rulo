//go:build integration

package itest

import (
	"strings"
	"testing"
	"time"
)

// stormLimit mirrors internal/route's cap on answers, the deliveries a turn
// that a loop's message woke sends, per ordered loop pair per hour. The test states it rather than importing it: the number is a
// promise to the operator ("a relay cannot run away"), and a row that read
// the constant would keep passing if the constant changed by accident.
const stormLimit = 12

// stormHardCap mirrors internal/route's cap on every delivery per ordered
// loop pair per hour, answer or not, for the same reason (ADR-0025, #1971).
const stormHardCap = 60

// TestStormGuardHaltsALoopRelay, ported from scripts/e2e/m4.sh (#3): two
// loops that answer each other by sending to the group will relay forever —
// each delivery wakes the other, whose turn sends again. The storm guard is
// the only thing that stops it, and this pins where it stops: twelve
// answers per direction, the rest dropped and recorded as events an
// operator can see. Alpha's first send comes from the turn the tester's
// post woke, which answers no loop, so it is not counted (ADR-0025, #1971):
// beta is given one more than the cap, and beta's answers are the ones that
// run out first.
func TestStormGuardHaltsALoopRelay(t *testing.T) {
	t.Parallel()
	operator := user{ID: 9191, First: "Operator", Username: "operator"}
	// line 1 absorbs each loop's creation tick; line 2 is the relay, and it
	// repeats for every turn after
	alpha := workspaceWithScript(t, "!ctx 0\n"+`!send {"destination":"channel:fleet","text":"@beta relay"}`+"\n")
	beta := workspaceWithScript(t, "!ctx 0\n"+`!send {"destination":"channel:fleet","text":"@alpha relay"}`+"\n")
	srv, _ := startTelegramFleet(t, operator,
		map[string]any{"workspace_path": alpha},
		map[string]any{"workspace_path": beta})

	srv.mustJSON("POST", "/api/channels/fleet/messages",
		map[string]any{"author": "tester", "text": "@alpha start the relay"}, nil)

	if !srv.hasEvent("beta", "storm_drop", 60*time.Second) {
		t.Fatalf("the relay was never halted; beta sent %d times",
			len(srv.activityWith("@alpha relay")))
	}

	// the relay starves itself once a direction is capped: a loop that is
	// no longer delivered to has nothing to answer
	deadline := time.Now().Add(30 * time.Second)
	last := -1
	for {
		now := len(srv.activityWith("@beta relay")) + len(srv.activityWith("@alpha relay"))
		if now == last {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the relay never settled: %d loop messages and counting", now)
		}
		last = now
		time.Sleep(2 * time.Second)
	}

	// Counted where the delivery lands: the envelopes each loop was
	// actually given.
	given := func(to string) int {
		count := 0
		for _, e := range srv.eventsQuery(to, "limit=500") {
			if e.Type == "envelope" && strings.Contains(e.Payload, "@"+to+" relay") {
				count++
			}
		}
		return count
	}
	if got := given("beta"); got != stormLimit+1 {
		t.Fatalf("beta was given %d relay envelopes, want the first and then the cap of %d answers", got, stormLimit)
	}
	delivered := given("alpha")
	if delivered != stormLimit {
		t.Fatalf("alpha was given %d relay envelopes, want the cap of %d answers", delivered, stormLimit)
	}

	// And the messages agree with the envelopes. delivered_to used to be
	// filled from the intended targets before the guard ran, so the tail of
	// a halted relay named a loop as a recipient of messages it was never
	// given — the one record an operator reads to understand why the relay
	// stopped, contradicting the storm_drop events beside it (#143).
	sent := srv.activityWith("@alpha relay")
	alphaID := srv.loop("alpha").ID
	claimed := 0
	for _, m := range sent {
		for _, id := range m.DeliveredTo {
			if id == alphaID {
				claimed++
			}
		}
	}
	if claimed != delivered {
		t.Fatalf("%d messages claim alpha in delivered_to but alpha was given %d envelopes",
			claimed, delivered)
	}
	if len(sent) <= delivered {
		t.Fatalf("beta sent %d and alpha got %d: the guard dropped nothing", len(sent), delivered)
	}
}

// A ring of loops that each hand the message on (A to B to C to A) never
// looks like two loops answering each other, but every turn in it after the
// first was woken by a loop, so what it sends is an answer and each pair
// stops at the cap, as a relay does (ADR-0025, #1971: the ring case the
// trial's first draft missed).
func TestStormGuardHaltsALoopRing(t *testing.T) {
	t.Parallel()
	ring := map[string]string{"ash": "birch", "birch": "cyan", "cyan": "ash"}
	hub := startServer(t, t.TempDir())
	for _, name := range []string{"ash", "birch", "cyan"} {
		// line 1 absorbs the creation tick; line 2 hands the message on,
		// and repeats for every turn after
		script := "!ctx 0\n" + `!send {"destination":"channel:fleet","text":"@` + ring[name] + ` round"}` + "\n"
		hub.createLoop(name, map[string]any{"workspace_path": workspaceWithScript(t, script)})
	}
	for _, name := range []string{"ash", "birch", "cyan"} {
		hub.waitState(name, "asleep", 20*time.Second)
	}

	hub.mustJSON("POST", "/api/channels/fleet/messages",
		map[string]any{"author": "tester", "text": "@ash start the ring"}, nil)

	// the ring starves once every pair is capped
	deadline := time.Now().Add(60 * time.Second)
	last := -1
	for {
		now := 0
		for _, to := range ring {
			now += len(hub.activityWith("@" + to + " round"))
		}
		if now == last && now > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the ring never settled: %d loop messages and counting", now)
		}
		last = now
		time.Sleep(2 * time.Second)
	}

	// Each loop is given at most the cap of answers from the one before it,
	// and one more for ash's first send, which the tester's post woke.
	for from, to := range ring {
		given := 0
		for _, event := range hub.eventsQuery(to, "limit=500") {
			if event.Type == "envelope" && strings.Contains(event.Payload, "@"+to+" round") {
				given++
			}
		}
		want := stormLimit
		if from == "ash" {
			want++
		}
		if given != want {
			t.Errorf("%s was given %d envelopes from %s, want %d", to, given, from, want)
		}
	}
	// birch's answers to cyan run out first, ash's first send being free,
	// and the ring ends with that drop
	if !hub.hasEvent("birch", "storm_drop", 10*time.Second) {
		t.Error("birch's drop to cyan was not recorded")
	}
}
