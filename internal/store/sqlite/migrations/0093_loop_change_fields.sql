-- What a change made through the management MCP says beyond who and
-- what (ADR-0067, #1912). fields is the settings an edit changed, by name
-- and never by value, comma-separated. note says why a loop a management
-- token created isn't owned by the token's owner on a surface, naming no
-- chat id. Both are '' for every other change.
ALTER TABLE loop_changes ADD COLUMN fields TEXT NOT NULL DEFAULT '';
ALTER TABLE loop_changes ADD COLUMN note TEXT NOT NULL DEFAULT '';
