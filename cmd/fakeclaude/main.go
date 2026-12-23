// fakeclaude is a stand-in for the claude CLI used by tier-2 integration
// tests (docs/adr/0009). It speaks the exact observed stream-json protocol of
// the version pinned in internal/claude/preflight.go: silence until the first
// stdin user message, then system/init followed by assistant + result events
// per turn; --resume of an unknown session exits 1 with the canonical stderr
// line; stdin EOF exits 0. FIDELITY.md records, for every behaviour below,
// how it was verified against a real claude, or that it is assumed.
//
// Session state (a file per session id) lives in $FAKECLAUDE_STATE so resume
// semantics survive process death, like the real CLI's session files.
//
// Replies are scripted by $FAKECLAUDE_SCRIPT when it is set, and otherwise by
// a ".fakeclaude" file in the working directory: line N answers the session's
// turn N, and the last line repeats. The env var is the route into a
// contained loop, whose working directory lives inside its workstation where
// a test cannot write the file.
//
// A --model containing "nosuch" is one the API does not know: every turn
// ends in the real CLI's errored result for it (api_error_status 404, the
// sentence naming the model, nothing billed) and uses up no script line;
// the session is kept, and resumes on another model. One containing
// "nosuch-slow" takes three seconds to say so: time for a test to edit the
// model while the refused turn is still running.
//
// Directives: "!crash" exits 2 mid-turn without a result; "!lost" dies
// mid-turn the way a lost session does (exit 1, canonical stderr);
// "!huge <bytes>" replies with that many bytes; "!hang <seconds>" sleeps
// first; "!toolong" returns an errored result saying the prompt did not fit
// the window, with no usage, and keeps the session; "!error" returns the
// errored result an API failure ends a turn with, and keeps the session;
// "!wedge <seconds>" ends the turn well, then closes stdout and lives on
// that long before it exits, unless the hub ends it first: its wait for
// the exit holds the loop's actor for the exit grace (#1143, #1247). A "!send" directive may write "$ref" where the reference of the message
// being answered belongs; the fake substitutes it from the envelope header.
//
// A "!bg <seconds>" prefix makes the turn leave a command running in the
// background for that long, as a Bash call with run_in_background does: a
// system/background_tasks_changed event lists it before the turn's
// result, and its exit, while stdin is open, starts a turn of the fake's
// own whose input is a task notification, with no stdin message (#1709,
// background.go). Under --replay-user-messages each stdin message comes
// back as a replayed user event, under the uuid it was written with, as
// the turn that takes it starts.
//
// "!ctx <tokens>" prefix makes the turn report that many input tokens per API
// step — how a filling context looks from outside — and composes with the
// rest of the line ("!ctx 120000 !hang 2"). A "!steps <k>" prefix makes the
// turn span k API steps, the way a tool-using turn does: one assistant event
// per step, each with that step's own usage, while the result event reports
// the turn's summed usage — so a runner that reads the result's sum as
// context occupancy sees k times the real fill. A "!usage <five-hour>
// <seven-day>" prefix makes the turn emit a rate_limit_event first, with
// those fractions of the plan's two windows used, resetting five hours and
// seven days from now: what the real CLI says when the plan's rate-limit
// headers change (#647). A "resets=<seconds>" field after the two fractions
// moves the five-hour reset that close, so a test can watch a window reset.
// "!sysprompt" replies with the system prompt the session is actually
// running with: the text passed as
// --append-system-prompt when the session was created, not what this spawn
// passed, because a resumed session keeps the prompt it started with (#162).
// "!env NAME" replies with "NAME=<value>" read from the fake's own
// environment: how a loop that echoes one of its injected credentials looks
// from outside, which is what redaction has to catch (#150).
// "!env64 NAME" is the same with the value base64-encoded: a loop disguising
// a credential the first way it would think of (#30).
// "otlp-sink <addr>", run as the whole command line, is no CLI behaviour: it
// serves a stand-in for Langfuse's OTLP endpoint at addr for the trace
// relay's tier-2 test (#1296), printing each request as a JSON line.
// "!get URL" fetches the URL with an ordinary proxy-honouring HTTP client
// and replies with "get <url>: <status>" or "get <url>: error: …": how a loop
// reaching out to a host looks from outside, which is what the egress
// allowlist has to refuse (#193).
// "!model" is claude's own model request: it POSTs to
// $ANTHROPIC_BASE_URL/v1/messages, logged in with $CLAUDE_CODE_OAUTH_TOKEN as
// the real CLI is on a claude.ai login, and replies "model: <status>" or
// "model: error: …": how a test sees a contained loop reach the model
// through the Claude proxy (ADR-0058). The fake makes no model request
// otherwise.
// "!bash <command>" is the model calling the Bash tool: the PreToolUse
// hooks from --settings run on it first, and the reply is "blocked: <the
// hook's stderr>" or "ran: <command>"; the command itself never runs. A
// disableAllHooks of true in the workspace's or the user's settings files
// turns the hooks off unless --settings pins it false (#529).
// "!echo" is the unscripted default as a directive: it replies with the text
// the turn received, which is how a test reads what Rulo prepended to the
// turn's envelopes. Without a script, every turn echoes.
// "!contains <text>" replies "contains: yes" or "contains: no" for whether
// the turn received text: how a test sees that a secret reached a loop's
// input, which an echo cannot show once redaction rewrites the stored
// reply (#30).
// "!mcp <server> <tool>" connects to the named server of --mcp-config the
// way claude would, with the URL and headers given there, calls the tool
// with no arguments, and replies "mcp <server>: <the tool's text>" or
// "mcp <server>: error: …": how a test sees a loop reach a server the hub
// brokers (#622).
// "!mcp-save <server>" copies that server's URL and headers out of
// --mcp-config into $FAKECLAUDE_STATE, and "!mcp-saved <server> <tool>"
// calls the tool with the copy instead: a loop that kept what it was once
// given, after the hub stopped giving it (#622).
// "!github-token" fetches the loop's GitHub token from the hub's token
// route, as the workstation's helper would, and replies "github token:
// <its SHA-256, short> <the token>" or "github token: error: …" (#887).
// "!sh <command>" runs the command in sh, with the env the fake was
// spawned with, and replies "sh: <its output>" (#1054): a loop's shell, as
// the Bash tool's would run it, so a test sees what git and gh get there.
// "!mcp-config-contains <text>" replies "mcp-config contains: yes" or
// "mcp-config contains: no" for whether the mcp-config claude was started
// with holds text: how a test sees that a secret is absent from a file the
// loop can read, which a reply cannot show once redaction rewrites it.
//
// A "!send {json}" prefix calls the hub's send_message MCP tool with the
// given arguments, exactly as the real CLI would mid-turn. It repeats for
// several sends and composes with a trailing reply text; with none, the
// reply reports each call's outcome ("sent …" / "send error: …"). The
// endpoint comes from --mcp-config (inline JSON or a file path, the real
// CLI's flag) or, when the runner doesn't pass one, from the
// FAKECLAUDE_MCP_CONFIG env var in the same format — read lazily at send
// time, so a test can write the file after the loop exists.
//
// A ".fakeclaude-resume-broken" file in the working directory makes every
// --resume fail the way a session that can no longer be loaded does: a
// diagnostic on stderr, exit 1, no stream-json. Fresh sessions still work —
// unless the file's contents are "all", which fails a fresh spawn the same
// way: a loop that cannot run at all, whatever session it is given.
//
// A "login-expired" file in $FAKECLAUDE_STATE is a login the API refuses, for
// every loop of the hub that shares it, as the host's login is shared: each
// turn ends the way the real CLI's did on the fleet (2.1.283, #405), with a
// stand-in assistant message carrying error "authentication_failed" and an
// errored result that bills nothing. The turn uses up no script line, and
// removing the file is logging in again. A "login-slow" file there holds
// every turn two seconds before it answers, so a test can read a login
// check while it is still running.
//
// A "usage-limited" file there is the plan's usage limit refusing every
// turn, for every loop of the hub, as a rejected rate_limit_event, an
// assistant message with error "rate_limit" and an errored result that
// bills nothing (#1649). The file holds how many seconds from now the
// limit resets, which the event carries as resetsAt, and an empty file a
// refusal that names no reset. The turn uses up no script line, and
// removing the file is the limit gone.
//
// `-p /usage` prints the table in a "usage.txt" file there, as the CLI's
// /usage does, and counts each run in "usage-reads" (#1285; usage.go).
//
// An "admitted-token" file there is the one token the API takes: a run on
// any other CLAUDE_CODE_OAUTH_TOKEN is refused as an expired login is. A
// login check, the one run with --no-session-persistence, adds a line to
// "login-checks" there, so a test can count them.
//
// The init event lists the spool MCP server whenever there is an MCP config,
// as connected; it does not dial it to find out. An "mcp-failed" file in
// $FAKECLAUDE_STATE reports it failed instead, for every loop of the hub, as
// the real CLI's init did on a loop whose workstation could not reach the
// hub (#476). The turn then runs on, as the real one did; removing the file
// is the connection coming back.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type sessionState struct {
	Turns int `json:"turns"`
	// SystemPrompt is the --append-system-prompt the session was created
	// with. A resumed session keeps it: the real CLI fixes the system prompt
	// at session creation and ignores a changed --append-system-prompt on
	// --resume, which is the behaviour #162 exists because of. Without it
	// here, a tier-2 row asserting a prompt change reaches a loop would pass
	// against a fake more forgiving than the thing it stands in for.
	SystemPrompt string `json:"system_prompt"`
	// CostUSD is the session's running total, because that is what the real
	// CLI's total_cost_usd reports under --resume: a cumulative figure, not
	// the price of the turn that just ran (#191). A fake that reported a
	// per-turn cost would let a reader of the column pass a test the real
	// thing fails.
	CostUSD float64 `json:"cost_usd"`
}

