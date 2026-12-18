package route

import (
	"testing"
	"time"
)

// The storm guard counts answers toward its limit and every delivery
// toward its hard cap (ADR-0025, #1971): a loop handing out work is held
// only by the hard cap, one answering a loop by the limit too, and the
// hard cap holds whatever the turn answered.
func TestTheStormGuardCountsAnswersAndEveryDelivery(t *testing.T) {
	now := time.Now()
	router := New(nil, nil, nil, nil)
	for i := range stormLimit {
		if limit := router.stormAllow("lead", "crew", true, now); limit != "" {
			t.Fatalf("answer %d refused by %s, within the limit", i+1, limit)
		}
	}
	if limit := router.stormAllow("lead", "crew", true, now); limit != stormByAnswers {
		t.Fatalf("an answer past the limit: refused by %q, want %q", limit, stormByAnswers)
	}
	// handing out work is not an answer: it goes on to the hard cap, the
	// answers counted toward it
	for i := stormLimit; i < stormHardCap; i++ {
		if limit := router.stormAllow("lead", "crew", false, now); limit != "" {
			t.Fatalf("delivery %d refused by %s, within the hard cap", i+1, limit)
		}
	}
	for _, answering := range []bool{false, true} {
		if limit := router.stormAllow("lead", "crew", answering, now); limit != stormByHardCap {
			t.Errorf("a delivery past the hard cap, answering %v: refused by %q, want %q", answering, limit, stormByHardCap)
		}
	}
	// the other direction, and the hour after, are not this pair's hour
	if limit := router.stormAllow("crew", "lead", true, now); limit != "" {
		t.Errorf("the other direction refused by %s", limit)
	}
	if limit := router.stormAllow("lead", "crew", true, now.Add(stormWindow+time.Second)); limit != "" {
		t.Errorf("a delivery an hour on refused by %s", limit)
	}
}
