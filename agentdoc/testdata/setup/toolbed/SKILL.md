---
name: toolbed
description: Find, add and check the tools of this machine. Use when a command is not found, when a version differs from the lock, when the user asks to import or move tools, or before a session on a new machine.
---

# toolbed

The `toolbed` CLI holds the full skill text for its own version. This file is only a pointer.

Before you use `toolbed`, run the command for the task and follow its output. Do not work from memory.

| Task | Command |
|---|---|
| Guide: setup and the main commands | `toolbed skills toolbed` |
| toolbed.yaml and the repository file | `toolbed skills toolbed/CONFIG.md` |
| Import tools from session logs | `toolbed skills toolbed/IMPORT.md` |
| Global instructions | `toolbed skills toolbed/INSTRUCTIONS.md` |
| Logins | `toolbed skills toolbed/LOGINS.md` |
| Managers and manager files | `toolbed skills toolbed/MANAGERS.md` |
| A missing tool | `toolbed skills toolbed/MISSING.md` |
| Move tools and state | `toolbed skills toolbed/MOVE.md` |
| Send and receive a set of tools | `toolbed skills toolbed/SETS.md` |
| Skills | `toolbed skills toolbed/SKILLS.md` |
| Version mismatches and pin | `toolbed skills toolbed/VERSIONS.md` |

- Run `toolbed skills` to list all skills with their sub-files.
- A link such as `[<FILE>](<FILE>)` in the output means `toolbed skills toolbed/<FILE>`.
- If the `toolbed` command is not found, ask the user to install it.
