package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/enes-alatas/rulo/internal/store"
)

// egressRequests is what docker loops ask to reach past the egress wall
// (ADR-0028, #2043).
type egressRequests struct{ db *sql.DB }

// egressRequestState is the state of the request a query calls request,
// from its hosts'.
const egressRequestState = `(SELECT CASE
	WHEN SUM(state='pending')>0 THEN 'pending'
	WHEN SUM(state='rejected')>0 THEN 'rejected'
	WHEN SUM(state='allowed')>0 THEN 'allowed'
	ELSE 'withdrawn' END FROM egress_request_hosts WHERE request_id=request.id)`

// queryer is a database or a transaction on it.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// readEgressRequests reads the requests where picks, newest first, each
// with its hosts and their loops in the order they were asked for.
func readEgressRequests(ctx context.Context, from queryer, where string, args ...any) ([]*store.EgressRequest, error) {
	rows, err := from.QueryContext(ctx, `SELECT request.id, request.created_at, request.version, `+egressRequestState+`,
			COALESCE(asked.team, ''), asked.host, asked.state, asked.decided_at, asked.decided_by, asked.allowed_for, asked.note,
			asking.loop_id, COALESCE(loops.name, asking.loop_name), asking.reason, asking.asked_at, asking.withdrawn_at, asking.told_at
		FROM egress_requests AS request
		JOIN egress_request_hosts AS asked ON asked.request_id=request.id
		JOIN egress_request_loops AS asking ON asking.request_id=request.id AND asking.host=asked.host
		LEFT JOIN loops ON loops.id=asking.loop_id
		`+where+`
		ORDER BY request.created_at DESC, request.rowid DESC, asked.rowid, asking.asked_at, asking.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*store.EgressRequest{}
	for rows.Next() {
		var request store.EgressRequest
		var host store.EgressRequestHost
		var asking store.EgressRequestLoop
		if err := rows.Scan(&request.ID, &request.CreatedAt, &request.Version, &request.State,
			&request.Team, &host.Host, &host.State, &host.DecidedAt, &host.DecidedBy, &host.AllowedFor, &host.Note,
			&asking.LoopID, &asking.Name, &asking.Reason, &asking.AskedAt, &asking.WithdrawnAt, &asking.ToldAt); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != request.ID {
			out = append(out, &request)
		}
		last := out[len(out)-1]
		if len(last.Hosts) == 0 || last.Hosts[len(last.Hosts)-1].Host != host.Host {
			last.Hosts = append(last.Hosts, host)
		}
		loops := &last.Hosts[len(last.Hosts)-1].Loops
		*loops = append(*loops, asking)
	}
	return out, rows.Err()
}

func getEgressRequest(ctx context.Context, from queryer, id string) (*store.EgressRequest, error) {
	found, err := readEgressRequests(ctx, from, `WHERE request.id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, store.ErrNotFound
	}
	return found[0], nil
}

func (table egressRequests) Get(ctx context.Context, id string) (*store.EgressRequest, error) {
	return getEgressRequest(ctx, table.db, id)
}

func (table egressRequests) List(ctx context.Context, state string) ([]*store.EgressRequest, error) {
	return readEgressRequests(ctx, table.db, `WHERE ?1='' OR `+egressRequestState+`=?1`, state)
}

