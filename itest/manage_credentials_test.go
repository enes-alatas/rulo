//go:build integration

package itest

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
)

// storeCallerEvent stands for the turn that made a management call: the
// CLI stores the call's tool_use, value and all, before the hub sees the
// call (ADR-0067). It writes one event carrying value under the
// loop named caller, and returns how to read that loop's stored payloads.
func storeCallerEvent(t *testing.T, dataDir, caller, value string) func() string {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	payload, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "name": "mcp__manage__set_loop_bot", "input": map[string]any{"telegram_bot_token": value}}}}})
	if _, err := raw.Exec(`INSERT INTO events (loop_id, ts, type, payload) SELECT id, ?, 'assistant', ? FROM loops WHERE name = ?`,
		time.Now().UnixMilli(), string(payload), caller); err != nil {
		t.Fatal(err)
	}
	return func() string {
		t.Helper()
		rows, err := raw.Query(`SELECT payload FROM events WHERE loop_id = (SELECT id FROM loops WHERE name = ?)`, caller)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var all strings.Builder
		for rows.Next() {
			var payload string
			if err := rows.Scan(&payload); err != nil {
				t.Fatal(err)
			}
			all.WriteString(payload)
		}
		return all.String()
	}
}

// An operator's agent holding a credentials token gives a docker loop its
// Telegram bot, and detaches it (ADR-0067, #1914). The answer names
// the bot and never carries its token, and neither does a refusal, the
// hub's log or the change record. The calling turn stored the value before
// the hub knew it, and it is masked there once the call lands, a refused
// value included; what the hub writes for a while after the call, the
// caller's next turn here, is masked on the way in. A token without
// credentials isn't offered the tool, and a bare loop is refused.
func TestAnAgentGivesADockerLoopItsTelegramBot(t *testing.T) {
	t.Parallel()
	const (
		botToken     = "7100200300:itestAgentSetsThisBotToken"
		refusedToken = "7100200301:itestTelegramRefusesThisOne"
		bareToken    = "7100200302:itestNeverStoredOnABareLoop"
	)
	tg := startFakeTelegram(t, botToken)
	tg.refuse(refusedToken)
	dataDir := t.TempDir()
	hub := startTelegramServer(t, dataDir, tg)
	for _, name := range []string{"dock", "caller", "hostside"} {
		hub.createLoop(name, map[string]any{"fleet": false})
	}
	hub.stop()
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE loops SET runtime = 'docker' WHERE name = 'dock'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	hub = startTelegramServer(t, dataDir, tg)

	token, id := hub.mintManagementToken("", map[string]any{"name": "setup", "scopes": []string{"credentials"}})
	actor := "manage:setup#" + id
	agent := manageSession(t, hub.baseURL, token)
	if got := manageTools(t, agent); got != credentialsTools {
		t.Fatalf("a credentials token is offered %q, want %s", got, credentialsTools)
	}
	watcher, _ := hub.mintManagementToken("", map[string]any{"name": "watcher", "scopes": []string{"read", "run"}})
	if got := manageTools(t, manageSession(t, hub.baseURL, watcher)); strings.Contains(got, "set_loop_bot") {
		t.Fatalf("a read and run token is offered %q, with set_loop_bot", got)
	}

	callerEvents := storeCallerEvent(t, dataDir, "caller", botToken)
	set := manageCall(t, agent, "set_loop_bot", map[string]any{"loop": "dock", "telegram_bot_token": botToken})
	answer, _ := json.Marshal(set.StructuredContent)
	if set.IsError || strings.Contains(string(answer), botToken) || strings.Contains(resultText(set), botToken) {
		t.Fatalf("set_loop_bot answered %s (error %v), want no token in it", answer, set.IsError)
	}
	var out struct {
		Surface  string `json:"surface"`
		Attached bool   `json:"attached"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal(answer, &out)
	// The stand-in names a bot after its token, so its name reads masked
	// here; what counts is that the answer names the bot the loop holds.
	if out.Surface != "telegram" || !out.Attached || !strings.HasSuffix(out.Username, "_bot") {
		t.Fatalf("set_loop_bot answered %+v, want telegram, attached, and the bot's name", out)
	}
	if got := hub.loop("dock").TGBotUsername; got != out.Username {
		t.Fatalf("dock's bot is %q, but the answer named %q", got, out.Username)
	}
	if stored := callerEvents(); strings.Contains(stored, botToken) || !strings.Contains(stored, "<redacted:") {
		t.Fatalf("the calling turn still holds the bot token unmasked: %.200s", stored)
	}
	if changes := changesBy(hub, "dock"); len(changes) == 0 || changes[0] != actor+" edit" {
		t.Fatalf("dock's change record = %v, want %s edit first", changes, actor)
	}

	// Telegram refuses this one: the refusal doesn't quote it, and the
	// calling turn's copy is masked though the hub never stored it.
	refusedEvents := storeCallerEvent(t, dataDir, "caller", refusedToken)
	refused := manageCall(t, agent, "set_loop_bot", map[string]any{"loop": "dock", "telegram_bot_token": refusedToken})
	if !refused.IsError || strings.Contains(resultText(refused), refusedToken) {
		t.Fatalf("a refused token answered %q (error %v), want a refusal without it", resultText(refused), refused.IsError)
	}
	if stored := refusedEvents(); strings.Contains(stored, refusedToken) {
		t.Fatalf("the calling turn still holds the refused token: %.200s", stored)
	}

	// A bare loop runs as the operator's own user, so it is refused.
	bareEvents := storeCallerEvent(t, dataDir, "caller", bareToken)
	bare := manageCall(t, agent, "set_loop_bot", map[string]any{"loop": "hostside", "telegram_bot_token": bareToken})
	if !bare.IsError || !strings.Contains(resultText(bare), "bare loop") || strings.Contains(resultText(bare), bareToken) {
		t.Fatalf("a bare loop answered %q (error %v), want a refusal naming it bare, without the token", resultText(bare), bare.IsError)
	}
	if got := hub.loop("hostside").TGBotUsername; got != "" {
		t.Fatalf("the bare loop got a bot: %q", got)
	}
	if stored := bareEvents(); strings.Contains(stored, bareToken) {
		t.Fatalf("the calling turn still holds the bare loop's token: %.200s", stored)
	}

	// What the hub writes after a refusal is masked on the way in: the
	// calling turn's own row landing late, or the model restating the
	// value. Here the caller's next turn carries the refused token.
	before := len(hub.completed("caller"))
	hub.message("caller", "restating "+bareToken)
	hub.waitTurn("caller", 30*time.Second, func(turn) bool { return len(hub.completed("caller")) > before })
	if stored := bareEvents(); strings.Contains(stored, bareToken) {
		t.Fatalf("a turn after the refusal stored the refused token: %.200s", stored)
	}
	for _, turnRow := range hub.completed("caller") {
		if strings.Contains(turnRow.ResultText, bareToken) {
			t.Fatalf("a turn after the refusal kept the refused token in its result: %.200s", turnRow.ResultText)
		}
	}

	// None given detaches the loop's bot.
	detached := manageCall(t, agent, "set_loop_bot", map[string]any{"loop": "dock"})
	answer, _ = json.Marshal(detached.StructuredContent)
	out = struct {
		Surface  string `json:"surface"`
		Attached bool   `json:"attached"`
		Username string `json:"username"`
	}{}
	_ = json.Unmarshal(answer, &out)
	if detached.IsError || out.Attached || out.Surface != "" {
		t.Fatalf("detaching answered %s (error %v), want no bot", answer, detached.IsError)
	}
	if got := hub.loop("dock").TGBotUsername; got != "" {
		t.Fatalf("dock still has bot %q after the detach", got)
	}

	for _, value := range []string{botToken, refusedToken, bareToken} {
		if strings.Contains(hub.log(), value) {
			t.Fatalf("the hub's log holds %.14s…", value)
		}
	}
}
