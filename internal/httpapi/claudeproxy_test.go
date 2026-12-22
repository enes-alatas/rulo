package httpapi

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// The Claude proxy logs a loop's refused request once a method and path,
// and no more than maxRefusalsLogged of them, so a loop that probes can't
// grow the hub's log or memory with it (#1997).
func TestTheClaudeProxyLogsARefusalOnce(t *testing.T) {
	var refusals proxyRefusals
	if !refusals.first("L1", "POST", "/v1/messages/batches") {
		t.Fatal("a first refusal is not logged")
	}
	if refusals.first("L1", "POST", "/v1/messages/batches") {
		t.Error("a repeated refusal is logged again")
	}
	if !refusals.first("L1", "GET", "/v1/messages/batches") || !refusals.first("L2", "POST", "/v1/messages/batches") {
		t.Error("another method, or another loop, is not logged")
	}
	for i := 2; i < maxRefusalsLogged; i++ {
		if !refusals.first("L1", "POST", fmt.Sprintf("/v1/probe/%d", i)) {
			t.Fatalf("refusal %d is not logged, under the cap", i)
		}
	}
	if refusals.first("L1", "POST", "/v1/probe/past-the-cap") {
		t.Error("a refusal past the cap is logged")
	}
}

// A long path or method is cut on a rune's start, so the log never holds
// half a character.
func TestCutForLogCutsOnARune(t *testing.T) {
	path := strings.Repeat("a", maxLoggedPath-1) + "é" + "tail"
	got := cutForLog(path, maxLoggedPath)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "…") || len(got) > maxLoggedPath+len("…") {
		t.Errorf("cutForLog = %q, want valid UTF-8 within %d bytes and an ellipsis", got, maxLoggedPath)
	}
	if short := "/v1/sessions"; cutForLog(short, maxLoggedPath) != short {
		t.Errorf("a short path is changed: %q", cutForLog(short, maxLoggedPath))
	}
	if got := cutForLog(strings.Repeat("X", 64<<10), maxLoggedMethod); len(got) > maxLoggedMethod+len("…") {
		t.Errorf("a 64 KiB method is logged as %d bytes, want at most %d", len(got), maxLoggedMethod)
	}
}
