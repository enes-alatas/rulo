package surface

import (
	"fmt"
	"math"
	"time"
)

// LoginNotice is the payload of bus.KindClaudeLogin: a loop's Claude login
// was refused, or a turn ran on it again after a refusal (#419). It is a hub
// notice, which the hub tells a loop's owner in its own voice because the
// loop cannot: a refused login leaves it no turn to say it with (ADR-0029).
type LoginNotice struct {
	LoopID   string `json:"loop_id"`
	LoopName string `json:"loop_name"`
	// Refused is true when the login was refused, false when a turn ran
	// on it again.
	Refused bool `json:"refused"`
	// Sentence is the CLI's own words for the refusal; "" when Refused is
	// false.
	Sentence string `json:"sentence,omitempty"`
	// HostLogin is true for a loop that runs on the host's own claude login
	// (bare), which every bare loop on the host shares; false for one that
	// runs on the hub's Claude token: its Claude login, or a setup-token.
	HostLogin bool `json:"host_login"`
}

// Text is the notice as the owner reads it, the same on every surface.
// "Rulo:" says who is speaking: the hub, not the loop whose bot carries it.
func (notice LoginNotice) Text() string {
	if !notice.Refused {
		return "Rulo: the Claude login works again, and the loops it stopped are resuming."
	}
	fix := "Sign in with Claude again in Rulo's Settings."
	if notice.HostLogin {
		fix = "Log in again by running claude on the host. Every bare loop on this host shares that login, so they have all stopped."
	}
	return fmt.Sprintf("Rulo: %s has stopped because the Claude login was refused (%s). %s "+
		"The loops retry on their own and resume once the login works; you will hear once more when it does.",
		notice.LoopName, notice.Sentence, fix)
}

// ProblemNotice is the payload of bus.KindLoopProblem: the hub's health
// check opened a problem with a loop, or the problem cleared (ADR-0053,
// #764). It is a hub notice, told to the loop's owner once when it opens
// and once when it clears, because a loop that is down or failing cannot
// be relied on to say so itself (ADR-0029).
type ProblemNotice struct {
	LoopID   string `json:"loop_id"`
	LoopName string `json:"loop_name"`
	// Symptom is the store's: "workstation_down", "turn_errors",
	// "turn_stuck", "wake_missed", "send_failed", "cloud_address",
	// "cloud_connections", "cloud_setup" or "usage_limit".
	Symptom string `json:"symptom"`
	// Opened is true when the problem opened, false when it cleared.
	Opened bool `json:"opened"`
	// Since is when the problem opened, in Unix ms.
	Since int64 `json:"since"`
	// Turns is how many errored turns in a row opened a turn_errors
	// problem.
	Turns int `json:"turns,omitempty"`
	// Minutes is how long the turn that opened a turn_stuck problem had run
	// (#1142).
	Minutes int `json:"minutes,omitempty"`
	// ByOperator is true when the operator cleared the problem by acting on
	// the loop, false when the signal itself cleared.
	ByOperator bool `json:"by_operator,omitempty"`
	// QuietUntil is, on a send_failed the operator cleared, until when the
	// failures it covered stay silent, in Unix ms: math.MaxInt64 for until
	// each is resolved (#1588).
	QuietUntil int64 `json:"quiet_until,omitempty"`
}

