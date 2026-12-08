# toolbed.yaml and the repository file

## The home

The home is `~/.agent-toolbed`. The env var `AGENT_TOOLBED_HOME` changes it. It holds:

- `toolbed.yaml`: the config of the user.
- `toolbed.lock`: the lock. Do not edit it by hand.
- `managers/`: the manager files of the user.
- `layers/`: the layer files that a product writes.
- `bin/`: the links and the stubs. They belong to this machine only.
- `backups/`: a copy of each shell file and harness config before each change.
- `cache/`: the pinned mise, the views for strict runs, and the facts of this machine.

## toolbed.yaml

```yaml
version: 1
version_match: minor # exact | minor | major
auto_install: true   # false: a stub only prints the sync command
tools:
  jq:
  sling:
    state: {path: ~/.sling, skip: [bin, logs]}
  rbw:
    from: cargo:rbw  # only when no source is found
  imagemagick:
    bins: [magick]   # the commands to link
```

The config holds tool names, not local paths. `agent-toolbed add` and `agent-toolbed remove` keep the comments and the order of the file.

## The repository file

A repository lists the tools that it needs in `.agent-toolbed.yaml` at its root:

```yaml
needs: [shellcheck, cliclick]
```

## Layers

The layers, first wins: the file of the user, then a product layer, then the repository file, then a needs file.

## The lock

The lock holds the version, the source, the commands and the download of each platform of each tool. `agent-toolbed lock` writes it. `agent-toolbed pin` changes one version.

## Harness hooks

`agent-toolbed setup` adds one marked block at the end of the shell file. The block puts `~/.agent-toolbed/bin` LAST on PATH. `agent-toolbed hook remove` removes only the marked lines.

- Claude Code: a SessionStart hook in `~/.claude/settings.json` writes PATH to `$CLAUDE_ENV_FILE` and adds the version notes and the skills line to the session. Status: not tested in a live session yet, so `setup` does not add it. To add it, run `agent-toolbed hook add --harness claude`.
- Codex: a block in `~/.codex/config.toml` sets `shell_environment_policy.set.PATH`. Codex cannot append to PATH, so the value is the PATH at the time of the change. Status: not tested yet.
- Any other harness: run it through `agent-toolbed exec -- <harness>`. This always works.

`agent-toolbed hook status` shows each hook. `agent-toolbed uninstall` removes the hooks and the links, and keeps the config, the lock and each installed tool.