func (table egressRequests) Ask(ctx context.Context, ask store.EgressAsk) ([]store.EgressAskOutcome, error) {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	asking, err := readAskingLoop(ctx, tx, ask.LoopID)
	if err != nil {
		return nil, err
	}
	waiting, err := pendingEgressRequests(ctx, tx, ask.LoopID)
	if err != nil {
		return nil, err
	}

	created := "egress_" + rand.Text()
	outcomes := make([]store.EgressAskOutcome, 0, len(ask.Hosts))
	var adds []store.EgressAskOutcome // what the ask would write
	for _, host := range ask.Hosts {
		outcome, isNew, err := egressAskOutcome(ctx, tx, asking, host)
		if err != nil {
			return nil, err
		}
		if outcome.Outcome == store.EgressAskCreated {
			outcome.RequestID = created
		}
		if isNew {
			adds = append(adds, outcome)
			waiting[outcome.RequestID] = true
		}
		outcomes = append(outcomes, outcome)
	}
	if len(adds) == 0 {
		return outcomes, nil
	}
	if len(waiting) > store.MaxPendingEgressRequests {
		return tooManyPending(outcomes, adds), nil
	}

	if slices.ContainsFunc(adds, func(add store.EgressAskOutcome) bool { return add.RequestID == created }) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO egress_requests (id, created_at, made_by) VALUES (?,?,?)`, created, ask.At, ask.LoopID); err != nil {
			return nil, err
		}
	}
	if err := addEgressAsks(ctx, tx, asking, adds, ask); err != nil {
		return nil, err
	}
	return outcomes, tx.Commit()
}

func (table egressRequests) Change(ctx context.Context, id string, ask store.EgressAsk) ([]store.EgressAskOutcome, error) {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	asking, err := readAskingLoop(ctx, tx, ask.LoopID)
	if err != nil {
		return nil, err
	}
	request, err := getEgressRequest(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	// a loop that changed team took back only what was not allowed, so what
	// is left of its asks there gives it no part in the team's request
	if asking.team != request.Team || !request.AskedBy(ask.LoopID) {
		return nil, store.ErrNotFound
	}
	if request.State != store.EgressRequestPending {
		return nil, store.ErrEgressRequestDecided
	}

	// the loop's own part: each host it waits for here, with its reason
	reasons := map[string]string{}
	waitingHere := 0
	for _, host := range request.Hosts {
		if host.State != store.EgressRequestPending {
			continue
		}
		waitingHere++
		for _, part := range host.Loops {
			if part.LoopID == ask.LoopID && part.WithdrawnAt == 0 {
				reasons[host.Host] = part.Reason
			}
		}
	}
	outcomes := make([]store.EgressAskOutcome, 0, len(ask.Hosts)+len(reasons))
	var adds []store.EgressAskOutcome
	altered := false
	for _, host := range ask.Hosts {
		if reason, asked := reasons[host.Host]; asked {
			altered = altered || reason != ask.Reason
			outcomes = append(outcomes, store.EgressAskOutcome{Host: host.Host, Outcome: store.EgressAskKept, RequestID: id})
			continue
		}
		outcome, isNew, err := egressAskOutcome(ctx, tx, asking, host)
		if err != nil {
			return nil, err
		}
		if outcome.Outcome == store.EgressAskCreated {
			outcome.RequestID = id
			waitingHere++
		}
		if isNew {
			adds = append(adds, outcome)
			altered = altered || outcome.RequestID == id
		}
		outcomes = append(outcomes, outcome)
	}
	created := slices.ContainsFunc(adds, func(add store.EgressAskOutcome) bool { return add.Outcome == store.EgressAskCreated })
	if created {
		var maker string
		if err := tx.QueryRowContext(ctx, `SELECT made_by FROM egress_requests WHERE id=?`, id).Scan(&maker); err != nil {
			return nil, err
		}
		if maker != ask.LoopID {
			return nil, store.ErrEgressRequestNotMaker
		}
	}

	var gone []string // the hosts no loop would ask for any more
	var takenBack []store.EgressAskOutcome
	for _, host := range request.Hosts {
		if _, asked := reasons[host.Host]; !asked || slices.ContainsFunc(ask.Hosts, func(kept store.EgressAskHost) bool { return kept.Host == host.Host }) {
			continue
		}
		takenBack = append(takenBack, store.EgressAskOutcome{Host: host.Host, Outcome: store.EgressAskTakenBack, RequestID: id})
		if !slices.ContainsFunc(host.Loops, func(part store.EgressRequestLoop) bool { return part.LoopID != ask.LoopID && part.WithdrawnAt == 0 }) {
			gone = append(gone, host.Host)
			waitingHere--
		}
	}
	if created && waitingHere > store.MaxEgressRequestHosts {
		return nil, store.ErrEgressRequestFull
	}
	waiting, err := pendingEgressRequests(ctx, tx, ask.LoopID)
	if err != nil {
		return nil, err
	}
	if len(takenBack) == len(reasons) {
		delete(waiting, id)
	}
	for _, add := range adds {
		waiting[add.RequestID] = true
	}
	if len(adds) > 0 && len(waiting) > store.MaxPendingEgressRequests {
		return tooManyPending(outcomes, adds), nil
	}

	if len(gone) == len(request.Hosts) && !created {
		// nothing would be left to show, so the request keeps what it held
		err = withdrawEgressRequest(ctx, tx, id, ask)
	} else {
		err = takeBackEgressAsks(ctx, tx, id, ask, takenBack)
	}
	if err != nil {
		return nil, err
	}
	if err := addEgressAsks(ctx, tx, asking, adds, ask); err != nil {
		return nil, err
	}
	if altered || len(takenBack) > 0 {
		// the hosts it kept are asked for as of now too, so the ask reads as one
		if _, err := tx.ExecContext(ctx, `UPDATE egress_request_loops SET reason=?1, asked_at=?2 WHERE request_id=?3 AND loop_id=?4 AND withdrawn_at=0
			AND host IN (SELECT host FROM egress_request_hosts WHERE request_id=?3 AND state='pending')`, ask.Reason, ask.At, id, ask.LoopID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE egress_requests SET version=version+1 WHERE id=?`, id); err != nil {
			return nil, err
		}
	}
	return append(outcomes, takenBack...), tx.Commit()
}

