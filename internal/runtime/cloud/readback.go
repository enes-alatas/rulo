package cloud

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/enes-alatas/rulo/internal/claude"
)

// StopPost is one post of the session's Stop hook: the hook's input, and
// the transcript's lines since the last post that landed (ADR-0059). It is
// the loop's own word, so it drives nothing but its turn's read-back.
type StopPost struct {
	Hook  []byte
	Lines []byte
}

// stopHook is what the hub reads of a Stop or StopFailure hook's input.
// Error is a StopFailure's: what the API failed with, such as rate_limit
// or server_error (#1280).
type stopHook struct {
	Event                string  `json:"hook_event_name"`
	Error                string  `json:"error"`
	LastAssistantMessage *string `json:"last_assistant_message"`
}

// syntheticModel is the model of an assistant line the CLI wrote itself,
// such as the sentence a failed turn ends on: no API call made it.
const syntheticModel = "<synthetic>"

// transcriptLine is what the hub reads of one line of the CLI's
// transcript. Only user and assistant lines become events.
type transcriptLine struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	Message     json.RawMessage `json:"message"`
}

// transcriptMessage is the API message a user or assistant line carries.
type transcriptMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   *claude.Usage   `json:"usage"`
}

// turnEvents turns a Stop post into the stream-json events the runner reads
// of a turn: an init naming the hub's session and the model the turn ran
// on, the assistant and tool-result events, and a result. The result's
// text is the hook's last_assistant_message, and its usage is the turn's
// API calls summed: the CLI writes one line per content block, each
// repeating its message's usage, so a message counts once; a line the CLI
// wrote itself (syntheticModel) is no call. Its cost is the hub's
// estimate, each call priced at its own model and usage. A StopFailure
// post's result is an error, its text the CLI's last sentence or else
// the error's name, as a contained loop's failed turn is (#1280). A line
// the hub can't read fails the whole post, as the transcript's format is
// the CLI's and not a published one (ADR-0059): a changed format must be
// loud. So does a post over its bounds.
func turnEvents(post StopPost, hubSession string, bounds Bounds) ([]claude.Event, error) {
	bounds = bounds.withDefaults()
	if len(post.Hook)+len(post.Lines) > bounds.Bytes {
		return nil, fmt.Errorf("the turn's Stop post is over its bound of %d bytes", bounds.Bytes)
	}
	var hook stopHook
	if err := json.Unmarshal(post.Hook, &hook); err != nil {
		return nil, fmt.Errorf("the Stop hook's input can't be read: %w", err)
	}
	var (
		events   []claude.Event
		model    string
		lastText string
		usage    claude.Usage
		cost     float64
		unpriced bool
		counted  = map[string]bool{}
		calls    int
	)
	session, _ := json.Marshal(hubSession)
	lines := bytes.Split(post.Lines, []byte("\n"))
	if len(lines) > bounds.Events {
		return nil, fmt.Errorf("the turn's Stop post is over its bound of %d lines", bounds.Events)
	}
	for number, raw := range lines {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var line transcriptLine
		if err := json.Unmarshal(raw, &line); err != nil || line.Type == "" {
			return nil, fmt.Errorf("transcript line %d can't be read: %s", number+1, snippet(raw))
		}
		if (line.Type != "user" && line.Type != "assistant") || line.IsSidechain || line.IsMeta {
			continue
		}
		var message transcriptMessage
		if err := json.Unmarshal(line.Message, &message); err != nil {
			return nil, fmt.Errorf("transcript line %d has a message that can't be read: %s", number+1, snippet(raw))
		}
		if line.Type == "user" && !bytes.HasPrefix(bytes.TrimSpace(message.Content), []byte("[")) {
			// the wake's own text: the stream-json output echoes no prompt
			continue
		}
		if line.Type == "assistant" && message.Model != syntheticModel {
			if model == "" {
				model = message.Model
			}
			if message.Usage != nil && (message.ID == "" || !counted[message.ID]) {
				if negativeCount(*message.Usage) {
					// the counts are the session's word: a negative one
					// would price to a negative cost and lower the day total
					return nil, fmt.Errorf("transcript line %d has a negative token count: %s", number+1, snippet(raw))
				}
				counted[message.ID] = true
				calls++
				if estimate, priced := claude.EstimateCost(message.Model, *message.Usage); priced {
					cost += estimate
				} else {
					unpriced = true
				}
				usage.InputTokens += message.Usage.InputTokens
				usage.OutputTokens += message.Usage.OutputTokens
				usage.CacheCreationTokens += message.Usage.CacheCreationTokens
				usage.CacheReadTokens += message.Usage.CacheReadTokens
				if split := message.Usage.CacheCreation; split != nil {
					if usage.CacheCreation == nil {
						usage.CacheCreation = &claude.CacheCreation{}
					}
					usage.CacheCreation.Ephemeral5mInputTokens += split.Ephemeral5mInputTokens
					usage.CacheCreation.Ephemeral1hInputTokens += split.Ephemeral1hInputTokens
				}
			}
		}
		event, err := json.Marshal(map[string]any{
			"type":               line.Type,
			"uuid":               line.UUID,
			"message":            line.Message,
			"session_id":         json.RawMessage(session),
			"parent_tool_use_id": nil,
		})
		if err != nil {
			return nil, err
		}
		decoded := claude.DecodeEvent(event)
		if decoded.Assistant != nil && decoded.Assistant.Text != "" {
			lastText = decoded.Assistant.Text
		}
		events = append(events, decoded)
	}
	if hook.LastAssistantMessage != nil {
		lastText = *hook.LastAssistantMessage
	}
	failed := hook.Event == HookStopFailure
	if failed && lastText == "" {
		lastText = "the turn ended on an API error: " + hook.Error
	}
	init, err := json.Marshal(map[string]any{
		"type": "system", "subtype": "init", "session_id": hubSession, "model": model,
	})
	if err != nil {
		return nil, err
	}
	// the transcript carries no cost: the hub prices each call's tokens at
	// its own model, as an estimate, and a call on a model it has no price
	// for leaves the turn's cost unknown
	var turnCost *float64
	if !unpriced {
		turnCost = &cost
	}
	result, err := json.Marshal(map[string]any{
		"type":           "result",
		"subtype":        "success",
		"is_error":       failed,
		"result":         lastText,
		"session_id":     hubSession,
		"num_turns":      calls,
		"usage":          usage,
		"cost_estimated": true,
		"turn_cost_usd":  turnCost,
	})
	if err != nil {
		return nil, err
	}
	return append(append([]claude.Event{claude.DecodeEvent(init)}, events...), claude.DecodeEvent(result)), nil
}

// negativeCount reports whether any of usage's token counts is negative,
// which no API call reports.
func negativeCount(usage claude.Usage) bool {
	counts := []int{usage.InputTokens, usage.OutputTokens, usage.CacheCreationTokens, usage.CacheReadTokens}
	if split := usage.CacheCreation; split != nil {
		counts = append(counts, split.Ephemeral5mInputTokens, split.Ephemeral1hInputTokens)
	}
	for _, count := range counts {
		if count < 0 {
			return true
		}
	}
	return false
}

// errorSnippet is how much of an unexpected post or CLI answer an error
// quotes.
const errorSnippet = 300

func snippet(raw []byte) string {
	if len(raw) > errorSnippet {
		return string(raw[:errorSnippet]) + "…"
	}
	return string(raw)
}
