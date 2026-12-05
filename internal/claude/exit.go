package claude

import "strings"

// ExitInfo is how a claude run ended, whatever ran it.
type ExitInfo struct {
	Code   int
	Stderr string // tail of stderr, for diagnostics and resume-failure detection
}

// IsSessionNotFound reports whether an exit looks like a failed --resume
// (verified: exit code 1 + this stderr line, no stdout JSON).
func IsSessionNotFound(exit ExitInfo) bool {
	return exit.Code == 1 && strings.Contains(exit.Stderr, "No conversation found with session ID")
}

// IsPromptTooLong reports whether a turn failed because what it sent did not
// fit the model's context window. Verified with `make e2e-context`: the CLI
// does not crash for this — it returns an ordinary result with is_error set,
// no usage at all, and this text, then exits cleanly with the session intact.
//
// The empty usage is part of the signature, not decoration: nothing was ever
// sent to the model, so nothing was billed. Without it an ordinary failed
// turn that merely quotes the phrase — a loop discussing this very code —
// would be filed as a payload no retry can fix.
//
// It is a permanent verdict on that payload, not a transient fault: the same
// message will fail the same way forever, so the caller must not retry it.
func IsPromptTooLong(res *ResultInfo) bool {
	if res == nil || !res.IsError || res.Usage != (Usage{}) {
		return false
	}
	return strings.Contains(strings.ToLower(res.ResultText), "prompt is too long")
}

// IsUnrecognizedModel reports whether a turn failed because the API does not
// know the model it asked for. Verified against 2.1.282 (#289): the CLI
// resolves an alias itself and puts the id straight into the messages call,
// with no lookup first, so an unknown model is the API's 404 on that call.
// The CLI logs "unrecognized_model" to stderr and returns an ordinary errored
// result: api_error_status 404, nothing billed, and a sentence naming the
// model, which is what the operator should read.
//
// Like a payload that does not fit, it is a verdict and not a fault: every
// turn under that model fails the same way, so the caller must not retry
// until the model changes.
func IsUnrecognizedModel(res *ResultInfo) bool {
	return res != nil && res.IsError && res.APIErrorStatus == 404
}

// IsLoginRejected reports whether the API refused the credential the CLI ran
// under: an expired login that would not refresh, a revoked token. Observed
// on the dogfood fleet on 2026-09-27 (#405): the CLI stands in an assistant
// message of its own with error "authentication_failed" and the sentence the
// operator should read, then returns an errored result with nothing billed
// and no api_error_status, so the status check that finds an unknown model
// does not find this.
//
// It is a verdict on the login, not on the turn: every turn fails the same
// way until the operator logs in again, which happens outside Rulo.
func IsLoginRejected(msg *AssistantInfo) bool {
	return msg != nil && msg.Error == "authentication_failed"
}

// IsUsageLimited reports whether the API refused the turn on a rate limit:
// the CLI's stand-in assistant message with error "rate_limit", the name
// the CLI's StopFailure hook gives the same refusal (FIDELITY.md, #1649).
// The turn's prompt is already in the session file by then: the CLI writes
// it before it calls the API.
func IsUsageLimited(msg *AssistantInfo) bool {
	return msg != nil && msg.Error == "rate_limit"
}

// UsageLimitResets reads a rate_limit_event that says the plan refused the
// request, status "rejected", and returns when its limit resets in unix
// milliseconds, 0 when the event names no reset (#1649). It reports false
// for any other status.
func UsageLimitResets(info *RateLimitInfo) (int64, bool) {
	if info == nil || info.Status != "rejected" {
		return 0, false
	}
	return info.ResetsAt * 1000, true
}