// withdrawEgressRequest takes back a request whose every host the loop
// alone asks for. It did so itself, so it is not told of it later.
func withdrawEgressRequest(ctx context.Context, tx *sql.Tx, id string, ask store.EgressAsk) error {
	if _, err := tx.ExecContext(ctx, `UPDATE egress_request_loops SET withdrawn_at=?1, told_at=?1 WHERE request_id=?2 AND loop_id=?3 AND withdrawn_at=0`,
		ask.At, id, ask.LoopID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='withdrawn', decided_at=? WHERE request_id=? AND state='pending'`, ask.At, id)
	return err
}

// takeBackEgressAsks takes the loop's part out of hosts of the request, and
// each host out of it that no loop then asks for.
func takeBackEgressAsks(ctx context.Context, tx *sql.Tx, id string, ask store.EgressAsk, takenBack []store.EgressAskOutcome) error {
	for _, taken := range takenBack {
		if _, err := tx.ExecContext(ctx, `DELETE FROM egress_request_loops WHERE request_id=? AND host=? AND loop_id=?`, id, taken.Host, ask.LoopID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM egress_request_hosts WHERE request_id=?1 AND host=?2
			AND NOT EXISTS (SELECT 1 FROM egress_request_loops WHERE request_id=?1 AND host=?2)`, id, taken.Host); err != nil {
			return err
		}
		// one that a loop left before stays, withdrawn, until it is told so
		if _, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='withdrawn', decided_at=?3 WHERE request_id=?1 AND host=?2
			AND NOT EXISTS (SELECT 1 FROM egress_request_loops WHERE request_id=?1 AND host=?2 AND withdrawn_at=0)`, id, taken.Host, ask.At); err != nil {
			return err
		}
	}
	return nil
}

// askingLoop is the loop an ask is from, as it is now.
type askingLoop struct{ id, name, team string }

func readAskingLoop(ctx context.Context, tx *sql.Tx, id string) (askingLoop, error) {
	asking := askingLoop{id: id}
	err := tx.QueryRowContext(ctx, `SELECT name, COALESCE(team, '') FROM loops WHERE id=?`, id).Scan(&asking.name, &asking.team)
	if errors.Is(err, sql.ErrNoRows) {
		return asking, store.ErrNotFound
	}
	return asking, err
}

// tooManyPending is outcomes for an ask that is not written: each of adds
// comes to nothing.
func tooManyPending(outcomes, adds []store.EgressAskOutcome) []store.EgressAskOutcome {
	for i := range outcomes {
		if slices.Contains(adds, outcomes[i]) {
			outcomes[i] = store.EgressAskOutcome{Host: outcomes[i].Host, Outcome: store.EgressAskTooManyPending}
		}
	}
	return outcomes
}

// addEgressAsks writes the loop's ask for each host of adds into the request
// it names, which is there by now.
func addEgressAsks(ctx context.Context, tx *sql.Tx, asking askingLoop, adds []store.EgressAskOutcome, ask store.EgressAsk) error {
	for _, add := range adds {
		if add.Outcome == store.EgressAskCreated {
			// a changed request can hold the host already, decided or
			// withdrawn, and asks for it anew
			if _, err := tx.ExecContext(ctx, `INSERT INTO egress_request_hosts (request_id, host, team) VALUES (?,?,NULLIF(?, ''))
				ON CONFLICT (request_id, host) DO UPDATE SET state='pending', decided_at=0, decided_by='', allowed_for='', note='', listed=0`,
				add.RequestID, add.Host, asking.team); err != nil {
				return err
			}
		}
		// a loop that left the team and came back asks anew
		if _, err := tx.ExecContext(ctx, `INSERT INTO egress_request_loops (request_id, host, loop_id, loop_name, reason, asked_at) VALUES (?,?,?,?,?,?)
			ON CONFLICT (request_id, host, loop_id) DO UPDATE SET reason=excluded.reason, asked_at=excluded.asked_at, withdrawn_at=0, told_at=0`,
			add.RequestID, add.Host, asking.id, asking.name, ask.Reason, ask.At); err != nil {
			return err
		}
	}
	return nil
}

// pendingEgressRequests is the requests that hold a host the loop waits for.
func pendingEgressRequests(ctx context.Context, tx *sql.Tx, loopID string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT request_id FROM egress_request_loops JOIN egress_request_hosts USING (request_id, host)
		WHERE loop_id=? AND withdrawn_at=0 AND state='pending'`, loopID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	waiting := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		waiting[id] = true
	}
	return waiting, rows.Err()
}