// costPerTurn is what a fake turn adds to the session total. Small enough
// that a summed column and a per-turn one are told apart by their ratio
// rather than by rounding.
const costPerTurn = 0.001

func main() {
	var sessionID, resumeID, model, systemPrompt, mcpConfig, settings string
	partials, replay := false, false

	args := os.Args[1:]
	if slices.Contains(args, "--cloud") || (len(args) > 0 && args[0] == cloudVMArg) {
		os.Exit(cloudMain(args))
	}
	if len(args) >= 2 && args[0] == "-p" && args[1] == "/usage" {
		os.Exit(usageMain())
	}
	if len(args) == 2 && args[0] == "otlp-sink" {
		os.Exit(otlpSink(args[1]))
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "login" {
		os.Exit(authLogin())
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		os.Exit(authStatus())
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "logout" {
		os.Exit(authLogout())
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--version":
			fmt.Println("2.1.355 (fakeclaude)")
			return
		case "--session-id":
			i++
			sessionID = args[i]
		case "--resume":
			i++
			resumeID = args[i]
		case "--include-partial-messages":
			partials = true
		case "--replay-user-messages":
			replay = true
		case "--model":
			i++
			model = args[i] // echoed back at init, as the real CLI resolves and reports it
		case "--append-system-prompt":
			i++
			systemPrompt = args[i] // replayed by the !sysprompt directive
		case "--mcp-config":
			i++
			mcpConfig = args[i] // inline JSON or a file path, like the real CLI
		case "--settings":
			i++
			settings = args[i] // inline JSON or a file path; its hooks run on !bash
		case "--input-format", "--output-format", "--permission-mode",
			"--effort", "--add-dir", "--disallowedTools":
			i++ // value consumed, ignored
		default:
			// -p, --verbose, unknown flags: ignored
		}
	}

	stateDir := os.Getenv("FAKECLAUDE_STATE")
	if stateDir == "" {
		stateDir = filepath.Join(os.TempDir(), "fakeclaude-state")
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "fakeclaude: state dir: %v\n", err)
		os.Exit(1)
	}

	if slices.Contains(os.Args[1:], "--no-session-persistence") {
		countLoginCheck(stateDir)
	}

	// A session the CLI can no longer load: a resume that dies before init,
	// with a diagnostic on stderr and no stream-json at all. The stderr line
	// is invented. No real signature was ever observed, and the engine
	// classifies the early exit, never the text (FIDELITY.md). A fresh
	// session still works, so a runner that rotates recovers and one that
	// retries does not.
	if marker, err := os.ReadFile(".fakeclaude-resume-broken"); err == nil {
		if resumeID != "" || strings.TrimSpace(string(marker)) == "all" {
			fmt.Fprintln(os.Stderr, "API Error: 400 prompt is too long: 251000 tokens > 200000 maximum")
			os.Exit(1)
		}
	}

	id := sessionID
	state := sessionState{SystemPrompt: systemPrompt}
	if resumeID != "" {
		id = resumeID
		data, err := os.ReadFile(filepath.Join(stateDir, resumeID+".json"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "No conversation found with session ID: %s\n", resumeID)
			os.Exit(1)
		}
		_ = json.Unmarshal(data, &state)
		// deliberately not overwritten with this spawn's systemPrompt: the
		// resumed session runs with the prompt it was created with.
	}

	script := loadScript()
	cwd, _ := os.Getwd()

	out := bufio.NewWriter(os.Stdout)
	emit := func(value any) {
		line, _ := json.Marshal(value)
		out.Write(line)
		out.WriteByte('\n')
		out.Flush()
	}

	// Turns start from the hub's messages on stdin, and from background
	// commands exiting, which start a turn of the CLI's own (#1709).
	commands := newBackgrounds(stateDir)
	go commands.readStdin(os.Stdin)

	first := true
	for in := range commands.inputs {
		text := in.text
		// the CLI's level event, then the notification a turn reads
		// (observed on 2.1.326, FIDELITY.md)
		notify := func(exited []string) {
			emit(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": commands.tasks(), "session_id": id})
			for _, task := range exited {
				emit(map[string]any{
					"type": "system", "subtype": "task_notification", "task_id": task,
					"status": "completed", "output_file": "/tmp/" + task + ".output",
					"summary": "Background command \"" + task + "\" completed (exit code 0)", "session_id": id,
				})
			}
		}
		if len(in.exited) > 0 {
			if !in.told {
				notify(in.exited)
			}
			notes := ""
			for _, task := range in.exited {
				notes += "<task-notification><task-id>" + task + "</task-id><status>completed</status></task-notification>"
			}
			text = notes + text
		}

		if first {
			first = false
			init := map[string]any{
				"type": "system", "subtype": "init",
				"session_id": id, "cwd": cwd, "model": initModel(model),
			}
			tools := []string{"Bash", "Read"}
			if mcpConfig != "" || os.Getenv("FAKECLAUDE_MCP_CONFIG") != "" {
				status := "connected"
				if _, err := os.Stat(filepath.Join(stateDir, "mcp-failed")); err == nil {
					status = "failed"
				}
				hub := hubServerName(mcpConfig)
				servers := []map[string]any{{"name": hub, "status": status, "source": "dynamic"}}
				// every other configured server is reported connected: none
				// is dialled, a test reads only which ones claude was given
				for _, name := range otherMCPServers(mcpConfig) {
					servers = append(servers, map[string]any{"name": name, "status": "connected", "source": "dynamic"})
				}
				init["mcp_servers"] = servers
				if status == "connected" {
					// a server that did not connect gave no tools
					tools = append(tools, "mcp__"+hub+"__send_message")
				}
			}
			init["tools"] = tools
			emit(init)
		}
		if replay && in.uuid != "" {
			// the hub's message, back as the turn that takes it starts
			// (assumed: FIDELITY.md)
			emit(map[string]any{
				"type": "user", "isReplay": true, "uuid": in.uuid, "session_id": id,
				"message": map[string]any{"role": "user", "content": in.message},
			})
		}

		if _, err := os.Stat(filepath.Join(stateDir, "login-slow")); err == nil {
			time.Sleep(2 * time.Second)
		}
		if loginRefused(stateDir) {
			const refusal = "Failed to authenticate: OAuth session expired and could not be refreshed"
			emit(map[string]any{
				"type": "assistant", "session_id": id,
				"error": "authentication_failed", "is_api_error_message": true,
				"message": map[string]any{
					"model": "<synthetic>", "role": "assistant",
					"content": []map[string]any{{"type": "text", "text": refusal}},
					"usage":   map[string]any{"input_tokens": 0, "output_tokens": 0},
				},
			})
			emit(map[string]any{
				"type": "result", "subtype": "success", "is_error": true,
				"terminal_reason": "api_error",
				"total_cost_usd":  state.CostUSD, "duration_ms": 5, "num_turns": state.Turns,
				"result": refusal, "session_id": id,
				"usage": map[string]any{
					"input_tokens": 0, "output_tokens": 0,
					"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
				},
			})
			persist(stateDir, id, state)
			continue
		}
		if resets, limited := usageLimited(stateDir); limited {
			// what the CLI emits when the plan's usage limit refuses a turn
			// (#1649, FIDELITY.md): a rejected rate_limit_event, a stand-in
			// assistant message with error "rate_limit", then an errored
			// result, status 429, that bills nothing
			const refusal = "You've hit your weekly limit"
			emit(map[string]any{
				"type": "rate_limit_event", "session_id": id, "uuid": fmt.Sprintf("rate-limit-refused-%d", state.Turns),
				"rate_limit_info": map[string]any{"status": "rejected", "resetsAt": resets, "rateLimitType": "seven_day"},
			})
			emit(map[string]any{
				"type": "assistant", "session_id": id,
				"error": "rate_limit", "is_api_error_message": true,
				"message": map[string]any{
					"model": "<synthetic>", "role": "assistant",
					"content": []map[string]any{{"type": "text", "text": refusal}},
					"usage":   map[string]any{"input_tokens": 0, "output_tokens": 0},
				},
			})
			emit(map[string]any{
				"type": "result", "subtype": "success", "is_error": true,
				"api_error_status": 429, "terminal_reason": "api_error",
				"total_cost_usd": state.CostUSD, "duration_ms": 5, "num_turns": state.Turns,
				"result": refusal, "session_id": id,
				"usage": map[string]any{
					"input_tokens": 0, "output_tokens": 0,
					"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
				},
			})
			persist(stateDir, id, state)
			continue
		}

		if unrecognizedModel(model) {
			if strings.Contains(model, "nosuch-slow") {
				time.Sleep(3 * time.Second)
			}
			// The API's 404 on the messages call, as the real CLI reports
			// it (verified against 2.1.282, #289): an errored result that
			// names the model and bills nothing. The session is kept, and
			// the failed turn uses up no line of the script.
			emit(map[string]any{
				"type": "result", "subtype": "success", "is_error": true,
				"api_error_status": 404, "terminal_reason": "api_error",
				"total_cost_usd": state.CostUSD, "duration_ms": 5, "num_turns": state.Turns,
				"result": "There's an issue with the selected model (" + model + "). It may not exist " +
					"or you may not have access to it. Run --model to pick a different model.",
				"session_id": id,
				"usage": map[string]any{
					"input_tokens": 0, "output_tokens": 0,
					"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
				},
			})
			persist(stateDir, id, state)
			continue
		}

		state.Turns++
		reply := "echo: " + text
		ctxTokens := 0
		steps := 1
		var planUsage []float64    // the turn's five-hour and seven-day utilization, when scripted
		wedge := 0                 // seconds to live on with stdout closed after the result, when scripted
		var fiveHourResetSec int64 // how far off the five-hour window's reset is, when scripted
		var started []int          // seconds each background command this turn starts runs for, when scripted
		if script != nil {
			line := script[min(state.Turns, len(script))-1]
			for {
				if strings.HasPrefix(line, "!ctx ") {
					numStr, rest, _ := strings.Cut(strings.TrimPrefix(line, "!ctx "), " ")
					ctxTokens, _ = strconv.Atoi(numStr)
					line = strings.TrimSpace(rest)
					continue
				}
				if strings.HasPrefix(line, "!usage ") {
					fiveHour, rest, _ := strings.Cut(strings.TrimPrefix(line, "!usage "), " ")
					sevenDay, rest, _ := strings.Cut(rest, " ")
					planUsage = nil
					for _, field := range []string{fiveHour, sevenDay} {
						value, _ := strconv.ParseFloat(field, 64)
						planUsage = append(planUsage, value)
					}
					fiveHourResetSec = 5 * 3600
					if field, after, _ := strings.Cut(rest, " "); strings.HasPrefix(field, "resets=") {
						fiveHourResetSec, _ = strconv.ParseInt(strings.TrimPrefix(field, "resets="), 10, 64)
						rest = after
					}
					line = strings.TrimSpace(rest)
					continue
				}
				if strings.HasPrefix(line, "!bg ") {
					numStr, rest, _ := strings.Cut(strings.TrimPrefix(line, "!bg "), " ")
					seconds, _ := strconv.Atoi(numStr)
					started = append(started, seconds)
					line = strings.TrimSpace(rest)
					continue
				}
				if strings.HasPrefix(line, "!steps ") {
					numStr, rest, _ := strings.Cut(strings.TrimPrefix(line, "!steps "), " ")
					if count, err := strconv.Atoi(numStr); err == nil && count > 0 {
						steps = count
					}
					line = strings.TrimSpace(rest)
					continue
				}
				break
			}
			var sent []string
			for strings.HasPrefix(line, "!send ") {
				// $ref stands for the reference the arriving envelope's
				// header carries — what a model reads there and passes
				// back as reply_to.
				rest := strings.ReplaceAll(strings.TrimPrefix(line, "!send "), "$ref", incomingRef(text))
				dec := json.NewDecoder(strings.NewReader(rest))
				var sendArgs map[string]any
				if err := dec.Decode(&sendArgs); err != nil {
					sent = append(sent, "send error: bad json: "+err.Error())
					line = ""
					break
				}
				sent = append(sent, mcpSend(mcpConfig, sendArgs))
				line = strings.TrimSpace(rest[dec.InputOffset():])
			}
			switch {
			case line == "" && len(sent) > 0:
				reply = strings.Join(sent, "\n")
			case line == "":
				// a bare "!ctx <n>" line keeps the echo reply
			case line == "!crash":
				out.Flush()
				os.Exit(2)
			case line == "!lost":
				// mid-turn session loss, reported the way a failed resume is
				// (assumed: FIDELITY.md)
				out.Flush()
				fmt.Fprintf(os.Stderr, "No conversation found with session ID: %s\n", id)
				os.Exit(1)
			case line == "!error":
				// a turn the API failed part-way, after the CLI's own
				// retries: an errored result naming the error, and the
				// session kept (assumed: FIDELITY.md)
				emit(map[string]any{
					"type": "result", "subtype": "success", "is_error": true,
					"total_cost_usd": state.CostUSD, "duration_ms": 5, "num_turns": state.Turns,
					"result": "API Error: 500 Internal server error", "session_id": id,
					"usage": map[string]any{
						"input_tokens": 0, "output_tokens": 0,
						"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
					},
				})
				persist(stateDir, id, state)
				continue
			case line == "!toolong":
				// what an over-window payload looks like: an errored result
				// with no usage at all, then a clean exit (verified by
				// make e2e-context)
				emit(map[string]any{
					"type": "result", "subtype": "error_during_execution", "is_error": true,
					// The total is repeated unchanged: it is cumulative, and a
					// turn that failed before running spent nothing.
					"total_cost_usd": state.CostUSD, "duration_ms": 5, "num_turns": state.Turns,
					"result": "Prompt is too long", "session_id": id,
					"usage": map[string]any{
						"input_tokens": 0, "output_tokens": 0,
						"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
					},
				})
				continue
			case line == "!sysprompt":
				reply = state.SystemPrompt
			case line == "!echo":
				// the unscripted default, available to a scripted turn: what
				// a test needs to see anything Rulo prepends to a turn's
				// envelopes rather than puts in the system prompt
				reply = "echo: " + text
			case strings.HasPrefix(line, "!contains "):
				needle := strings.TrimSpace(strings.TrimPrefix(line, "!contains "))
				reply = "contains: no"
				if strings.Contains(text, needle) {
					reply = "contains: yes"
				}
			case strings.HasPrefix(line, "!env64 "):
				name := strings.TrimSpace(strings.TrimPrefix(line, "!env64 "))
				reply = name + "=" + base64.StdEncoding.EncodeToString([]byte(os.Getenv(name)))
			case strings.HasPrefix(line, "!env "):
				// A loop reading a credential out of its environment and
				// putting it in its reply — the thing #150's redaction has
				// to catch, and the only way a tier-2 test can produce a real
				// secret value without knowing it.
				name := strings.TrimSpace(strings.TrimPrefix(line, "!env "))
				reply = name + "=" + os.Getenv(name)
			case strings.HasPrefix(line, "!mcp-config-contains "):
				needle := strings.TrimSpace(strings.TrimPrefix(line, "!mcp-config-contains "))
				raw, _ := rawMCPConfig(mcpConfig)
				reply = "mcp-config contains: no"
				if strings.Contains(raw, needle) {
					reply = "mcp-config contains: yes"
				}
			case strings.HasPrefix(line, "!mcp-save "):
				server := strings.TrimSpace(strings.TrimPrefix(line, "!mcp-save "))
				reply = "mcp-save " + server + ": " + mcpSave(mcpConfig, stateDir, server)
			case strings.HasPrefix(line, "!mcp-saved "):
				server, tool, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "!mcp-saved ")), " ")
				var entry mcpServerEntry
				data, err := os.ReadFile(filepath.Join(stateDir, "mcp-saved-"+server+".json"))
				if err == nil {
					err = json.Unmarshal(data, &entry)
				}
				if err != nil {
					reply = "mcp " + server + ": error: " + err.Error()
				} else {
					reply = "mcp " + server + ": " + mcpCall(entry, tool)
				}
			case strings.HasPrefix(line, "!mcp "):
				server, tool, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "!mcp ")), " ")
				servers, err := readMCPConfig(mcpConfig)
				entry, ok := servers[server]
				switch {
				case err != nil:
					reply = "mcp " + server + ": error: " + err.Error()
				case !ok:
					reply = "mcp " + server + ": error: mcp config names no " + server + " server"
				default:
					reply = "mcp " + server + ": " + mcpCall(entry, tool)
				}
			case line == "!github-token":
				reply = "github token: " + githubToken(mcpConfig)
			case strings.HasPrefix(line, "!sh "):
				reply = "sh: " + shell(cwd, strings.TrimPrefix(line, "!sh "))
			case strings.HasPrefix(line, "!get "):
				// A loop making an outbound request — the move an exfiltration
				// would use, and the only way a tier-2 test can see the egress
				// wall from inside the workstation. The client is the stdlib
				// default, so HTTP_PROXY applies exactly as it does for the
				// real CLI.
				reply = fetch(strings.TrimSpace(strings.TrimPrefix(line, "!get ")))
			case line == "!model":
				reply = modelRequest()
			case strings.HasPrefix(line, "!bash "):
				// The model calling the Bash tool: the PreToolUse hooks run
				// first, and one that exits 2 blocks the call. The command
				// itself is not run; the reply says whether it would have.
				reply = bashCall(settings, id, cwd, strings.TrimPrefix(line, "!bash "))
			case strings.HasPrefix(line, "!huge "):
				size, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "!huge ")))
				reply = strings.Repeat("x", size)
			case strings.HasPrefix(line, "!wedge "):
				wedge, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "!wedge ")))
				reply = "wedging for " + strconv.Itoa(wedge) + "s"
			case strings.HasPrefix(line, "!hang "):
				seconds, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "!hang ")))
				time.Sleep(time.Duration(seconds) * time.Second)
				reply = "hung " + strconv.Itoa(seconds) + "s"
			default:
				reply = line
			}
		}

		if partials {
			emit(map[string]any{
				"type": "stream_event",
				"event": map[string]any{
					"type":  "content_block_delta",
					"delta": map[string]any{"type": "text_delta", "text": reply},
				},
				"session_id": id,
			})
		}
		if planUsage != nil {
			// what the real CLI says when the plan's rate-limit headers
			// change: the windows ride in unifiedWindows, as fractions used
			// with their resets in unix seconds (2.1.292, FIDELITY.md)
			nowSeconds := time.Now().Unix()
			emit(map[string]any{
				"type": "rate_limit_event",
				"rate_limit_info": map[string]any{
					"status": "allowed",
					"unifiedWindows": map[string]any{
						"five_hour": map[string]any{"utilization": planUsage[0], "resetsAt": nowSeconds + fiveHourResetSec},
						"seven_day": map[string]any{"utilization": planUsage[1], "resetsAt": nowSeconds + 7*24*3600},
					},
				},
				"uuid":       fmt.Sprintf("rate-limit-%d", state.Turns),
				"session_id": id,
			})
		}
		// One assistant event per API step carrying that step's own usage;
		// the result sums them, as the real CLI's cumulative usage does.
		for i := 1; i <= steps; i++ {
			stepText := reply
			if i < steps {
				stepText = fmt.Sprintf("step %d of %d", i, steps)
			}
			emit(map[string]any{
				"type": "assistant",
				"message": map[string]any{
					"role":    "assistant",
					"content": []map[string]any{{"type": "text", "text": stepText}},
					"usage":   usage(ctxTokens, 1),
				},
				"session_id": id,
			})
		}
		if len(started) > 0 {
			// the turn's Bash calls left commands running in the
			// background: the level event says so before the turn ends
			for _, seconds := range started {
				commands.start(time.Duration(seconds) * time.Second)
			}
			emit(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": commands.tasks(), "session_id": id})
		}
		if len(in.exitsDuring) > 0 {
			// commands that exited while this turn ran (bg-race "during"
			// and "inject")
			notify(in.exitsDuring)
		}
		if in.injected {
			// the turn reads them itself: a replayed user event under a
			// uuid of the CLI's own, then an answer in the same result
			// (observed on 2.1.326, FIDELITY.md)
			notes := ""
			for _, task := range in.exitsDuring {
				notes += "<task-notification><task-id>" + task + "</task-id><status>completed</status></task-notification>"
			}
			emit(map[string]any{
				"type": "user", "isReplay": true, "uuid": "cli-" + in.exitsDuring[0], "session_id": id,
				"message": map[string]any{"role": "user", "content": notes},
			})
			reply += "\n\n" + notes
		}
		state.CostUSD += costPerTurn
		emit(map[string]any{
			"type": "result", "subtype": "success", "is_error": false,
			"total_cost_usd": state.CostUSD, "duration_ms": 5, "num_turns": state.Turns,
			"result": reply, "usage": usage(ctxTokens, steps), "session_id": id,
		})

		persist(stateDir, id, state)
		if wedge > 0 {
			os.Stdout.Close()
			time.Sleep(time.Duration(wedge) * time.Second)
			os.Exit(0)
		}
	}
	// stdin closed: clean exit, like the real CLI.
}

