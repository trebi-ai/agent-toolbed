# Skills

A tool entry can have a `skills:` part. The four sources are the skill standard of a CLI (`command`), a git folder (`github:`), an own copy (`own`), and a local folder (`local:`). One copy of each skill lives in `~/.toolbed/skills/<name>/`, and the lock keeps its content hash.

- Run `toolbed skills ls` to see each skill, its source, its harnesses, and its status. Add `--project` for the skills of the repository of the work folder, `--harness ID` for one harness, or `--all` for the entries that toolbed does not manage.
- Run `toolbed skills scan` to group the skill entries in each harness folder. It changes no file. Add `--project` for the skills of the repository of the work folder, or `--record` to save the entry kinds for `doctor`.
- Run `toolbed import --from harnesses` to adopt the entries of the skill folders. It merges copies into one store copy, turns a pointer skill into a command source when the CLI gives the setup skill, keeps a link to a folder outside the harness folders as a local source, asks about a conflict and a skill of one harness, shows a plan, makes a backup, and puts back links. `--select` limits the names and `--dry-run` writes nothing.
- Run `toolbed skills undo <stamp>` to put back the entries before an import and remove the links and store copies that the import made. It restores the config and the lock only when they did not change after the import. With no stamp it lists the backups.
- Run `toolbed which skill <name>` to see where a skill is declared and each harness folder that holds an entry with that name.
- Run `toolbed diff <tool> --skill` to show the text change of a skill since the lock. Run `toolbed pin <tool>` to move the lock to the fresh hash and the local version, after the user agrees.
- Run `toolbed trust` to record the trust of the skills and the tool sources that a repository asks for, and `toolbed trust --revoke` to remove it. Ask the user before you run it.
- Run `toolbed add <tool>` to add a tool. It probes the first command for the skill standard and asks before it writes the `--setup` line. Use `--skills SOURCE` or `--no-skills` to choose the answer.
- `toolbed doctor` checks the skills in its own area. It notes a new skill folder that the last scan, import, or undo did not record. `toolbed sync` places each skill in the smallest set of skill folders of the installed harnesses. An entry of the user always wins. Toolbed never touches a harness-owned entry, a product skill folder, or an entry of the user that the user leaves unmanaged.
