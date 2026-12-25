-- The fixed wake times an operator set for a loop (ADR-0026, #1898).
-- loops.fixed_wakes is the list as JSON, '' for none. schedule.fixed_at is
-- when the next of them comes, 0 for none; next_tick_at stays the wake the
-- loop has without them, so an edit of either leaves the other alone.
ALTER TABLE loops ADD COLUMN fixed_wakes TEXT NOT NULL DEFAULT '';
ALTER TABLE schedule ADD COLUMN fixed_at INTEGER NOT NULL DEFAULT 0;
