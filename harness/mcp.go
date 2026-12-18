package harness

// MCPTargets gives the agent applications whose user MCP file the ledger
// writes, in a fixed order.
func MCPTargets() []ID { return []ID{Claude, ClaudeDesktop, Codex, OpenCode, Grok} }