// scriptEnv carries a turn script for a loop whose working directory is out
// of a test's reach — see loadScript.
const scriptEnv = "FAKECLAUDE_SCRIPT"

// loadScript reads the turn script from $FAKECLAUDE_SCRIPT when it is set,
// and otherwise from a ".fakeclaude" file in the working directory. The env
// var is how a contained loop is scripted: its working directory lives inside
// its workstation, where a test on the host cannot write a file, but a loop
// secret is injected into every exec by the engine itself — so the same
// script reaches a bare loop and a contained one by the route each already
// has (#117).
func loadScript() []string {
	data := []byte(os.Getenv(scriptEnv))
	if len(data) == 0 {
		var err error
		if data, err = os.ReadFile(".fakeclaude"); err != nil {
			return nil
		}
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return lines
}

// usage reports token usage summed over that many API steps: one step is an
// assistant event's own usage, the turn's step count is the result event's
// cumulative usage. ctxTokens overrides the per-step input count when a
// "!ctx" directive set it, 0 keeps the small default.
func usage(ctxTokens, steps int) map[string]any {
	input := 10
	if ctxTokens > 0 {
		input = ctxTokens
	}
	return map[string]any{
		"input_tokens": input * steps, "output_tokens": 5 * steps,
		"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
	}
}

// persist writes the session's state, which is what makes it resumable.
func persist(stateDir, id string, state any) {
	data, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(stateDir, id+".json"), data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "fakeclaude: persist session: %v\n", err)
	}
}