// Text is the notice as the owner reads it, the same on every surface.
// The hub knows no address a phone could open the control room at, so the
// notice names the loop rather than linking to it.
func (notice ProblemNotice) Text() string {
	since := time.UnixMilli(notice.Since).UTC().Format("15:04 UTC")
	if notice.Opened {
		switch notice.Symptom {
		case "workstation_down":
			return fmt.Sprintf("Rulo: %s's workstation has been down since %s, so the loop is not running. "+
				"The hub keeps retrying, and the loop's page in the control room says why it is down. "+
				"You will hear once more when this clears.", notice.LoopName, since)
		case "cloud_setup":
			return fmt.Sprintf("Rulo: the cloud loop %s's setup has been unfinished since %s, so it is not running. "+
				"Its messages wait until it names its repo and its environment, has a hub token, which Rotate token mints for its environment's secret, "+
				"and has passed a setup check on that setup. An edit, a Rotate token, a kill or a new public address takes a new check, which an admin runs from the loop's setup view. "+
				"You will hear once more when this clears.", notice.LoopName, since)
		case "cloud_address":
			return fmt.Sprintf("Rulo: the hub's public address has failed its check since %s, so the cloud loop %s is not running. "+
				"Its messages wait until the address passes. Settings → Cloud in the control room says what failed. "+
				"You will hear once more when this clears.", since, notice.LoopName)
		case "turn_stuck":
			return fmt.Sprintf("Rulo: %s's turn has been running since %s, %d minutes so far, and is still going. "+
				"The hub doesn't stop it: Kill on the loop's page in the control room does, if it is stuck. "+
				"You will hear once more when this clears.", notice.LoopName, since, notice.Minutes)
		case "send_failed":
			return fmt.Sprintf("Rulo: a message %s sent at %s has not been delivered, and nothing has resent or dismissed it. "+
				"The loop is woken to hear of it. Its undelivered messages are on its page in the control room, to retry or dismiss. "+
				"You will hear once more when this clears.", notice.LoopName, since)
		case "wake_missed":
			return fmt.Sprintf("Rulo: %s has been due to wake since %s, and no turn has started though nothing holds it. "+
				"The loop's page in the control room shows how its last try to run went. "+
				"You will hear once more when this clears.", notice.LoopName, since)
		case "usage_limit":
			return fmt.Sprintf("Rulo: the Claude plan's usage limit refused %s's turn at %s without saying when it resets, so the loop is held. "+
				"Its messages wait. Once the limit has reset, continue it with Acknowledge beside this problem on the loop's page in the control room; "+
				"moving it to another Claude login continues it too. You will hear once more when this clears.", notice.LoopName, since)
		case "cloud_connections":
			return fmt.Sprintf("Rulo: the cloud loop %s's session asked for its connections at %s and the hub refused, "+
				"so its shell commands may run without them. Stopping and starting the loop hands them over again. "+
				"You will hear once more when this clears.", notice.LoopName, since)
		}
		return fmt.Sprintf("Rulo: %s's last %d turns all ended in an error, the first at %s. "+
			"Its timeline in the control room shows what failed. You will hear once more when this clears.",
			notice.LoopName, notice.Turns, since)
	}
	if notice.ByOperator {
		problem := notice.LoopName + "'s errored turns"
		switch notice.Symptom {
		case "workstation_down":
			problem = notice.LoopName + "'s workstation being down"
		case "cloud_address":
			problem = "the public address holding " + notice.LoopName
		case "cloud_connections":
			problem = notice.LoopName + "'s session being refused its connections"
		case "cloud_setup":
			problem = notice.LoopName + "'s unfinished setup"
		case "usage_limit":
			problem = "the usage limit holding " + notice.LoopName
		case "turn_stuck":
			problem = notice.LoopName + "'s long turn"
		case "wake_missed":
			problem = notice.LoopName + "'s missed wake"
		case "send_failed":
			problem = notice.LoopName + "'s undelivered messages"
		}
		if notice.Symptom == "send_failed" && notice.QuietUntil != 0 {
			if notice.QuietUntil == math.MaxInt64 {
				return fmt.Sprintf("Rulo: the alert about %s was cleared in the control room. "+
					"You will not hear of them again until each is delivered, resent or dismissed; "+
					"a message that fails from now on alerts as usual.", problem)
			}
			return fmt.Sprintf("Rulo: the alert about %s was cleared in the control room. "+
				"You will hear of them again at %s if any is still undelivered; "+
				"a message that fails from now on alerts as usual.", problem, time.UnixMilli(notice.QuietUntil).UTC().Format("15:04 UTC"))
		}
		return fmt.Sprintf("Rulo: the alert about %s was cleared in the control room. "+
			"You will hear again if it comes back.", problem)
	}
	switch notice.Symptom {
	case "workstation_down":
		return fmt.Sprintf("Rulo: %s's workstation is up again.", notice.LoopName)
	case "cloud_address":
		return fmt.Sprintf("Rulo: the hub's public address passes its check again, so the cloud loop %s is running.", notice.LoopName)
	case "cloud_connections":
		return fmt.Sprintf("Rulo: the cloud loop %s's session was handed its connections again.", notice.LoopName)
	case "cloud_setup":
		return fmt.Sprintf("Rulo: the cloud loop %s's setup is done, so it is running.", notice.LoopName)
	case "usage_limit":
		return fmt.Sprintf("Rulo: %s took a turn again: the usage limit no longer refuses it.", notice.LoopName)
	case "turn_stuck":
		return fmt.Sprintf("Rulo: %s's long turn has ended.", notice.LoopName)
	case "wake_missed":
		return fmt.Sprintf("Rulo: %s has started a turn again.", notice.LoopName)
	case "send_failed":
		return fmt.Sprintf("Rulo: %s has no undelivered messages left: each was delivered, resent or dismissed.", notice.LoopName)
	}
	return fmt.Sprintf("Rulo: %s finished a turn without an error again.", notice.LoopName)
}

// DropNotice is the payload of bus.KindMessageDropped: a loop dropped a
// message after its turn crashed every process that ran it (#1189,
// #1205). For a person's message it is a hub notice, told to the person
// who sent it, as a reply to it in the chat it came from: they would
// otherwise believe the loop heard them, and the loop has no turn to say it
// didn't. Another loop's message is told to nobody.
type DropNotice struct {
	LoopID    string `json:"loop_id"`
	LoopName  string `json:"loop_name"`
	MessageID int64  `json:"message_id"`
	// FromLoop is true when another loop sent the message: the notice is
	// then told to nobody.
	FromLoop bool `json:"-"`
	// Conversation and DMPerson are the dropped message's, as the store
	// keeps them, so the stream carries the item only to whoever reads
	// the message (#922).
	Conversation string `json:"-"`
	DMPerson     string `json:"-"`
}

// Text is the notice as the sender reads it, the same on every surface.
func (notice DropNotice) Text() string {
	return fmt.Sprintf("Rulo: %s couldn't take this message. Each of the three turns that tried it crashed, "+
		"so it won't be tried again. The loop's owner can see why on its page in the control room.", notice.LoopName)
}
