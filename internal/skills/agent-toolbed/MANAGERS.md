# Managers and manager files

agent-toolbed reads the package managers of the machine. It does not replace them. For each copy of a command, it finds the manager that installed it. It checks this live and never stores it.

## Read and install

- Read: brew, apt, dnf, apk, pacman, nix, npm, pnpm, bun, uv, pipx, cargo, go, gem, mise and nvm. agent-toolbed finds the owner and the version of each copy.
- Install of an exact version: one pinned mise release, from a `github:`, `aqua:`, `go:`, `cargo:`, `npm:` or `pypi:` source. agent-toolbed downloads that mise into its own cache and checks its sha256. It never uses the mise of the user PATH.
- Install with a system manager: brew installs with no root. apt, dnf, apk and pacman need root, so agent-toolbed only prints their `sudo` command.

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

A user file that does not parse stays out. `agent-toolbed doctor` shows it as a problem. Read the built-in files for the full set of keys.
