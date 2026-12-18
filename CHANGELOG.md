# Changelog

## [Unreleased]

- Add `toolbed export [tool...] [--from FILE] [-o FILE|-] [--yaml] [--name NAME] [--dry-run]`: it writes a set with the entries, the lock, and copies of the skills that have no public source. A command or git skill travels as its source and lock hash. An own or local skill asks one time before it is copied. The set refuses a file that looks like a secret, skips `.git` and `node_modules`, keeps file modes, and holds no logins, tokens, env values, state folders, or binaries. The public package `setpack` writes the gzip tar and its manifest. `Bed.Export`, `Bed.ExportName`, `LintPortable`, `ExportOptions`, `ExportReport`, and `ExportedSkill` are new. The contract files `contract/export-report.v1.json` and `contract/set-manifest.v1.json` show the report and manifest. `QuestionKind` gets `AskCopySkill`, and `EventKind` gets `EventSetExport`.
- `Bed.SkillList`, `Bed.SkillsFor`, `Bed.WhichSkill`, and `Bed.SkillDiff` show each declared skill, its source, the harness folders, its status, and the text change since the lock. `SkillStatus`, `SkillRow`, `SkillListOptions`, `SkillSeen`, `WhichSkill`, `FileChange`, `SkillFileDiff`, and `SkillDiff` are new. `contract/skill-row.v1.json` and `contract/which-skill.v1.json` show the JSON shapes.
- `Bed.Pin` moves the lock hash and the store copy of each fresh skill, and `PinResult.Skills` lists each `SkillPin` with its old and new hash and git commit. `pin --keep` keeps the locked skill copy. A lock entry can have no `version` when a tool declares skills only.
- `Bed.Notices` adds `Notice.Kind` and gives `NoticeSkill` for a fresh skill hash at the same tool version, `NoticeRepoSkills` for the skills of a repository that are not trusted or not placed, and the note "the skill changed too" on a version notice.
- `Bed.ProbeSkills` runs the skill standard commands of a CLI. `AddOptions.Skills` and `AddOptions.NoSkills` control the skills part of `add`; `add` probes the first command, asks `AskAddSkills`, and writes the `skills --setup` line for the CLI standard.
- `Bed.Doctor` checks the skills area: store copies, owned links, clashes, fresh hashes, user entries, overlaps, repository trust, and orphan lock skills.
- The commands `skills ls`, `which skill <name>`, `diff <tool> --skill`, and `trust` (`--revoke`, `--dry-run`). `ls` has a `skills` column. `sync`, `add`, and `pin` show the changed skills. `add` and `remove` take `--skills`; `add` also takes `--no-skills`. The embedded agent skill has `SKILLS.md`.
- Breaking: the binary, the home, the env vars, the repository file, the marked blocks, and the release assets use the name toolbed. There is no migration: run `toolbed setup` again and move the old config file to `~/.toolbed/toolbed.yaml` by hand.
- A tool entry has a `skills:` part: the skill standard of a CLI (`command`), a git source (`github:`), an own copy (`own`), or a local folder (`local:`). `SkillSpec`, `SkillSource`, `SkillKind`, `SkillKinds`, `ParseSkillSource`, `SkillHash`, `LockSkill`, and `LockEntry.Skills` give the config and the lock. `Config.SetSkill` and `Config.RemoveSkill` edit the part and keep comments and order. `ToolSpec.HasCommands` tells whether an entry gives commands.
- `sync` gets each skill into the one copy in `<home>/skills/<name>/` (`Home.Skills`, `Bed.SkillStore`, `SkillStore`), keeps the content hash in the lock, and uses `SkillNew`, `SkillSame`, `SkillFollowed`, `SkillChanged`, `SkillVersionChanged`, `SkillFailed`, and `SkillSkipped`. A command or git source keeps the locked copy when the hash changes; an own or local source follows the copy and emits `EventSkillChanged`. `SyncOptions` gets `Parts` and `Harnesses`; `SyncReport` gets `Skills`. A tool with only a skill part runs no command step. GitHub access for git skills uses `Options.GitHubAPI` and `Options.Getenv("GITHUB_TOKEN")`. The skill command timeout is 20 seconds.
- The event contract `contract/event.v1.json` has a `skill_changed` sample.
- `sync` places each skill in the smallest set of skill folders of the installed harnesses (`harness.Facts.Cover`, `harness.Placer`) and records the links in `placed.json`. A variant (`for:`) goes into a folder that only its harness reads, and an entry of the user always wins. A repository file can hold a `tools:` mapping with a `skills:` part for each tool. `sync` asks once to trust the skills of a repository (`Bed.TrustRepo`, `Home.Trust`, `AskTrustRepo`), links the skills into the project folders, and writes the marked block `toolbed skills` in `.git/info/exclude`. `Remove` and `Uninstall` remove only the links and blocks that toolbed made; `RemoveOptions.Skills` removes only the skill part.
- Breaking: `internal/hook` and the shell text moved to the public package `harness`. `cli.ErrNeedsAnswer` is an alias of `toolbed.ErrNeedsAnswer`.
- `Bed` gives each command as one method with a typed result: `Setup`, `Uninstall` with `DryRun` and `Hooks`, `Env`, `ExecPlan`, `Session`, `Hooks`, `StatePlan`, `StatePack`, `StatePackFile`, `StateUnpack`, `ImportPlan`, and `Import`. `Home.SessionFallback` runs the session hook with no config. `Options` takes `Asker`, `Events`, `Hooks`, and `Build`.
- `Asker` with `Question`, `Option`, `QuestionKind`, `ErrNeedsAnswer`, `ErrCanceled`, and `ErrCommandNotFound` lets a product ask the same questions in its own UI. `Event`, `EventKind`, and `Part` carry progress to `Options.Events`. The contract file `contract/event.v1.json` shows each event kind.
- The public package `agentdoc` prints the skill of the tool for agents. It replaces `internal/skills`.
- `doctor` checks the hook findings from `harness` and, on Windows, the execution policy of Windows PowerShell.

