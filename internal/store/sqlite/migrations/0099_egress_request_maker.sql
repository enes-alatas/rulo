-- Which loop made an egress request (#2073). While it waits, that loop may
-- add hosts to it, and a teammate that joined may not. A request made before
-- this was made by the first loop to ask in it.
ALTER TABLE egress_requests ADD COLUMN made_by TEXT NOT NULL DEFAULT '';
UPDATE egress_requests SET made_by = COALESCE((SELECT loop_id FROM egress_request_loops
    WHERE request_id = egress_requests.id ORDER BY rowid LIMIT 1), '');
