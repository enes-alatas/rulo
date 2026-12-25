-- What docker loops ask to reach past the egress wall, and what an admin
-- decided (ADR-0028, #2043). A request changes no list by itself. host is
-- the entry as a list would store it, "host" or "host:port", and never
-- changes. team is whose list "for the team" means, NULL for loops in none.
CREATE TABLE egress_requests (
    id          TEXT PRIMARY KEY,
    host        TEXT NOT NULL,
    team        TEXT REFERENCES teams(name) ON UPDATE CASCADE ON DELETE SET NULL,
    state       TEXT NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending', 'allowed', 'rejected', 'withdrawn')),
    created_at  INTEGER NOT NULL,
    decided_at  INTEGER NOT NULL DEFAULT 0,
    decided_by  TEXT NOT NULL DEFAULT '',
    allowed_for TEXT NOT NULL DEFAULT '' CHECK (allowed_for IN ('', 'team', 'hub')),
    note        TEXT NOT NULL DEFAULT '',
    -- listed is 1 while the host this request put on a list is still there
    -- by it, so the list can say where the host came from.
    listed      INTEGER NOT NULL DEFAULT 0
);

-- A second loop of the team asking for the same host joins the pending
-- request rather than making another.
CREATE UNIQUE INDEX egress_requests_pending ON egress_requests (host, COALESCE(team, '')) WHERE state = 'pending';

-- Each loop that asks, with its own reason. loop_name is what it was called
-- then, shown once the loop is gone. withdrawn_at is set when the loop is
-- deleted or changes team, told_at when it was last told the outcome.
CREATE TABLE egress_request_loops (
    request_id   TEXT NOT NULL REFERENCES egress_requests(id) ON DELETE CASCADE,
    loop_id      TEXT NOT NULL,
    loop_name    TEXT NOT NULL,
    reason       TEXT NOT NULL,
    asked_at     INTEGER NOT NULL,
    withdrawn_at INTEGER NOT NULL DEFAULT 0,
    told_at      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (request_id, loop_id)
);
CREATE INDEX egress_request_loops_loop ON egress_request_loops (loop_id);
