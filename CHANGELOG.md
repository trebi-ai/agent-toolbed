# Changelog

## Unreleased

- The commands `state ls`, `state pack`, and `state unpack` move the state folders of the tools to another machine. The file has mode 0600 and holds a manifest, the lock entries, and the needs names. Unpack merges, makes a backup of each changed file, keeps a newer file unless `--overwrite-newer` is given, refuses unsafe entries, and adds the missing lock entries. The new package `statepack` gives the plan, the pack, and the unpack to a product. The contract files `contract/state-manifest.v1.json` and `contract/state-plan.v1.json` show the manifest and the plan.
- `Bed.LockText` and `Bed.MergeLock`: the lock text of some tools, and a merge that adds the missing entries and never changes an entry.
- First version: the config, the repository file, the layers, and the lock, with edits that keep comments and blank lines.
- Manager files for brew, apt, dnf, apk, pacman, nix, npm, pnpm, bun, uv, pipx, cargo, go, gem, mise, and nvm, with the owner lookup of a path.
- The commands `add`, `remove`, `ls`, `which`, and `version`, as a library (`cli.Command`) and as the `agent-toolbed` binary.
- Release archives for darwin, linux, and windows, the install script, and the Homebrew formula.
- The commands `lock` and `sync`: find the source of each tool, lock the download and the sha256 of each platform, and install the declared tools through one pinned mise release or a system manager. agent-toolbed never runs sudo: for a manager that needs root, `sync` prints the command and exits 127.
- Links and stubs in `<home>/bin`. A stub installs its tool at the first call. `auto_install: false` turns this off. `bin/agent-toolbed` links to the binary, and a link there that a product writes stays.
- The hidden commands `stub` and `hint` for the stubs and for a not-found hook of a shell.
- `add` installs a tool that has no copy on this machine, unless `auto_install` is false. `AddOptions.NoInstall` only records it.
- Manager files: `search` takes a mapping with `cmd` and `parse`, and `parse` takes `urls` (dot paths to the URLs of a package). A text value is still the command.
- Version mismatches: `ls` and `Bed.Mismatches` show a local copy whose version the `version_match` of its tool does not accept. `Bed.Notices` gives one line for each new mismatch. The cheap check keeps the stamps of the copies in `cache/machine.json`.
- The command `pin <tool>` moves the lock to the version of this machine. `pin --keep` keeps the locked version as a second copy for strict runs.
- `Bed.Collisions`: two copies on PATH, a folder pin that differs from the lock, two tools that give one command, and two builds of one version.
- The command `doctor` (`--fix`, `--dry-run`) checks the managers, the links, the versions, the lock, the collisions, the state folders, and the binary. A product adds checks with `DoctorOptions.Extra`.
- The lock has `written_by`: the version of the build that saved it.
- Breaking: `manager.Load` gives the registry of the good files together with the error of a user manager file that does not parse. `Open` leaves the bad file out and `doctor` reports it.
- `sync` and the links accept a copy that `version_match` accepts, not only an equal version. When two declared tools give one command, the tool of the higher layer gets the link.
- `lock` keeps an exact source of a lock entry when the version changes.
- The command `setup`: finds the managers, adds a marked block to the shell file, adds the tested agent entries, and makes the links. A second run changes nothing.
- The command `uninstall` (`--purge`) and `Bed.Uninstall`: remove the blocks, the agent entries, the links, the stubs, and the views. The config, the lock, the backups, and each tool stay.
- The commands `env` and `exec` (`--strict`, `--needs`): the PATH line and the not-found hook for bash, zsh, and fish, and a run with the tools last on PATH.
- The command `hook add|remove|status` for the shell blocks, a Claude Code `SessionStart` hook, and a Codex `shell_environment_policy` block. Each edit makes a backup in `<home>/backups/<time>/`. `setup` adds the Claude Code entry, which a live session tested. It adds no Codex entry until a live session tests it. `doctor` checks the blocks and the entries.
- The command `skills`: prints the embedded skill for agents and its sub-files on stdout.
- `Bed.View` and `Bed.PruneViews`: a folder in `cache/views/` with only the tools of a needs file. `doctor` reports old views. `Home.Views` and `Bed.Managers` are new.
- Breaking: `cli.Options.Exec` takes the env of the new process: `func(path string, argv, env []string) (int, error)`.
- The command `import`: reads the session logs of Claude Code and Codex (and shell history with `--used-by shell`), groups the commands by the repository of the work folder, and sorts the tools into yours, project, base, ad-hoc, noise, and declared. A picker on a terminal, `--select` with `--yes` without one, and `--json` for the plan. It never installs. The plan and the result have the contracts `contract/import-plan.v1.json` and `contract/import-result.v1.json`.
- The public package `sessionlog`: a `Reader` over labelled log roots (`--log-root LABEL=KIND:PATH`) for Claude Code, Codex, bash, zsh, and fish, and `Script.Uses`, which finds the commands of a shell line with `mvdan.cc/sh`.
- `ProjectResolver` maps a work folder to the root of its repository. A linked worktree maps to its main checkout.
- `Importer`, `Bed.Owners`, `Bed.Lookup`, and `Bed.Locked`. `AddOptions.RepoRoot` writes the repository file of another repository, and `AddOptions.DryRun` makes one add a dry run.
- Source lookups can run in parallel: each search uses its own mise root, and the download of the pinned mise runs once.
- A question asks only on a real terminal. Before, `/dev/null` as stdin counted as a terminal.