// unrecognizedModel reports whether --model names a model the API does not
// know: in this fake, any id containing "nosuch".
func unrecognizedModel(model string) bool {
	return strings.Contains(model, "nosuch")
}

// initModel is what the init event reports: the model the runner asked for,
// resolved if it is a family alias, or a name of our own when it asked for
// none.
func initModel(model string) string {
	if model == "" {
		return "fakeclaude"
	}
	if id, moved := strings.CutPrefix(os.Getenv(familyEnv), model+"="); moved {
		return id
	}
	if id, ok := familyAliases[model]; ok {
		return id
	}
	return model
}

// familyAliases is what the real CLI's init reports for each family alias:
// it resolves an alias locally and names the result there, before any
// request (measured on 2.1.282 on the host and 2.1.281 in the workstation
// image, ADR-0033). A full id is reported as given.
var familyAliases = map[string]string{
	"fable":  "claude-fable-5-1",
	"opus":   "claude-opus-5-5",
	"sonnet": "claude-sonnet-5",
	"haiku":  "claude-haiku-4-5-20251001",
}

// familyEnv moves one family, as "<family>=<id>": a newer CLI that resolves
// it to another model. It is a variable, not a file in $FAKECLAUDE_STATE,
// because a resolution run is told of no state directory; a test sets it
// in a wrapper script around the fake.
const familyEnv = "FAKECLAUDE_FAMILY"

