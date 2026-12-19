---
name: toolbed
description: Find, add and check the tools of this machine. Use when a command is not found, when a version differs from the lock, when the user asks to import or move tools, or before a session on a new machine.
---
# toolbed

toolbed is the ledger of the tools that the agents of this machine use. It records the tools that you need, the manager that installed each tool here, and the source that another machine uses to get the same version. It is not a package manager. Homebrew, apt, npm, cargo, go and the other managers keep their packages.

The folder `~/.toolbed/bin` is LAST on PATH. It holds a link to the one copy of each declared tool, or a stub that installs the tool at its first call. The copies of the user stay first on PATH.

## First steps

1. To learn where a command comes from, run `toolbed which <cmd> --json`.
2. To see all the declared tools and their versions, run `toolbed ls`.
3. To find problems, run `toolbed doctor`.

Each command takes `--json`. A command that writes takes `--dry-run`. Use `--dry-run` first when you are not sure.

To install the skill of a CLI into a skills folder, add the CLI with a skill source: `{command: [<cli>, skills, --setup, "{dir}"]}`. `--setup` writes a pointer skill that runs the CLI for the live text. `--export <dir>` writes the full text for an offline copy.

## Rules

- Do not install a tool with brew, apt, npm, pip or cargo yourself. The ledger then does not know the tool, and another machine does not get it.
- Never run sudo. When a tool needs root, show the `sudo` command to the user and stop.
- Ask the user before you run `toolbed add <tool>`. A new tool goes to every machine of the user.
- Ask the user before you run `toolbed pin <tool>`. A pin changes the lock for every machine.
- Do not edit `toolbed.lock` by hand.

## When a command is not found

Exit code 127 means that the command is not on this machine and nothing installed it. Read [MISSING.md](MISSING.md).

## When a version differs from the lock

A line such as "jq is 1.8.0 here, the lock says 1.7.1" is a version mismatch. Read [VERSIONS.md](VERSIONS.md).

## Other tasks

- Import the tools that your sessions used: [IMPORT.md](IMPORT.md).
- Move tools and their state to a new machine: [MOVE.md](MOVE.md).
- Logins, their three kinds, and where each secret lives: [LOGINS.md](LOGINS.md).
- Send or receive a set of tools: [SETS.md](SETS.md).
- Managers and manager files: [MANAGERS.md](MANAGERS.md).
- Skills, their links, trust, diff and pin: [SKILLS.md](SKILLS.md).
- The global instructions of the harnesses, their one copy and sources: [INSTRUCTIONS.md](INSTRUCTIONS.md).
- The config, the repository file, the lock, the home and the harness hooks: [CONFIG.md](CONFIG.md).

## Run a command with the tools on PATH

When the tools are not on your PATH, run the command through toolbed:

```bash
toolbed exec -- <cmd> [args...]
toolbed exec --strict --needs .toolbed.yaml -- <cmd>
```

`--strict` gives a PATH with only the declared tools and the system folders.
