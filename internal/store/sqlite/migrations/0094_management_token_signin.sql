-- A management token an agent got by signing in (ADR-0067 item 8, #1944)
-- names the agent, as it called itself at registration, and the host its
-- approval was sent to, so the token list can mark it. Both are '' for a
-- token an admin minted.
ALTER TABLE management_tokens ADD COLUMN signin_agent TEXT NOT NULL DEFAULT '';
ALTER TABLE management_tokens ADD COLUMN signin_redirect_host TEXT NOT NULL DEFAULT '';