// refRe finds the reference an envelope header carries. The message's own
// reference comes first, before any "in reply to" it names.
var refRe = regexp.MustCompile(`ref:\d+`)

// incomingRef is the reference of the message this turn is answering, or ""
// when the turn has none (a tick).
func incomingRef(text string) string {
	return refRe.FindString(text)
}

// --- the !send directive: a real client of the hub's MCP endpoint ---

// mcpSess is the one connection this process holds, dialed on the first
// !send — the real CLI likewise connects once per session.
var mcpSess *mcp.ClientSession

func mcpSend(flagConfig string, args map[string]any) string {
	sess, err := mcpConnect(flagConfig)
	if err != nil {
		return "send error: " + err.Error()
	}
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "send_message", Arguments: args,
	})
	if err != nil {
		return "send error: " + err.Error()
	}
	var parts []string
	for _, content := range res.Content {
		if tc, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	text := strings.Join(parts, " ")
	if res.IsError {
		return "send error: " + text
	}
	return "sent " + text
}

// mcpServerEntry is one server in an --mcp-config, as far as fakeclaude
// reads it.
type mcpServerEntry struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// rawMCPConfig is the --mcp-config flag's value, or FAKECLAUDE_MCP_CONFIG
// when the flag is empty, as JSON text: given inline or read from the file
// it names.
func rawMCPConfig(flagConfig string) (string, error) {
	raw := flagConfig
	if raw == "" {
		raw = os.Getenv("FAKECLAUDE_MCP_CONFIG")
	}
	if raw == "" {
		return "", errors.New("no mcp config (--mcp-config or FAKECLAUDE_MCP_CONFIG)")
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		data, err := os.ReadFile(raw)
		if err != nil {
			return "", err
		}
		raw = string(data)
	}
	return raw, nil
}

