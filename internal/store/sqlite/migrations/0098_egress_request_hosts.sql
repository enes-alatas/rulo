-- An egress request holds several hosts (#2072). What was a request of one
-- host becomes that request's one host, under the same id, so a link a loop
-- has sent still opens it.
ALTER TABLE egress_request_loops RENAME TO one_host_request_loops;
ALTER TABLE egress_requests RENAME TO one_host_requests;
DROP INDEX egress_requests_pending;
DROP INDEX egress_request_loops_loop;

-- version counts the changes to what the request asks for, so a decision
-- can say which one the admin read.
CREATE TABLE egress_requests (
    id         TEXT PRIMARY KEY,
    created_at INTEGER NOT NULL,
    version    INTEGER NOT NULL DEFAULT 1
);

-- One host of a request, and what an admin decided. host is the entry as a
-- list would store it, "host" or "host:port", and never changes. team is
-- whose list "for the team" means, NULL for loops in none; every host of a
-- request has the same one, kept here for the index below.
CREATE TABLE egress_request_hosts (
    request_id  TEXT NOT NULL REFERENCES egress_requests(id) ON DELETE CASCADE,
    host        TEXT NOT NULL,
    team        TEXT REFERENCES teams(name) ON UPDATE CASCADE ON DELETE SET NULL,
    state       TEXT NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending', 'allowed', 'rejected', 'withdrawn')),
    decided_at  INTEGER NOT NULL DEFAULT 0,
    decided_by  TEXT NOT NULL DEFAULT '',
    allowed_for TEXT NOT NULL DEFAULT '' CHECK (allowed_for IN ('', 'team', 'hub')),
    note        TEXT NOT NULL DEFAULT '',
    -- listed is 1 while the host this request put on a list is still there
    -- by it, so the list can say where the host came from.
    listed      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (request_id, host)
);

-- A second loop of the team asking for the same host joins it where it is
-- pending rather than asking an admin twice.
CREATE UNIQUE INDEX egress_request_hosts_pending ON egress_request_hosts (host, COALESCE(team, '')) WHERE state = 'pending';

-- Each loop that asks for a host, with its own reason. loop_name is what it
-- was called then, shown once the loop is gone. withdrawn_at is set when the
-- loop is deleted or changes team, told_at when it was last told the outcome.
CREATE TABLE egress_request_loops (
    request_id   TEXT NOT NULL,
    host         TEXT NOT NULL,
    loop_id      TEXT NOT NULL,
    loop_name    TEXT NOT NULL,
    reason       TEXT NOT NULL,
    asked_at     INTEGER NOT NULL,
    withdrawn_at INTEGER NOT NULL DEFAULT 0,
    told_at      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (request_id, host, loop_id),
    FOREIGN KEY (request_id, host) REFERENCES egress_request_hosts(request_id, host) ON DELETE CASCADE
);
CREATE INDEX egress_request_loops_loop ON egress_request_loops (loop_id);

INSERT INTO egress_requests (id, created_at)
    SELECT id, created_at FROM one_host_requests ORDER BY rowid;
INSERT INTO egress_request_hosts (request_id, host, team, state, decided_at, decided_by, allowed_for, note, listed)
    SELECT id, host, team, state, decided_at, decided_by, allowed_for, note, listed FROM one_host_requests ORDER BY rowid;
INSERT INTO egress_request_loops (request_id, host, loop_id, loop_name, reason, asked_at, withdrawn_at, told_at)
    SELECT request_id, host, loop_id, loop_name, reason, asked_at, withdrawn_at, told_at
    FROM one_host_request_loops JOIN one_host_requests ON id = request_id ORDER BY one_host_request_loops.rowid;

DROP TABLE one_host_request_loops;
DROP TABLE one_host_requests;
