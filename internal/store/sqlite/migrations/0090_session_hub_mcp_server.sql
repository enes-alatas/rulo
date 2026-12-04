-- The name the hub's own MCP server has in a session, so in its tools'
-- names (ADR-0074): a session keeps the name it was born with on every
-- resume, since its history calls its tools by it. Every session made
-- before this column was born under the old name, which the default gives
-- it; a session the hub mints from now on records its own.
ALTER TABLE sessions ADD COLUMN hub_mcp_server TEXT NOT NULL DEFAULT 'spool';
