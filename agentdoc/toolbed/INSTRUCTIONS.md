# Global instructions

Each harness reads one global instruction file: Claude Code `~/.claude/CLAUDE.md`, Codex `~/.codex/AGENTS.md`, Grok `~/.grok/AGENTS.md`, OpenCode `~/.config/opencode/AGENTS.md`, OMP `~/.omp/agent/AGENTS.md`, and Pi `~/.pi/agent/AGENTS.md`. Cursor has none. A top-level `instructions:` entry in `toolbed.yaml` keeps one copy of the rules of the user in `~/.toolbed/instructions/AGENTS.md`, and `toolbed sync` links each target harness file to that copy.

```yaml
instructions: own                      # or local:~/dotfiles/AGENTS.md, or github:owner/repo/path/AGENTS.md@ref
# or
instructions:
  from: own
  harnesses: [claude, codex, grok, opencode, omp, pi]   # default: each installed harness with a global file
```

- `own`: the copy is the file of the user in the toolbed home.
- `local:<path>`: the copy is a link to a file in the home of the user, for example in the dotfiles.
- `github:<owner>/<repo>[/<path>][@<ref>]`: `sync` fetches the file and locks its hash and commit in `toolbed.lock`. With no path, the source is `AGENTS.md` at the root of the repository.

## Commands

- Run `toolbed instructions` to see the source, the one copy, and the state of the file of each harness: `linked`, `missing`, `same`, `differs`, or `unsupported`. `--json` gives the `InstructionsStatus` shape.
- Run `toolbed instructions diff [harness]` to see the text change of each file that differs from the one copy. `Before` is the one copy, `After` is the harness file.
- Run `toolbed instructions import <harness>` to adopt the global instruction file of one harness as the one copy. It asks before it writes, backs up the config and the old copy under `<home>/backups/<time>/instructions/`, and sets `instructions: own` when the user file has no entry. Use `--yes` with no terminal, and `--dry-run` to see the change.
- Run `toolbed instructions set <source> [--harness ID]...` to set the source and the harnesses in the user file, then run the instruction step of sync. Run `toolbed instructions set --off` to remove the entry: each link becomes a plain file with the same text.

## Rules

- A file of the user with other text than the one copy always wins. Toolbed never overwrites it. The state is `differs`, the file stays, and `toolbed doctor` notes it with the fix `toolbed instructions diff <harness>`.
- A file with the same text as the copy becomes a link. The old file goes to `<home>/backups/<time>/`.
- When the entry goes, or when a harness leaves `harnesses:`, its link becomes a plain file again. `toolbed uninstall` does the same for each link, so each harness keeps its rules.
- Only the user file sets `instructions:`. An include and a product layer cannot: `toolbed doctor` notes it.
- Ask the user before you run `toolbed instructions import <harness>`. It replaces the one copy for each harness.
- On Windows, a file link needs a right that the user can lack. Toolbed then writes a copy in place of the link, and the next sync writes the copy again when the one copy changes.
