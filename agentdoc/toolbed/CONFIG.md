# toolbed.yaml and the repository file

## The home

The home is `~/.toolbed`. The env var `TOOLBED_HOME` changes it. It holds:

- `toolbed.yaml`: the config of the user.
- `toolbed.lock`: the lock. Do not edit it by hand.
- `managers/`: the manager files of the user.
- `layers/`: the layer files that a product writes.
- `bin/`: the links and the stubs. They belong to this machine only.
- `backups/`: a copy of each shell file and harness config before each change.
- `cache/`: the pinned mise, the views for strict runs, and the facts of this machine.
- `instructions/`: the one copy of the global instructions of the user. See [INSTRUCTIONS.md](INSTRUCTIONS.md).

## toolbed.yaml

```yaml
version: 1
version_match: minor # exact | minor | major
auto_install: true   # false: a stub only prints the sync command
instructions: own    # the global instructions: own, local:<path>, or github:<owner>/<repo>[/<path>][@<ref>]
tools:
  jq:
  sling:
    state: {path: ~/.sling, skip: [bin, logs]}
  rbw:
    from: cargo:rbw  # only when no source is found
  imagemagick:
    bins: [magick]   # the commands to link
```

The config holds tool names, not local paths. `toolbed add` and `toolbed remove` keep the comments and the order of the file. The `instructions:` entry can also be a mapping with `from` and `harnesses`; see [INSTRUCTIONS.md](INSTRUCTIONS.md).

## The repository file

A repository lists the tools that it needs in `.toolbed.yaml` at its root:

```yaml
needs: [shellcheck, cliclick]
```

An entry can name a source with `from`. A `from` in a repository file counts only after `toolbed trust`: `lock`, `sync`, and the plan of a run ask the user one time, and a no leaves the tool with no source.

## Layers

The layers, first wins: the file of the user, then a product layer, then the repository file, then a needs file.

## The lock

The lock holds the version, the source, the commands and the download of each platform of each tool. `toolbed lock` writes it. `toolbed pin` changes one version.

## Harness hooks

`toolbed setup` adds one marked block at the end of the shell file. The block puts `~/.toolbed/bin` LAST on PATH. `toolbed hook remove` removes only the marked lines.

- Claude Code: a SessionStart hook in `~/.claude/settings.json` writes PATH to `$CLAUDE_ENV_FILE` and adds the version notes and the skills line to the session. Status: tested in a live session. `setup` adds it.
- Codex: a block in `~/.codex/config.toml` sets `shell_environment_policy.set.PATH`. Codex cannot append to PATH, so the value is the PATH at the time of the change. Status: not tested yet.
- Any other harness: run it through `toolbed exec -- <harness>`. This always works.

`toolbed hook status` shows each hook. `toolbed uninstall` removes the hooks and the links, and keeps the config, the lock and each installed tool.