// egressAskOutcome is what the loop's ask for one host comes to, before
// anything is written. isNew is false for a host it is already answered on
// or already waits for: its reason stays the one an admin may have read.
func egressAskOutcome(ctx context.Context, tx *sql.Tx, asking askingLoop, ask store.EgressAskHost) (outcome store.EgressAskOutcome, isNew bool, err error) {
	outcome = store.EgressAskOutcome{Host: ask.Host, Outcome: store.EgressAskRejectedBefore}
	overlapping, err := json.Marshal(ask.Overlapping)
	if err != nil {
		return outcome, false, err
	}
	// A rejection was for the team's loops as they were: one the loop left
	// behind by changing team no longer answers for it.
	err = tx.QueryRowContext(ctx, `SELECT request_id, note FROM egress_request_hosts JOIN egress_request_loops USING (request_id, host)
		WHERE (host=?1 OR host IN (SELECT value FROM json_each(?2))) AND state='rejected' AND loop_id=?3 AND withdrawn_at=0
		ORDER BY host<>?1, decided_at DESC LIMIT 1`, ask.Host, string(overlapping), asking.id).Scan(&outcome.RequestID, &outcome.Note)
	if !errors.Is(err, sql.ErrNoRows) {
		return outcome, false, err
	}
	var asks bool
	err = tx.QueryRowContext(ctx, `SELECT request_id, EXISTS (SELECT 1 FROM egress_request_loops AS asking
			WHERE asking.request_id=pending.request_id AND asking.host=pending.host AND loop_id=? AND withdrawn_at=0)
		FROM egress_request_hosts AS pending WHERE host=? AND state='pending' AND COALESCE(team, '')=?`,
		asking.id, ask.Host, asking.team).Scan(&outcome.RequestID, &asks)
	if errors.Is(err, sql.ErrNoRows) {
		outcome.Outcome = store.EgressAskCreated
		return outcome, true, nil
	}
	outcome.Outcome = store.EgressAskJoined
	return outcome, !asks, err
}

