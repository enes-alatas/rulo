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

const egressRequestCols = `id, host, COALESCE(team, ''), state, created_at, decided_at, decided_by, allowed_for, note`

// queryer is a database or a transaction on it.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func readEgressRequests(ctx context.Context, from queryer, where string, args ...any) ([]*store.EgressRequest, error) {
	rows, err := from.QueryContext(ctx, `SELECT `+egressRequestCols+` FROM egress_requests `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*store.EgressRequest{}
	for rows.Next() {
		var request store.EgressRequest
		if err := rows.Scan(&request.ID, &request.Host, &request.Team, &request.State, &request.CreatedAt,
			&request.DecidedAt, &request.DecidedBy, &request.AllowedFor, &request.Note); err != nil {
			return nil, err
		}
		out = append(out, &request)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // the one connection is needed for the loops
	for _, request := range out {
		if err := readEgressRequestLoops(ctx, from, request); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func readEgressRequestLoops(ctx context.Context, from queryer, request *store.EgressRequest) error {
	rows, err := from.QueryContext(ctx, `SELECT loop_id, COALESCE(loops.name, loop_name), reason, asked_at, withdrawn_at, told_at
		FROM egress_request_loops LEFT JOIN loops ON loops.id = loop_id
		WHERE request_id=? ORDER BY asked_at, egress_request_loops.rowid`, request.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var asking store.EgressRequestLoop
		if err := rows.Scan(&asking.LoopID, &asking.Name, &asking.Reason, &asking.AskedAt,
			&asking.WithdrawnAt, &asking.ToldAt); err != nil {
			return err
		}
		request.Loops = append(request.Loops, asking)
	}
	return rows.Err()
}

// oneEgressRequest is the first request where picks, or ErrNotFound.
func oneEgressRequest(ctx context.Context, from queryer, where string, args ...any) (*store.EgressRequest, error) {
	found, err := readEgressRequests(ctx, from, where+` LIMIT 1`, args...)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, store.ErrNotFound
	}
	return found[0], nil
}

func (table egressRequests) Get(ctx context.Context, id string) (*store.EgressRequest, error) {
	return oneEgressRequest(ctx, table.db, `WHERE id=?`, id)
}

func (table egressRequests) List(ctx context.Context, state string) ([]*store.EgressRequest, error) {
	return readEgressRequests(ctx, table.db, `WHERE ?1='' OR state=?1 ORDER BY created_at DESC, rowid DESC`, state)
}

func (table egressRequests) Ask(ctx context.Context, ask store.EgressAsk) (string, *store.EgressRequest, error) {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var name, team string
	err = tx.QueryRowContext(ctx, `SELECT name, COALESCE(team, '') FROM loops WHERE id=?`, ask.LoopID).Scan(&name, &team)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, store.ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}

	// A rejection was for the team's loops as they were: one the loop left
	// behind by changing team no longer answers for it.
	overlapping, err := json.Marshal(ask.Overlapping)
	if err != nil {
		return "", nil, err
	}
	rejected, err := oneEgressRequest(ctx, tx, `WHERE (host=?1 OR host IN (SELECT value FROM json_each(?2))) AND state='rejected'
		AND EXISTS (SELECT 1 FROM egress_request_loops WHERE request_id=id AND loop_id=?3 AND withdrawn_at=0)
		ORDER BY host<>?1, decided_at DESC`, ask.Host, string(overlapping), ask.LoopID)
	if err == nil {
		return store.EgressAskRejectedBefore, rejected, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", nil, err
	}

	outcome := store.EgressAskJoined
	pending, err := oneEgressRequest(ctx, tx, `WHERE host=? AND state='pending' AND COALESCE(team, '')=?`, ask.Host, team)
	switch {
	case errors.Is(err, store.ErrNotFound):
		outcome = store.EgressAskCreated
	case err != nil:
		return "", nil, err
	case slices.ContainsFunc(pending.Loops, func(asking store.EgressRequestLoop) bool {
		return asking.LoopID == ask.LoopID && asking.WithdrawnAt == 0
	}):
		return outcome, pending, nil // its reason stays the one an admin may have read
	}

	var waiting int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM egress_requests WHERE state='pending'
		AND EXISTS (SELECT 1 FROM egress_request_loops WHERE request_id=id AND loop_id=? AND withdrawn_at=0)`, ask.LoopID).
		Scan(&waiting); err != nil {
		return "", nil, err
	}
	if waiting >= store.MaxPendingEgressRequests {
		return store.EgressAskTooManyPending, nil, nil
	}

	id := "egress_" + rand.Text()
	if outcome == store.EgressAskJoined {
		id = pending.ID
	} else if _, err := tx.ExecContext(ctx, `INSERT INTO egress_requests (id, host, team, created_at) VALUES (?,?,NULLIF(?, ''),?)`,
		id, ask.Host, team, ask.At); err != nil {
		return "", nil, err
	}
	// a loop that left the team and came back asks anew
	if _, err := tx.ExecContext(ctx, `INSERT INTO egress_request_loops (request_id, loop_id, loop_name, reason, asked_at) VALUES (?,?,?,?,?)
		ON CONFLICT (request_id, loop_id) DO UPDATE SET reason=excluded.reason, asked_at=excluded.asked_at, withdrawn_at=0, told_at=0`,
		id, ask.LoopID, name, ask.Reason, ask.At); err != nil {
		return "", nil, err
	}
	request, err := oneEgressRequest(ctx, tx, `WHERE id=?`, id)
	if err != nil {
		return "", nil, err
	}
	return outcome, request, tx.Commit()
}

// change runs decide on the request in one transaction, once the request
// is in one of the states it can be decided from.
func (table egressRequests) change(ctx context.Context, id string, from []string, decide func(tx *sql.Tx, request *store.EgressRequest) error) error {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	request, err := oneEgressRequest(ctx, tx, `WHERE id=?`, id)
	if err != nil {
		return err
	}
	if !slices.Contains(from, request.State) {
		return store.ErrEgressRequestDecided
	}
	if !slices.ContainsFunc(request.Loops, func(asking store.EgressRequestLoop) bool { return asking.WithdrawnAt == 0 }) {
		return store.ErrEgressRequestNoLoop
	}
	if err := decide(tx, request); err != nil {
		return err
	}
	// a new outcome is news to every loop that still asks
	if _, err := tx.ExecContext(ctx, `UPDATE egress_request_loops SET told_at=0 WHERE request_id=? AND withdrawn_at=0`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (table egressRequests) Allow(ctx context.Context, id string, decision store.EgressDecision) error {
	return table.change(ctx, id, []string{store.EgressRequestPending, store.EgressRequestRejected}, func(tx *sql.Tx, request *store.EgressRequest) error {
		if decision.For == store.EgressForTeam && request.Team == "" {
			return store.ErrEgressRequestNoTeam
		}
		team := request.Team
		if decision.For == store.EgressForHub {
			team = ""
		}
		if err := listEgressHost(ctx, tx, team, request.Host, decision.At); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE egress_requests SET state='allowed', decided_at=?, decided_by=?, allowed_for=?, note='', listed=1 WHERE id=?`,
			decision.At, decision.By, decision.For, id); err != nil {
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

// coverEgressRequests marks the pending requests among ids allowed by
// decision, which listed no host of theirs.
func coverEgressRequests(ctx context.Context, tx *sql.Tx, ids []string, decision store.EgressDecision) error {
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE egress_requests SET state='allowed', decided_at=?, decided_by=?, allowed_for=?
			WHERE id=? AND state='pending'`, decision.At, decision.By, decision.For, id); err != nil {
			return err
		}
	}
	return nil
}

func (table egressRequests) Cover(ctx context.Context, ids []string, decision store.EgressDecision) error {
	tx, err := table.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := coverEgressRequests(ctx, tx, ids, decision); err != nil {
		return err
	}
	return tx.Commit()
}

func (table egressRequests) Reject(ctx context.Context, id string, decision store.EgressDecision) error {
	return table.change(ctx, id, []string{store.EgressRequestPending}, func(tx *sql.Tx, _ *store.EgressRequest) error {
		_, err := tx.ExecContext(ctx, `UPDATE egress_requests SET state='rejected', decided_at=?, decided_by=?, note=? WHERE id=?`,
			decision.At, decision.By, decision.Note, id)
		return err
	})
}

func (table egressRequests) Reopen(ctx context.Context, id string) error {
	return table.change(ctx, id, []string{store.EgressRequestRejected}, func(tx *sql.Tx, _ *store.EgressRequest) error {
		_, err := tx.ExecContext(ctx, `UPDATE egress_requests SET state='pending', decided_at=0, decided_by='', note='' WHERE id=?`, id)
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return store.ErrDuplicate
		}
		return err
	})
}

// egressOutcomeAt is when one loop's part in a request came to what it is:
// when the loop left it, or when it was decided.
const egressOutcomeAt = `CASE WHEN withdrawn_at>0 THEN withdrawn_at ELSE (SELECT decided_at FROM egress_requests WHERE id=request_id) END`

func (table egressRequests) Untold(ctx context.Context, loopID string) ([]store.EgressOutcome, error) {
	rows, err := table.db.QueryContext(ctx, `SELECT id, host, state, decided_by, note, withdrawn_at, `+egressOutcomeAt+` AS outcome_at
		FROM egress_request_loops JOIN egress_requests ON id=request_id
		WHERE loop_id=? AND told_at=0 AND (withdrawn_at>0 OR state IN ('allowed', 'rejected'))
		ORDER BY outcome_at, asked_at`, loopID)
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
			WHERE request_id=? AND loop_id=? AND `+egressOutcomeAt+`=?`, at, outcome.RequestID, loopID, outcome.At); err != nil {
			return err
		}
	}
	return nil
}