// readMCPConfig parses the mcp config rawMCPConfig reads.
func readMCPConfig(flagConfig string) (map[string]mcpServerEntry, error) {
	raw, err := rawMCPConfig(flagConfig)
	if err != nil {
		return nil, err
	}
	var cfg struct {
		MCPServers map[string]mcpServerEntry `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("mcp config: %w", err)
	}
	return cfg.MCPServers, nil
}

// hubServerNames are the names the hub gives its own server in a
// --mcp-config, one per session: the session's history calls the hub's
// tools by it (ADR-0074).
var hubServerNames = []string{"rulo", "spool"}

// hubServer is the hub's own server in a config: the entry under whichever
// of hubServerNames the config uses, and that name.
func hubServer(servers map[string]mcpServerEntry) (string, mcpServerEntry, bool) {
	for _, name := range hubServerNames {
		if entry, ok := servers[name]; ok {
			return name, entry, true
		}
	}
	return "", mcpServerEntry{}, false
}

// hubServerName is the hub's server's name in the config, the new one when
// the config names neither.
func hubServerName(flagConfig string) string {
	servers, _ := readMCPConfig(flagConfig)
	if name, _, ok := hubServer(servers); ok {
		return name
	}
	return hubServerNames[0]
}

// otherMCPServers names the configured servers besides the hub's, sorted.
// An unreadable config names none.
func otherMCPServers(flagConfig string) []string {
	servers, _ := readMCPConfig(flagConfig)
	var names []string
	for name := range servers {
		if !slices.Contains(hubServerNames, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func mcpConnect(flagConfig string) (*mcp.ClientSession, error) {
	if mcpSess != nil {
		return mcpSess, nil
	}
	servers, err := readMCPConfig(flagConfig)
	if err != nil {
		return nil, err
	}
	_, srv, ok := hubServer(servers)
	if !ok || srv.URL == "" {
		return nil, errors.New("mcp config names no hub server with a url")
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "fakeclaude", Version: "0"}, nil)
	sess, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             srv.URL,
		HTTPClient:           &http.Client{Transport: headerTransport{srv.Headers}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		return nil, err
	}
	mcpSess = sess
	return sess, nil
}

// mcpSave writes one configured server's entry to the state dir, for
// !mcp-saved to call later.
func mcpSave(flagConfig, stateDir, name string) string {
	servers, err := readMCPConfig(flagConfig)
	if err != nil {
		return "error: " + err.Error()
	}
	entry, ok := servers[name]
	if !ok {
		return "error: mcp config names no " + name + " server"
	}
	data, _ := json.Marshal(entry)
	if err := os.WriteFile(filepath.Join(stateDir, "mcp-saved-"+name+".json"), data, 0o600); err != nil {
		return "error: " + err.Error()
	}
	return "saved"
}

// mcpCall calls one tool of a server other than the hub's, on a session of
// its own that ends with the call.
func mcpCall(srv mcpServerEntry, tool string) string {
	client := mcp.NewClient(&mcp.Implementation{Name: "fakeclaude", Version: "0"}, nil)
	sess, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             srv.URL,
		HTTPClient:           &http.Client{Transport: headerTransport{srv.Headers}, Timeout: 20 * time.Second},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		return "error: " + err.Error()
	}
	defer func() { _ = sess.Close() }()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: tool})
	if err != nil {
		return "error: " + err.Error()
	}
	var parts []string
	for _, content := range res.Content {
		if tc, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, " ")
}

// fetch reports an outbound request's outcome as one line: a status when the
// request completed (403 from the proxy is a completed request), an error
// when it did not. The body is deliberately not read — what a test needs is
// whether the host was reachable at all.
// githubToken fetches the loop's GitHub token from the hub's token route,
// beside the hub server --mcp-config names and with its credential, as
// the workstation's helper does (#887). It answers the token's SHA-256,
// short, and the token itself: the first tells two tokens apart, and the
// second is what redaction has to catch in the stored reply.
func githubToken(flagConfig string) string {
	servers, err := readMCPConfig(flagConfig)
	if err != nil {
		return "error: " + err.Error()
	}
	_, hub, ok := hubServer(servers)
	if !ok {
		return "error: mcp config names no hub server"
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimSuffix(hub.URL, "/mcp")+"/github/token", nil)
	if err != nil {
		return "error: " + err.Error()
	}
	req.Header.Set("Authorization", hub.Headers["Authorization"])
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return "error: " + resp.Status + ": " + strings.TrimSpace(string(body))
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])[:12] + " " + string(body)
}

func fetch(rawURL string) string {
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(rawURL)
	if err != nil {
		return "get " + rawURL + ": error: " + err.Error()
	}
	defer resp.Body.Close()
	return "get " + rawURL + ": " + resp.Status
}

type headerTransport struct{ headers map[string]string }

func (transport headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	for name, value := range transport.headers {
		r.Header.Set(name, value)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// hookSettings is the part of a settings file the fake's hooks read.
type hookSettings struct {
	DisableAllHooks *bool `json:"disableAllHooks"`
	Hooks           struct {
		PreToolUse []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"PreToolUse"`
	} `json:"hooks"`
}