// change runs decide on each host a decision is about, in one transaction,
// once the request is in one of the states it can be decided from and is
// still what the decision was made on.
func (table egressRequests) change(ctx context.Context, id string, decision store.EgressDecision, from []string, decide func(tx *sql.Tx, team, host string) error) error {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	request, err := getEgressRequest(ctx, tx, id)
	if err != nil {
		return err
	}
	if !slices.Contains(from, request.State) {
		return store.ErrEgressRequestDecided
	}
	if decision.Version != request.Version && (decision.Version != 0 || len(request.Hosts) > 1 || request.Version > 1) {
		return store.ErrEgressRequestChanged
	}
	hosts := request.ToDecide()
	if len(hosts) == 0 {
		return store.ErrEgressRequestNoLoop
	}
	if len(decision.Covered) > 0 && !slices.Equal(hosts, decision.Hosts) {
		return store.ErrEgressRequestChanged
	}
	for _, ref := range hosts {
		if err := decide(tx, request.Team, ref.Host); err != nil {
			return err
		}
		// a new outcome is news to every loop that still asks
		if _, err := tx.ExecContext(ctx, `UPDATE egress_request_loops SET told_at=0 WHERE request_id=? AND host=? AND withdrawn_at=0`, id, ref.Host); err != nil {
			return err
		}
	}
	// a rejected host no loop asks for any more would hold the request in
	// that state once the others are taken up again
	for _, host := range request.Hosts {
		if host.State != store.EgressRequestRejected || host.Asked() {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='withdrawn', decided_by='', note='' WHERE request_id=? AND host=?`, id, host.Host); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (table egressRequests) Allow(ctx context.Context, id string, decision store.EgressDecision) error {
	return table.change(ctx, id, decision, []string{store.EgressRequestPending, store.EgressRequestRejected}, func(tx *sql.Tx, team, host string) error {
		if decision.For == store.EgressForTeam && team == "" {
			return store.ErrEgressRequestNoTeam
		}
		if decision.For == store.EgressForHub {
			team = ""
		}
		if err := listEgressHost(ctx, tx, team, host, decision.At); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='allowed', decided_at=?, decided_by=?, allowed_for=?, note='', listed=1
			WHERE request_id=? AND host=?`, decision.At, decision.By, decision.For, id, host); err != nil {
			return err
		}
		return coverEgressRequests(ctx, tx, decision.Covered, decision)
	})
}

// listEgressHost adds host to the team's list, or the hub's for "", unless
// it is there.
func listEgressHost(ctx context.Context, tx *sql.Tx, team, host string, at int64) error {
	var hosts store.EgressHosts
	if team == "" {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, store.SettingEgressHosts).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if err := json.Unmarshal([]byte(raw), &hosts); err != nil {
				return err
			}
		}
	} else {
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT egress_hosts FROM teams WHERE name=?`, team).Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &hosts.Hosts); err != nil {
			return err
		}
	}
	if slices.Contains(hosts.Hosts, host) {
		return nil
	}
	hosts.Hosts, hosts.ChangedAt = append(hosts.Hosts, host), at
	if team != "" {
		raw, err := json.Marshal(hosts.Hosts)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE teams SET egress_hosts=?, egress_changed_at=? WHERE name=?`, string(raw), at, team)
		return err
	}
	raw, err := json.Marshal(hosts)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, store.SettingEgressHosts, string(raw))
	return err
}

// coverEgressRequests marks the pending hosts among refs allowed by
// decision, which put none of them on a list.
func coverEgressRequests(ctx context.Context, tx *sql.Tx, refs []store.EgressHostRef, decision store.EgressDecision) error {
	for _, ref := range refs {
		if _, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='allowed', decided_at=?, decided_by=?, allowed_for=?
			WHERE request_id=? AND host=? AND state='pending'`, decision.At, decision.By, decision.For, ref.RequestID, ref.Host); err != nil {
			return err
		}
	}
	return nil
}

func (table egressRequests) Cover(ctx context.Context, refs []store.EgressHostRef, decision store.EgressDecision) error {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := coverEgressRequests(ctx, tx, refs, decision); err != nil {
		return err
	}
	return tx.Commit()
}

func (table egressRequests) Reject(ctx context.Context, id string, decision store.EgressDecision) error {
	return table.change(ctx, id, decision, []string{store.EgressRequestPending}, func(tx *sql.Tx, _, host string) error {
		_, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='rejected', decided_at=?, decided_by=?, note=? WHERE request_id=? AND host=?`,
			decision.At, decision.By, decision.Note, id, host)
		return err
	})
}

