# Version mismatches and pin

The lock keeps one version of each tool. A mismatch is a copy on this machine whose version the lock does not accept. An example: `brew upgrade himalaya` moves this machine to 3.0.0, and the lock keeps 1.2.0. agent-toolbed shows a mismatch. It never resolves a mismatch without the user.

## How close a version must be

`version_match` in `toolbed.yaml` tells how close the version on this machine must be:

- `exact`: the same version.
- `minor` (the default): the same major and minor number.
- `major`: the same major number.

A tool entry can set its own `version_match`.

## Where you see a mismatch

- At the start of a shell, one time for each change.
- At the start of a Claude session, each time, as a line such as:

```text
agent-toolbed: himalaya is 3.0.0 here, the lock says 1.2.0. Run: agent-toolbed pin himalaya (or pin --keep)
```

- In `agent-toolbed ls` (a note "! lock says 1.2.0") and in `agent-toolbed doctor`.

## What to do

Ask the user which version to keep. Then run one of these:

- `agent-toolbed pin <tool>`: follow this machine. The lock moves to the local version. Other machines get the new version at their next `sync`.
- `agent-toolbed pin <tool> --keep`: keep the locked version. The pinned mise installs it as a second copy, and the link in `~/.agent-toolbed/bin` points to it for strict runs. The shell of the user keeps its own copy first.

A tool with `source: system` cannot keep an old version, because a system manager gives only its current version.

## Folder pins win for runtimes

A file such as `.nvmrc`, `.node-version`, `.python-version`, `.ruby-version`, `.tool-versions` or `mise.toml` in a folder sets the runtime version for that folder. A folder pin wins over the lock. agent-toolbed shows it as a note, not as a mismatch.

## Collisions

`agent-toolbed doctor` shows these notes. It changes none of them:

- Two copies of a command on PATH: the first one runs.
- Two tools give one command: set `bins:` in one entry. Until then, the tool of the higher layer gets the link.
- Two builds of one version with a different `--version` output.
