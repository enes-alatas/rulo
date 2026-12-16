-- Events by time, across loops (#1914): a credential a management tool
-- call carried is masked in the events stored from just before the call
-- on, whichever loop made it (ADR-0067). Retention's DeleteBefore
-- reads the same column.
CREATE INDEX IF NOT EXISTS idx_events_ts ON events(ts);