## [v0.1.1] - 2026-12-08

- A tool name can be an npm scoped package name, for example `@anthropic-ai/claude-code`. Before, `import` suggested these names and then failed to write them.

## [v0.1.0] - 2026-12-08

- The commands `state ls`, `state pack`, and `state unpack` move the state folders of the tools to another machine. The file has mode 0600 and holds a manifest, the lock entries, and the needs names. Unpack merges, makes a backup of each changed file, keeps a newer file unless `--overwrite-newer` is given, refuses unsafe entries, and adds the missing lock entries. The new package `statepack` gives the plan, the pack, and the unpack to a product. The contract files `contract/state-manifest.v1.json` and `contract/state-plan.v1.json` show the manifest and the plan.
- `Bed.LockText` and `Bed.MergeLock`: the lock text of some tools, and a merge that adds the missing entries and never changes an entry.
- Windows: `setup` puts the tools folder last in the user PATH (`HKCU\Environment`) and adds a block to the profile of each PowerShell. `uninstall` restores both byte for byte. toolbed never starts an admin process.
- Windows: each command in `<home>\bin` is a hard link to the shim program `toolbed-shim.exe` with a `<command>.shim` file. The shim runs the copy with the same command line, stdio, exit code, and Ctrl+C, in a job object. A `.cmd` or `.bat` copy gets a `.cmd` forwarder. The release zip has the shim.
- Manager files for winget, scoop, and chocolatey. chocolatey needs an admin terminal, so `sync` prints its command and exits 127. The files of npm, cargo, go, uv, pipx, and mise read their Windows folders.
- Manager files: `detect` takes `{file: PATH}`, `pins_version` takes `partial`, `list` takes `file`, and `parse.format` takes `winget-export`, `scoop-apps`, and `pipe`. Owner patterns on Windows have no case.
- The shell `pwsh` for `env`, `hook`, and `setup`. `env --strict` and `exec --strict` on Windows use the folders of `%SystemRoot%`. The block for bash on Windows uses the Git Bash form of a path (`/c/Users/...`).
- The pinned mise on Windows: the release zip is unpacked to `mise.exe`. A `windows-arm64` machine uses a `windows-amd64` build of the lock under emulation, with a note in `sync` and `ls`.
- A system manager that pins the version (winget, chocolatey, scoop) installs the locked version.
- `doctor` on Windows checks the user PATH, the shim, and the execution policy of Windows PowerShell.
- The hidden command `stub --no-run <command>` installs the tool of a stub and does not run it. The shim uses it.
- First version: the config, the repository file, the layers, and the lock, with edits that keep comments and blank lines.
- Manager files for brew, apt, dnf, apk, pacman, nix, npm, pnpm, bun, uv, pipx, cargo, go, gem, mise, and nvm, with the owner lookup of a path.
- The commands `add`, `remove`, `ls`, `which`, and `version`, as a library (`cli.Command`) and as the `toolbed` binary.
- Release archives for darwin, linux, and windows, the install script, and the Homebrew formula.
- The commands `lock` and `sync`: find the source of each tool, lock the download and the sha256 of each platform, and install the declared tools through one pinned mise release or a system manager. toolbed never runs sudo: for a manager that needs root, `sync` prints the command and exits 127.
- Links and stubs in `<home>/bin`. A stub installs its tool at the first call. `auto_install: false` turns this off. `bin/toolbed` links to the binary, and a link there that a product writes stays.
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
