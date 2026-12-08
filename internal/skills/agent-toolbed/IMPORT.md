# Import tools from session logs

Not built yet: `import`. This version does not have the command. Until it comes, add each tool with `agent-toolbed add <tool>`, after the user agrees.

The import reads the session logs of Claude and Codex, and finds the commands that your sessions ran. It groups them by the repository of the work folder. It never installs a tool.

## Recipe: import the Homebrew tools of the past 30 days

1. Find the tools:

```bash
agent-toolbed import --from brew --used-since 30d --by-project --json
```

2. Show the groups to the user:
   - yours: the tool ran in 3 or more projects. It goes to `tools:` in `toolbed.yaml`.
   - project: the tool ran in 1 or 2 projects. It goes to `tools:`, or to the repository file with `--project-file`.
   - base: git, python, go, coreutils. Ask one time if the user wants them.
   - ad-hoc: the tool ran in fewer than 3 sessions. It is not locked.
3. Ask the user which tools to add.
4. Add them:

```bash
agent-toolbed import --select jq,gh,sling --yes
```

## Flags

- `--from brew,go,cargo,npm,uv`: the managers to read.
- `--used-since 30d`: the time window.
- `--used-by claude,codex,shell`: the session logs to read.
- `--min-sessions N`: the fewest sessions for a tool.
- `--project-file`: write the project tools to the repository file.