func (table egressRequests) Reopen(ctx context.Context, id string) error {
	request, err := table.Get(ctx, id)
	if err != nil {
		return err
	}
	return table.change(ctx, id, store.EgressDecision{Version: request.Version}, []string{store.EgressRequestRejected}, func(tx *sql.Tx, _, host string) error {
		_, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='pending', decided_at=0, decided_by='', note='' WHERE request_id=? AND host=?`, id, host)
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return store.ErrDuplicate
		}
		return err
	})
}

// egressOutcomeAt is when one loop's ask for a host came to what it is:
// when the loop left it, or when the host was decided.
const egressOutcomeAt = `CASE WHEN withdrawn_at>0 THEN withdrawn_at ELSE (SELECT decided_at FROM egress_request_hosts AS asked
	WHERE asked.request_id=egress_request_loops.request_id AND asked.host=egress_request_loops.host) END`

func (table egressRequests) Untold(ctx context.Context, loopID string) ([]store.EgressOutcome, error) {
	rows, err := table.db.QueryContext(ctx, `SELECT request_id, host, state, decided_by, note, withdrawn_at, `+egressOutcomeAt+` AS outcome_at
		FROM egress_request_loops JOIN egress_request_hosts USING (request_id, host)
		WHERE loop_id=? AND told_at=0 AND (withdrawn_at>0 OR state IN ('allowed', 'rejected'))
		ORDER BY outcome_at, asked_at, egress_request_loops.rowid`, loopID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var outcomes []store.EgressOutcome
	for rows.Next() {
		var outcome store.EgressOutcome
		var withdrawnAt int64
		if err := rows.Scan(&outcome.RequestID, &outcome.Host, &outcome.State, &outcome.By, &outcome.Note, &withdrawnAt, &outcome.At); err != nil {
			return nil, err
		}
		if withdrawnAt > 0 {
			outcome.State, outcome.By, outcome.Note = store.EgressRequestWithdrawn, "", ""
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes, rows.Err()
}

func (table egressRequests) MarkTold(ctx context.Context, loopID string, outcomes []store.EgressOutcome, at int64) error {
	for _, outcome := range outcomes {
		if _, err := table.db.ExecContext(ctx, `UPDATE egress_request_loops SET told_at=?
			WHERE request_id=? AND host=? AND loop_id=? AND `+egressOutcomeAt+`=?`, at, outcome.RequestID, outcome.Host, loopID, outcome.At); err != nil {
			return err
		}
	}
	return nil
}

// egressListWhere picks the requests that put a host on the team's list, or
// the hub's for "", ?1.
const egressListWhere = `listed=1 AND ((?1='' AND allowed_for='hub') OR (?1<>'' AND allowed_for='team' AND team=?1))`

func (table egressRequests) Sources(ctx context.Context, team string) (map[string]string, error) {
	rows, err := table.db.QueryContext(ctx, `SELECT host, request_id FROM egress_request_hosts WHERE `+egressListWhere+` ORDER BY decided_at`, team)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := map[string]string{}
	for rows.Next() {
		var host, id string
		if err := rows.Scan(&host, &id); err != nil {
			return nil, err
		}
		sources[host] = id
	}
	return sources, rows.Err()
}

func (table egressRequests) Unlist(ctx context.Context, team string, hosts []string) error {
	for _, host := range hosts {
		if _, err := table.db.ExecContext(ctx, `UPDATE egress_request_hosts SET listed=0 WHERE `+egressListWhere+` AND host=?2`, team, host); err != nil {
			return err
		}
	}
	return nil
}

// withdrawEgressAsks takes back what the loops loopWhere picks still ask
// for, as they leave their team or the hub, and withdraws each pending host
// no loop asks for any more. A rejection stops answering for them.
func withdrawEgressAsks(ctx context.Context, tx *sql.Tx, at int64, loopWhere string, args ...any) error {
	if _, err := tx.ExecContext(ctx, `UPDATE egress_request_loops SET withdrawn_at=?
		WHERE withdrawn_at=0 AND EXISTS (SELECT 1 FROM egress_request_hosts AS asked WHERE asked.request_id=egress_request_loops.request_id
			AND asked.host=egress_request_loops.host AND state IN ('pending', 'rejected'))
		AND loop_id IN (SELECT id FROM loops WHERE `+loopWhere+`)`, append([]any{at}, args...)...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE egress_request_hosts SET state='withdrawn', decided_at=? WHERE state='pending' AND NOT EXISTS (
		SELECT 1 FROM egress_request_loops AS asking WHERE asking.request_id=egress_request_hosts.request_id
			AND asking.host=egress_request_hosts.host AND withdrawn_at=0)`, at)
	return err
}
