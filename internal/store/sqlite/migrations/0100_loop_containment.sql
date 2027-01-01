-- What a docker loop's workstation runs under (ADR-0077): 'standard' or
-- 'gvisor', and '' for a bare or cloud loop, which has none. Every docker
-- loop from before the choice runs in a plain container.
ALTER TABLE loops ADD COLUMN containment TEXT NOT NULL DEFAULT '';
UPDATE loops SET containment='standard' WHERE runtime='docker';
