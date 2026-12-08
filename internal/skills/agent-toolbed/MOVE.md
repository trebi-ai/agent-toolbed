# Move tools and state

The config `toolbed.yaml` and the lock `toolbed.lock` tell another machine which tools to install and which version of each. They hold no local path. The state of a tool (logins, connections, local data) stays in the folder of the tool. A tool entry names that folder, for example `state: {path: ~/.sling, skip: [bin, logs]}`.

## Rules for agents

- The state file holds logins and secrets. Do not print it, do not open it, and do not read the files in it.
- Send the state file only over a private channel, for example `scp` or `ssh` to a machine of the user. Do not attach it to a ticket, a chat, or a public place.
- Do not run a login command (for example `gh auth login`) for the user without asking first.

## Move the tools and their state

1. On the old machine, show the plan first. It lists each state folder, its size, the skipped paths, and the logins that do not move:

```bash
agent-toolbed state pack --needs .agent-toolbed.yaml --dry-run
```

2. Pack the state. Without `--needs`, the pack takes each declared tool. Name tools to pack only those:

```bash
agent-toolbed state pack --needs .agent-toolbed.yaml -o tools-state.tgz
```

The file has mode 0600. Above 1 GB, the command asks first; `--yes` answers yes. To send the file over ssh with no copy on disk, use `-o -`:

```bash
agent-toolbed state pack --needs .agent-toolbed.yaml -o - | ssh newmachine agent-toolbed state unpack -
```

3. Copy the file to the new machine over a private channel.
4. On the new machine, unpack it, then install the tools of the lock:

```bash
agent-toolbed state unpack tools-state.tgz
agent-toolbed sync --locked
```

`state unpack --dry-run` reads the file and tells what changes, and writes nothing. Unpack writes each folder to the same `~/…` path. It keeps the other files of a folder that exists. It copies each file that it changes to `~/.agent-toolbed/backups/<time>/state/` first. A file that is newer on the new machine stays; `--overwrite-newer` replaces it. Unpack adds the lock entries that the new lock does not have, and never changes an entry that is there. It prints `lock differs` for a tool with another version; run `agent-toolbed pin` or `sync` for it.

5. Do the last lines that unpack prints: `Next: agent-toolbed sync --locked …`, and a `Then:` line for each login, for example `gh auth login`. Ask the user before each login.

## Logins that do not move

Some tools keep a login in the keychain of the system, not in their folder. For example, `gh` keeps its token in the macOS keychain. A folder copy does not move it. The pack names these logins, and the user logs in again on the new machine.

## Another system

A pack from macOS to Linux unpacks to the same `~/…` path. Some tools read another folder on another system. Unpack then prints `packed on darwin: check that <tool> reads <path> on linux`. Move the folder by hand when the tool reads another path.

## Move only the tools

Copy `~/.agent-toolbed/toolbed.yaml` and `~/.agent-toolbed/toolbed.lock` to the new machine, for example with a dotfiles repository. Then run `agent-toolbed setup` and `agent-toolbed sync --locked`. A repository lists its tools in `.agent-toolbed.yaml`. That file travels with `git clone`, so the new machine gets those needs too. Run `agent-toolbed doctor` to check the result.
