# agent-toolbed

agent-toolbed keeps one ledger of the tools that the agents of a machine use. It records which tools your agents need, which manager installed each tool on this machine, and where any other machine gets the same version.

It is a ledger and a resolver, not a package manager. It does no dependency solving, it does not upgrade your managers, and it never runs sudo. Homebrew, apt, npm, cargo, go, and the other managers keep their packages.

Status: early. This version reads the managers, keeps the config and the lock, tells where each command comes from, and installs the declared tools that a machine does not have.

## Install

```bash
brew install trebi-ai/tap/agent-toolbed
```

Or use the install script of a release. It checks the sha256 and puts the binary in `~/.local/bin` (`AGENT_TOOLBED_INSTALL_DIR` changes it, `AGENT_TOOLBED_VERSION` picks a version):

```bash
curl -fsSL https://github.com/trebi-ai/agent-toolbed/releases/latest/download/install.sh | sh
```

Or use Go:

```bash
go install github.com/trebi-ai/agent-toolbed/cmd/agent-toolbed@latest
```

Then run `agent-toolbed setup` (it comes in a later version).

## Your copies stay first on PATH

agent-toolbed does not take tools away from your managers. Your own copies stay first in your shell. The folder `~/.agent-toolbed/bin` goes last on PATH and holds only links to the one copy of each tool, so your terminal and your agents run the same binary.

## Config

You write tool names. agent-toolbed finds the version, the manager, and the source, and writes them to the lock. `add` and `remove` keep your comments, your blank lines, and your order.

```yaml
# ~/.agent-toolbed/toolbed.yaml
version: 1
version_match: minor # exact | minor | major
tools:
  gh:
  jq:
  himalaya:
    state: ~/Library/Application Support/himalaya
  sling:
    state: {path: ~/.sling, skip: [bin, logs]}
  rbw:
    from: cargo:rbw # only when no source is found
  imagemagick:
    bins: [magick] # optional: the commands to link
    version_match: exact # optional: for this tool only
```

The config holds no local path, because a folder can be in another place on another machine. A repository can list what it needs in `.agent-toolbed.yaml` at its root. That file travels with `git clone`:

```yaml
needs: [shellcheck, cliclick]
```

The lock `~/.agent-toolbed/toolbed.lock` holds the version, the source, the commands, and the download of each platform. It never holds which manager installed a tool here: `ls` checks that live.

```yaml
version: 1
tools:
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
    bins: [sling]
```

Layers, first wins: your file, then a product layer (only the product writes it; also `~/.agent-toolbed/layers/*.yaml`), then the repository file, then a needs file.

## Install the declared tools

`sync` makes a machine match the lock. For each declared tool, in this order:

1. A copy is on this machine at the locked version: agent-toolbed uses it.
2. The lock has an exact source (`github:`, `aqua:`, `go:`, `cargo:`, `npm:`, `pypi:`) and a download for this platform: agent-toolbed installs that version in your user space through mise and checks the sha256.
3. The lock says `source: system`: a system manager installs the tool. Homebrew installs with no root, but it gives its current version, so `sync` says "close version". For apt, dnf, apk, and pacman, `sync` prints the `sudo` command and exits 127. agent-toolbed never runs sudo.
4. No source for this platform: `sync` prints the `add --from` command and exits 127.

agent-toolbed does not bundle mise. When it must install a tool, it downloads one pinned mise release into `cache/mise/` and checks its sha256. It never uses the mise of your PATH, and it keeps your global mise tools out. The installs go to the default mise data folder, so your own mise sees them too.

`lock` finds the source of each tool and writes the download and the sha256 of each platform: the `from:` of the config, then the source of the manager of your copy (cargo, npm, go, and others), then a GitHub URL of the Homebrew formula or the mise registry, else `system`. A raw `github:` source that no registry lists gives a warning.

```text
$ agent-toolbed sync --locked
✓  sling 1.6.8     github release  exact
✓  gh 2.102.0      aqua            exact
✓  jq 1.7.1        Homebrew        your copy
!  imagemagick     apt             run: sudo apt-get install -y imagemagick
bin: 3 linked · 0 stubbed · 0 removed
```

## Missing tools

`~/.agent-toolbed/bin` holds a link for each command of a declared tool, and a stub for a command that is not on this machine yet. The first call of a stub installs the tool, prints one line on stderr, and runs it. Then a link replaces the stub. `auto_install: false` in the config turns this off: the stub prints the `sync` command and exits 127.

```text
$ jq .name package.json
agent-toolbed: installing jq 1.7.1 from aqua (jqlang/jq) · sha256 ✓ · 1.1 MB
```

A command that no layer declares never installs. `agent-toolbed hint <cmd>` tells where the managers of this machine have it and exits 127. A shell hook can call it when a command is not found.

## Home

The home is `~/.agent-toolbed` (`%USERPROFILE%\.agent-toolbed` on Windows). `AGENT_TOOLBED_HOME` and `--home` change it.

```text
toolbed.yaml   # yours
toolbed.lock   # written by the tool
managers/      # your own manager files
layers/        # product layers
bin/           # links and stubs, this machine only
backups/       # files before each edit
cache/         # downloads and the write lock
```

## Managers

agent-toolbed reads the managers through YAML manager files: brew, apt (dpkg), dnf (rpm), apk, pacman, nix (read only), npm, pnpm, bun, uv, pipx, cargo, go, gem, mise, and nvm. Put your own file in `~/.agent-toolbed/managers/`. A file with the same name replaces the built-in file.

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
search:
  cmd: brew info --json=v2 {name}
  parse: {format: json, items: formulae, name: name, version: versions.stable, urls: [urls.stable.url, homepage]}
install: brew install {name}
```

## Commands

Each command takes `--json`, `--yes`, and `--config PATH`. Each command that writes takes `--dry-run`.

| Command | What it does | Main flags |
|---|---|---|
| `add <tool>` | Adds a tool. Locks the version of your copy when you have one. | `--from` `--state` `--project-file` |
| `remove <tool>` | Removes the entry. Never uninstalls your copy. | `--project-file` |
| `ls [tool...]` | Tool, version, installed by, source, state. | `--needs FILE` |
| `which <cmd>` | Tells where a command comes from and why. | |
| `lock [tool...]` | Finds the source of each tool and locks the download of each platform. | `--platform` |
| `sync [tool...]` | Installs the declared tools that this machine does not have, and makes the links and stubs. | `--locked` `--needs FILE` |
| `version` | Prints the build. | |

Planned: `setup`, `uninstall`, `import`, `pin`, `doctor`, `env`, `exec`, `hook`, `skills`, `state`, `audit`, and `export container`.

```text
$ agent-toolbed which jq
jq → /opt/homebrew/bin/jq 1.7.1 (Homebrew jq, the one copy)
  declared as jq in toolbed.yaml (yours) · no source
```

Exit codes: 0 on success, 1 on an error, 2 on a usage error or on a question with no terminal and no `--yes`, and 127 when a tool is not on this machine and nothing installed it (it needs root, or it has no source).

`AGENT_TOOLBED_READ_ONLY=1` makes each command that writes fail. Use it for an agent that must not change the ledger.

## Use it as a library

```go
bed, err := toolbed.Open(ctx, toolbed.Options{Home: home, Path: os.Getenv("PATH"), WorkDir: wd, UserHome: userHome})
rows, err := bed.List(ctx, toolbed.ListOptions{})
```

A product mounts the command tree under its own binary with `cli.Command` or `cli.Run`, and gives its own layer in `cli.Options.Layers`.

## License

MIT
