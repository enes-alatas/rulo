-- A team's extra egress hosts (ADR-0066, #1737): its docker loops reach
-- them on top of the built-in list and the hub's extra hosts. egress_hosts
-- is a JSON array of canonical entries in the order they were added, '[]'
-- for none; egress_changed_at is when it last changed, in Unix
-- milliseconds, 0 for never. They are columns of the team, so a rename
-- carries them and deleting the team deletes them.
ALTER TABLE teams ADD COLUMN egress_hosts TEXT NOT NULL DEFAULT '[]';
ALTER TABLE teams ADD COLUMN egress_changed_at INTEGER NOT NULL DEFAULT 0;