// readSettings parses a settings value given inline or as a file path; a
// missing or unreadable one is no settings.
func readSettings(value string) hookSettings {
	var parsed hookSettings
	data := []byte(value)
	if !strings.HasPrefix(strings.TrimSpace(value), "{") {
		data, _ = os.ReadFile(value)
	}
	_ = json.Unmarshal(data, &parsed)
	return parsed
}

// hooksDisabled is disableAllHooks as the real CLI resolves it: --settings
// outranks the local, project and user settings files, and any of those set
// true turns every hook off (2.1.288, #529).
func hooksDisabled(flag hookSettings, cwd string) bool {
	if flag.DisableAllHooks != nil {
		return *flag.DisableAllHooks
	}
	userDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if userDir == "" {
		home, _ := os.UserHomeDir()
		userDir = filepath.Join(home, ".claude")
	}
	for _, path := range []string{
		filepath.Join(cwd, ".claude", "settings.local.json"),
		filepath.Join(cwd, ".claude", "settings.json"),
		filepath.Join(userDir, "settings.json"),
	} {
		if disabled := readSettings(path).DisableAllHooks; disabled != nil && *disabled {
			return true
		}
	}
	return false
}

// bashCall runs the PreToolUse hooks a Bash call meets and says how the
// call ended.
func bashCall(settings, sessionID, cwd, command string) string {
	flag := readSettings(settings)
	if settings == "" || hooksDisabled(flag, cwd) {
		return "ran: " + command
	}
	input, _ := json.Marshal(map[string]any{
		"session_id": sessionID, "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_name": "Bash", "tool_input": map[string]string{"command": command},
	})
	for _, entry := range flag.Hooks.PreToolUse {
		if entry.Matcher != "" && entry.Matcher != "*" {
			if matched, _ := regexp.MatchString("^(?:"+entry.Matcher+")$", "Bash"); !matched {
				continue
			}
		}
		for _, hook := range entry.Hooks {
			if hook.Type != "command" {
				continue
			}
			cmd := exec.Command("sh", "-c", hook.Command)
			cmd.Dir = cwd
			cmd.Stdin = bytes.NewReader(input)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) && exit.ExitCode() == 2 {
					return "blocked: " + strings.TrimSpace(stderr.String())
				}
			}
		}
	}
	return "ran: " + command
}

// The sign-in fakeclaude's auth login takes: synthetic values, never real
// ones. A pasted code that starts with signInCode is accepted. What follows
// it, as in "fixture-code-ada", names another account, whose tokens and
// address carry the name, so a test can sign in several (#1069).
const (
	signInCode    = "fixture-code"
	signInToken   = "sk-ant-oat01-fixture-cloud-account"
	signInRefresh = "sk-ant-ort01-fixture-cloud-refresh"
	signInOrg     = "00000000-0000-4000-8000-000000000001"
	signInEmail   = "fixture@example.test"
)

// eventLogging is the event-logging batch the real CLI posts on an auth
// run unless CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC is 1 (FIDELITY.md):
// the fake appends the subcommand to an "event-logging" file in
// $FAKECLAUDE_STATE, so a test can tell the hub ran it unquieted.
func eventLogging(subcommand string) {
	state := os.Getenv("FAKECLAUDE_STATE")
	if state == "" || os.Getenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC") == "1" {
		return
	}
	if os.MkdirAll(state, 0o755) != nil {
		return
	}
	logged, err := os.OpenFile(filepath.Join(state, "event-logging"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(logged, subcommand)
	_ = logged.Close()
}

// authLogin is claude auth login, as 2.1.301 runs it with no TTY: it opens
// $BROWSER, when set, at a link whose sign-in ends at a localhost callback
// (2.1.316, #1304), prints the link to the code page, reads the pasted code
// from stdin, and on a good one writes the sign-in into $CLAUDE_CONFIG_DIR
// (FIDELITY.md).
func authLogin() int {
	eventLogging("auth login")
	if browser := os.Getenv("BROWSER"); browser != "" {
		_ = exec.Command(browser, "https://claude.example.test/cai/oauth/authorize?code=true&client_id=fixture&response_type=code&redirect_uri=http%3A%2F%2Flocalhost%3A45454%2Fcallback&state=fixture").Run()
	}
	fmt.Println("Opening browser to sign in…")
	fmt.Println("If the browser didn't open, visit: https://claude.example.test/cai/oauth/authorize?code=true&client_id=fixture&response_type=code&state=fixture")
	fmt.Print("Paste code here if prompted > ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	account, ok := strings.CutPrefix(strings.TrimSpace(line), signInCode)
	if !ok {
		fmt.Println("Invalid code. Please make sure the full code was copied.")
		return 1
	}
	// "-ada" names the account ada; the code's "#state" tail names none
	account, _, _ = strings.Cut(account, "#")
	email := signInEmail
	if name, named := strings.CutPrefix(account, "-"); named && name != "" {
		email = name + "@example.test"
	} else {
		account = ""
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	credentials, _ := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": signInToken + account, "refreshToken": signInRefresh + account,
		"expiresAt": time.Now().Add(8 * time.Hour).UnixMilli(), "scopes": []string{"user:inference", "user:sessions:claude_code"},
	}})
	// each account has an ID of its own, as claude.ai's do
	sum := sha256.Sum256([]byte(email))
	accountUUID := fmt.Sprintf("00000000-0000-4000-8000-%x", sum[:6])
	config, _ := json.Marshal(map[string]any{"oauthAccount": map[string]any{"organizationUuid": signInOrg, "accountUuid": accountUUID, "emailAddress": email}})
	if writeCredentials(filepath.Join(dir, ".credentials.json"), credentials) != nil ||
		os.WriteFile(filepath.Join(dir, ".claude.json"), config, 0o600) != nil {
		fmt.Println("Login failed: the config directory can't be written.")
		return 1
	}
	fmt.Println("Login successful.")
	return 0
}

