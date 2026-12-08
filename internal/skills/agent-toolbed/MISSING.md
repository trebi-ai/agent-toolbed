# A missing tool

A missing command has one of four cases. To find the case, run:

```bash
agent-toolbed which <cmd> --json
```

The `status` field tells the case:

- `present`: the command is on this machine. Use it.
- `missing`: a layer declares the tool, and the lock has a source. The first call installs it.
- `no_source`: a layer declares the tool, but the lock has no source for this machine.
- `not_declared`: no layer declares the tool.
- `mismatch` or `two_copies`: the command is here, but the version differs from the lock. Read [VERSIONS.md](VERSIONS.md).

## 1. Declared, with a source in user space

The first call of the command installs the exact version from the lock and checks the sha256. It prints one line on stderr, then runs the command:

```text
agent-toolbed: installing jq 1.7.1 from aqua (jqlang/jq) · sha256 ✓ · 1.1 MB
```

To install all the declared tools at once, run `agent-toolbed sync`.

## 2. Declared, only a system manager has it

Homebrew needs no root, so it installs the tool. Its version can be only close to the lock. apt, dnf, apk and pacman need root. Then the call prints the command and exits 127:

```text
agent-toolbed: imagemagick needs apt, and agent-toolbed does not run sudo. Run:
  sudo apt-get install -y imagemagick
```

Show this command to the user. Do not run sudo.

## 3. Declared, no source for this machine

The call prints the command that adds a source, and exits 127:

```text
agent-toolbed: rbw is not on this machine: no source for linux-amd64: run `agent-toolbed add rbw --from <source>`
```

Ask the user for a source, for example `cargo:rbw` or `github:owner/repo`. Then run `agent-toolbed add rbw --from <source>`.

## 4. Not declared

Nothing installs. The shell hint tells where the managers of this machine have the tool:

```text
ffmpeg is not in your toolbed. Found: aqua (none), brew ffmpeg 7.1
  agent-toolbed add ffmpeg && agent-toolbed sync
```

Ask the user: "Add ffmpeg to your tools?" When the user agrees, run `agent-toolbed add ffmpeg`. When the tool is only for one repository, add `--project-file`.
