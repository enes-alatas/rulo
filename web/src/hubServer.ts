// The hub's own MCP server, the one that carries send_message. A session the
// hub minted after the rename calls it rulo, and one minted before keeps
// spool until it ends (ADR-0074, D1). The room names it Rulo either way, and
// shows its tools by their own names, so no reader sees the key.
//
// Transcripts and figures keep the old key for as long as their history
// does, so the room keeps reading it.
// for good (ADR-0074)
const HUB_KEYS: readonly string[] = ['rulo', 'spool']

export const HUB_SERVER_LABEL = 'Rulo'

export function isHubServer(name: string): boolean {
  return HUB_KEYS.includes(name)
}

// The server's label in the room: Rulo for the hub's own, any other as named.
export function serverLabel(name: string): string {
  return isHubServer(name) ? HUB_SERVER_LABEL : name
}

// The tool's own name when the hub's server carries it (mcp__rulo__send_message
// reads send_message), or undefined for any other tool.
export function hubToolName(tool: string): string | undefined {
  for (const key of HUB_KEYS) {
    const prefix = `mcp__${key}__`
    if (tool.startsWith(prefix) && tool.length > prefix.length) return tool.slice(prefix.length)
  }
  return undefined
}