// signInRefused is in a refresh token the fake's auth status won't refresh:
// a revoked sign-in, synthetic.
const signInRefused = "fixture-revoked"

// authStatus is claude auth status on a claude.ai sign-in, as 2.1.302 runs
// it: an access token within five minutes of its expiry, or past it, is
// refreshed in place first, the access token and the refresh token both
// rotated and the expiry eight hours on (FIDELITY.md). Each rotation adds
// a "-r" to both synthetic tokens.
func authStatus() int {
	eventLogging("auth status")
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".credentials.json")
	var credentials struct {
		ClaudeAiOauth map[string]any `json:"claudeAiOauth"`
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &credentials) != nil || credentials.ClaudeAiOauth == nil {
		fmt.Println(`{"loggedIn": false}`)
		return 1
	}
	oauth := credentials.ClaudeAiOauth
	expiresAt, _ := oauth["expiresAt"].(float64)
	refresh, _ := oauth["refreshToken"].(string)
	if time.Until(time.UnixMilli(int64(expiresAt))) < 5*time.Minute {
		if strings.Contains(refresh, signInRefused) {
			fmt.Println(`{"loggedIn": false}`)
			return 1
		}
		access, _ := oauth["accessToken"].(string)
		oauth["accessToken"], oauth["refreshToken"] = access+"-r", refresh+"-r"
		oauth["expiresAt"] = time.Now().Add(8 * time.Hour).UnixMilli()
		rotated, _ := json.Marshal(credentials)
		if writeCredentials(path, rotated) != nil {
			return 1
		}
	}
	fmt.Println(`{"loggedIn": true, "authMethod": "claude.ai"}`)
	return 0
}

// authLogout is claude auth logout on a claude.ai sign-in, as 2.1.302 runs
// it: it posts the refresh token to the revoke endpoint, deletes the
// credentials, and says it signed out whatever the endpoint answered
// (FIDELITY.md). The fake's revoke endpoint is a "revoked" file in
// $FAKECLAUDE_STATE, a line per refresh token. A "logout-fails" file there
// makes the logout fail before it touches anything.
func authLogout() int {
	eventLogging("auth logout")
	state := os.Getenv("FAKECLAUDE_STATE")
	if _, err := os.Stat(filepath.Join(state, "logout-fails")); err == nil {
		fmt.Println("Failed to log out.")
		return 1
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".credentials.json")
	var credentials struct {
		ClaudeAiOauth struct {
			RefreshToken string `json:"refreshToken"`
		} `json:"claudeAiOauth"`
	}
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &credentials) == nil && credentials.ClaudeAiOauth.RefreshToken != "" {
		if err := os.MkdirAll(state, 0o755); err != nil {
			return 1
		}
		revoked, err := os.OpenFile(filepath.Join(state, "revoked"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return 1
		}
		_, _ = fmt.Fprintln(revoked, credentials.ClaudeAiOauth.RefreshToken)
		_ = revoked.Close()
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return 1
	}
	fmt.Println("Successfully logged out from your Anthropic account.")
	return 0
}

// modelRequest is "!model": one model request as claude sends it, to the
// base URL and with the token its environment gives it.
func modelRequest() string {
	body := strings.NewReader(`{"model":"claude-haiku-fixture","max_tokens":1,"messages":[{"role":"user","content":"ok"}]}`)
	req, err := http.NewRequest(http.MethodPost, strings.TrimSuffix(os.Getenv("ANTHROPIC_BASE_URL"), "/")+"/v1/messages?beta=true", body)
	if err != nil {
		return "model: error: " + err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"))
	req.Header.Set("Anthropic-Beta", "oauth-2025-04-20")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "model: error: " + err.Error()
	}
	defer resp.Body.Close()
	return fmt.Sprintf("model: %d", resp.StatusCode)
}

// loginRefused reports whether the API refuses this run's login: every
// run's while "login-expired" is in stateDir, and while "admitted-token"
// is, a run on any other token.
func loginRefused(stateDir string) bool {
	if _, err := os.Stat(filepath.Join(stateDir, "login-expired")); err == nil {
		return true
	}
	admitted, err := os.ReadFile(filepath.Join(stateDir, "admitted-token"))
	return err == nil && strings.TrimSpace(string(admitted)) != os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
}

// countLoginCheck adds a line to stateDir's login-checks.
func countLoginCheck(stateDir string) {
	file, err := os.OpenFile(filepath.Join(stateDir, "login-checks"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString("check\n")
	_ = file.Close()
}

// shell runs command in sh from cwd and returns its output, stdout and
// stderr together, with how it failed if it did.
func shell(cwd, command string) string {
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = cwd
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text + " (" + err.Error() + ")"
	}
	return text
}

// writeCredentials stores a sign-in at path, .credentials.json in the
// config directory, or, on a macOS the test models, in the Keychain first
// as 2.1.316 does: a "keychain" file in $FAKECLAUDE_STATE names the
// system's security, found where PATH finds none, as /usr/bin's is on a
// Mac. The CLI calls security by name, so one earlier on PATH is called
// instead. A write it takes leaves no file, the CLI deleting the
// plaintext copy; any exit but 0 falls back to the file (#1304,
// FIDELITY.md). The fake's Keychain is a "keychain-items" file there, a
// service name per line, never the value.
func writeCredentials(path string, credentials []byte) error {
	state := os.Getenv("FAKECLAUDE_STATE")
	system, err := os.ReadFile(filepath.Join(state, "keychain"))
	if err != nil {
		return os.WriteFile(path, credentials, 0o600)
	}
	security, err := exec.LookPath("security")
	if err != nil {
		security = strings.TrimSpace(string(system))
	}
	named := os.Getenv("CLAUDE_SECURESTORAGE_CONFIG_DIR")
	if named == "" {
		named = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	sum := sha256.Sum256([]byte(named))
	service := "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
	cmd := exec.Command(security, "add-generic-password", "-U", "-a", os.Getenv("USER"), "-s", service, "-X", hex.EncodeToString(credentials))
	if cmd.Run() != nil {
		return os.WriteFile(path, credentials, 0o600)
	}
	items, err := os.OpenFile(filepath.Join(state, "keychain-items"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(items, service)
	_ = items.Close()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// usageLimited reports whether a "usage-limited" file in stateDir has the
// plan's usage limit refuse every turn, for every loop of the hub, and
// when the limit resets in unix seconds: the file holds how many seconds
// from now, 0 or empty for a refusal that names no reset.
func usageLimited(stateDir string) (int64, bool) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "usage-limited"))
	if err != nil {
		return 0, false
	}
	seconds, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if seconds <= 0 {
		return 0, true
	}
	return time.Now().Unix() + seconds, true
}
