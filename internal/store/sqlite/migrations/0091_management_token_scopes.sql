-- The scopes a management token was minted with (ADR-0067 item 7, #1909):
-- a comma-separated list of read, run, configure and credentials, in that
-- order, fixed at mint. '' is a token minted before scopes, which keeps the
-- first three tools and gains nothing.
ALTER TABLE management_tokens ADD COLUMN scopes TEXT NOT NULL DEFAULT '';