// egressListWhere picks the requests that put a host on the team's list, or
// the hub's for "", ?1.
const egressListWhere = `listed=1 AND ((?1='' AND allowed_for='hub') OR (?1<>'' AND allowed_for='team' AND team=?1))`

func (table egressRequests) Sources(ctx context.Context, team string) (map[string]string, error) {
	rows, err := table.db.QueryContext(ctx, `SELECT host, id FROM egress_requests WHERE `+egressListWhere+` ORDER BY decided_at`, team)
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
		if _, err := table.db.ExecContext(ctx, `UPDATE egress_requests SET listed=0 WHERE `+egressListWhere+` AND host=?2`, team, host); err != nil {
			return err
		}
	}
	return nil
}

// withdrawEgressAsks takes back what the loops loopWhere picks still ask
// for, as they leave their team or the hub, and withdraws each pending
// request no loop asks for any more. A rejection stops answering for them.
func withdrawEgressAsks(ctx context.Context, tx *sql.Tx, at int64, loopWhere string, args ...any) error {
	if _, err := tx.ExecContext(ctx, `UPDATE egress_request_loops SET withdrawn_at=?
		WHERE withdrawn_at=0 AND request_id IN (SELECT id FROM egress_requests WHERE state IN ('pending', 'rejected'))
		AND loop_id IN (SELECT id FROM loops WHERE `+loopWhere+`)`, append([]any{at}, args...)...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE egress_requests SET state='withdrawn', decided_at=? WHERE state='pending' AND NOT EXISTS (
		SELECT 1 FROM egress_request_loops WHERE request_id=egress_requests.id AND withdrawn_at=0)`, at)
	return err
}
