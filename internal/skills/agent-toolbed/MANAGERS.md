# Managers and manager files

agent-toolbed reads the package managers of the machine. It does not replace them. For each copy of a command, it finds the manager that installed it. It checks this live and never stores it.

## Read and install

- Read: brew, apt, dnf, apk, pacman, nix, npm, pnpm, bun, uv, pipx, cargo, go, gem, mise and nvm. On Windows also winget, scoop and chocolatey. agent-toolbed finds the owner and the version of each copy.
- Install of an exact version: one pinned mise release, from a `github:`, `aqua:`, `go:`, `cargo:`, `npm:` or `pypi:` source. agent-toolbed downloads that mise into its own cache and checks its sha256. It never uses the mise of the user PATH.
- Install with a system manager: brew, winget and scoop install with no root. apt, dnf, apk and pacman need root, so agent-toolbed only prints their `sudo` command. chocolatey needs an admin terminal, so agent-toolbed only prints its `choco` command and exits 127. It never starts an admin process.

`agent-toolbed doctor` shows the managers of this machine.

## Manager files

A manager file is a YAML file. It tells how to detect the manager, how to list its packages, how to find the owner of a path, and how to install a package. The built-in files are part of the binary. A file in `~/.agent-toolbed/managers/` with the same name replaces a built-in file. A new name adds a manager.

A sample, a part of the built-in Homebrew file:

```yaml
name: brew
label: Homebrew
platforms: [darwin, linux]
kind: system
detect: brew --prefix
vars:
  prefix: {cmd: brew --prefix}
owner:
  path: ["{prefix}/Cellar/{name}/{version}/"]
list:
  cmd: brew info --json=v2 --installed
  parse: {format: json, items: formulae, name: name, version: installed.0.version}
bins: {path: "{prefix}/Cellar/{name}/{version}/bin/*"}
install: brew install {name}
pins_version: false
needs_root: false
```

More keys:

- `detect: {file: "{scoop}/apps"}`: the manager is there when the file or folder is there. A text value is a command.
- `pins_version`: `true` when `install` gives the version of `{version}`, `false` when it gives the newest version, `partial` when it gives the version only while the bucket or source still has it (scoop).
- `list.file`: the list command writes this file, and agent-toolbed parses the file, not stdout (winget export).
- `parse.format`: `json`, `lines`, `winget-export`, `scoop-apps` (the folders `<apps>/<name>/<version>` of `list.dirs`) or `pipe` (`name|version` lines of chocolatey).
- On Windows the owner patterns have no case, and `*` matches one path part.

## Windows

- A pin of a winget package records the package id, for example `jqlang.jq`. winget installs a portable package for the user, and the owner of its copy is the winget `Links` or `Packages` folder.
- scoop keeps a shim `.exe` and a `.shim` file in `~/scoop/shims`. agent-toolbed follows the `.shim` file to the copy in `~/scoop/apps/<name>/<version>`.
- A `windows-arm64` machine with no arm64 build in the lock uses the `windows-amd64` build under emulation. `sync` and `ls` show a note.

A user file that does not parse stays out. `agent-toolbed doctor` shows it as a problem. Read the built-in files for the full set of keys.
