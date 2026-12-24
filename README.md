# agent-toolbed

The command is `toolbed`.

toolbed keeps one ledger of the tools that the agents of a machine use. It records which tools your agents need, which manager installed each tool on this machine, and where any other machine gets the same version.

It is a ledger and a resolver, not a package manager. It does no dependency solving, it does not upgrade your managers, it never runs sudo, and it never starts an admin process on Windows. Homebrew, apt, npm, cargo, go, and the other managers keep their packages.

Status: early. This version reads the managers, keeps the config and the lock, tells where each command comes from, and installs the declared tools that a machine does not have.

## Install

```bash
brew install trebi-ai/tap/toolbed
```

Or use the install script of a release. It checks the sha256 and puts the binary in `~/.local/bin` (`TOOLBED_INSTALL_DIR` changes it, `TOOLBED_VERSION` picks a version):

```bash
curl -fsSL https://github.com/trebi-ai/agent-toolbed/releases/latest/download/install.sh | sh
```

Or use Go:

```bash
go install github.com/trebi-ai/agent-toolbed/cmd/toolbed@latest
```

On Windows, unzip the release zip `toolbed_<version>_windows_<arch>.zip` into one folder, for example `%LOCALAPPDATA%\Programs\toolbed`. Keep `toolbed-shim.exe` next to `toolbed.exe`. With Go, install both:

```powershell
go install github.com/trebi-ai/agent-toolbed/cmd/toolbed@latest
go install github.com/trebi-ai/agent-toolbed/cmd/toolbed-shim@latest
```

The Windows binaries have no signature. SmartScreen can stop the first start of a downloaded file: select More info, then Run anyway.

Then run `toolbed setup`. It finds the managers of this machine, adds a marked block to your shell file, and makes the links in `~/.toolbed/bin`. Run it again at any time: a second run changes nothing.

## Your copies stay first on PATH

toolbed does not take tools away from your managers. Your own copies stay first in your shell. The folder `~/.toolbed/bin` goes last on PATH and holds only links to the one copy of each tool, so your terminal and your agents run the same binary.

## Config

You write tool names. toolbed finds the version, the manager, and the source, and writes them to the lock. `add`, `remove`, and `remove --mcp` keep your comments, your blank lines, and your order.

```yaml
# ~/.toolbed/toolbed.yaml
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

The config holds no local path, because a folder can be in another place on another machine. A config file can name more layers with `include:` and list tool names that another layer declares with `needs:`. An `include:` path can be a `~/` path, a relative path, `set:<name>`, or an absolute path. An absolute path gives a doctor note.

```yaml
include: [~/team/research.toolbed.yaml, set:web-researcher]
needs: [gh, jq]
```

A repository can list what it needs in `.toolbed.yaml` at its root. That file travels with `git clone`:

```yaml
needs: [shellcheck, cliclick]
```

An entry can also name a source, for example `tools: {jq: {from: "github:jqlang/jq@1.7.1"}}`. A `from` in a repository file counts only when you trust that repository: `lock`, `sync`, and the plan of a run ask one time, and `toolbed trust` records the consent without a question. A cloned repository cannot make a machine install a program.

The lock `~/.toolbed/toolbed.lock` holds the version, the source, the commands, and the download of each platform. It never holds which manager installed a tool here: `ls` checks that live.

```yaml
version: 1
tools:
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
    bins: [sling]
```

Layers, first wins: your file, then its includes in order (and their includes), then a product layer and its includes (only the product writes it; also `~/.toolbed/layers/*.yaml`), then the repository file, then a needs file. Each included file is one more layer right after the file that names it.

## Skills

A tool entry can have a `skills:` part. It names one of four sources:

- `command`: the skill standard of a CLI. The command has `{dir}` once, for example `[notes-cli, skills, --setup, "{dir}"]`. `sync` runs it and keeps the pointer skill in the store.
- `github`: a folder or skill in a git repository, for example `github:owner/repo/skills/report-style@main`. The lock keeps the commit.
- `own`: a copy that you keep in `<home>/skills/<tool>/`. `sync` follows its content hash.
- `local`: a folder in your home or in the repository of a `./` path. `sync` copies it to the store and follows its content hash.

```yaml
tools:
  notes-cli:
    skills: {command: [notes-cli, skills, --setup, "{dir}"]}
  report-style:
    skills: {from: "github:owner/repo/skills/report-style"}
  notes:
    skills:
      from: own
      for: {codex: notes@codex}
```

`sync` keeps one copy of each skill in `<home>/skills/<name>/` and the content hash in the lock. A new hash is never silent: for a command or git source it is a note and the store keeps the locked copy; for an own or local source it follows the copy and reports the change. The lock can have a `skills:` entry with no `version:` when a tool gives skills and no commands.

```yaml
# toolbed.lock
tools:
  notes-cli:
    version: 0.4.0
    skills: {notes-cli: "sha256:9f1c0a…"}
  report-style:
    skills:
      report-style: {sha256: "sha256:77d03e…", commit: a1b2c3d4e5f6…}
```

`sync` places each skill in the smallest set of skill folders of the installed harnesses and records each link in `cache/placed.json`. A variant (`for:`) goes into a folder that only its harness reads, and an entry of the user always wins. Use `skills --setup` for the pointer form; toolbed never uses `--export` at sync.

`toolbed skills scan [--project]` reads each skill folder of each installed harness and changes no file. It follows links and one-line stubs, hashes the content, finds pointer skills, and groups each name as `same`, `conflict`, `one_harness`, `product`, `broken`, `not_skill`, `vendor`, or `managed`. `--json` gives the `SkillScan` shape. `toolbed skills ls --all` adds the groups that toolbed does not manage. `--record` writes the entry kinds to the machine state, so `doctor` stops listing the present entries.

### Clean up skill folders

`toolbed import --from harnesses` adopts the entries that `skills scan` finds. It keeps one copy of each `same` skill in the store, turns a pointer skill into a `command` source when the CLI gives the setup skill, keeps a link to a folder outside the harness folders as a `local` source, and asks one time about each conflict and each skill of one harness. It shows a plan and asks before it changes anything. Then it backs up each replaced entry to `<home>/backups/<time>/skills/`, writes the entries and the lock hashes, copies each skill to the store, removes the replaced entries and broken links, and runs `sync` to make the links.

`toolbed skills undo <stamp>` puts the replaced entries back from a backup and removes the links that the import made. `toolbed skills undo` lists the stamps. It restores the config and the lock only when they did not change after the import. If another file took the place of a saved entry, or the config changed, undo skips that part and says why.

toolbed never touches a harness-owned entry, a product skill folder, or an entry of the user that the user leaves unmanaged. A product layer keeps its own entries; toolbed only adopts a product link when the product layer declares the same `local:` folder.

A repository can ask for skills and tool sources in `.toolbed.yaml`. `sync` asks once before it links a repository skill or uses a repository source, records the consent in `trust.json`, and writes the marked block to `.git/info/exclude` so the links stay out of `git status`. `toolbed trust` trusts the skills and the tool sources of the repository without a question, `toolbed trust --dry-run` shows the trust state, and `toolbed trust --revoke` removes the trust.

```text
$ toolbed skills ls
skill          tool          source               harnesses                     status
notes-cli      notes-cli     notes-cli --setup    claude codex opencode omp     placed
report-style   report-style  github a1b2c3d       codex                         yours in claude opencode omp

$ toolbed which skill report-style
report-style: skill of report-style in github a1b2c3d (yours) · ~/.toolbed/skills/report-style · yours

$ toolbed diff notes-cli --skill
skill notes-cli: sha256:4f1c… (lock) → sha256:0b7e… (notes-cli now)
--- notes-cli/SKILL.md
+++ notes-cli/SKILL.md
@@ -9,3 +9,4 @@
 | messages | notes-cli skills messages |
+| canvases | notes-cli skills canvases |
Run: toolbed pin notes-cli

$ toolbed pin notes-cli
✓ lock: notes-cli 0.4.0 → 0.5.0 (github:owner/notes-cli, 4 platforms)
  other machines get 0.5.0 at their next sync
✓ skill notes-cli: sha256:4f1c… → sha256:0b7e…
```

`SyncOptions.Parts` limits `sync` to the parts that it handles and `SyncOptions.Harnesses` limits the harnesses of the skill links. `SyncOptions.NoPlace` gets the commands and the skill copies and changes no harness file. `SyncReport.Skills` gives one result for each skill. With `DryRun`, `sync` runs no command and fetches nothing: it gives `SkillSkipped` with the note "dry run". `toolbed add <tool>` probes the first command for the skill standard and asks before it writes the `--setup` line; use `--skills SOURCE` or `--no-skills` to choose the answer. `doctor` checks the skills in its own area.

## Global instructions

Each harness reads one global instruction file: Claude Code `~/.claude/CLAUDE.md`, Codex `~/.codex/AGENTS.md`, Grok `~/.grok/AGENTS.md`, OpenCode `~/.config/opencode/AGENTS.md`, OMP `~/.omp/agent/AGENTS.md`, and Pi `~/.pi/agent/AGENTS.md`. Cursor has none. A top-level `instructions:` entry in `toolbed.yaml` keeps one copy of your rules and links each of these files to it, so that you write them one time.

```yaml
# ~/.toolbed/toolbed.yaml
instructions: own                      # or local:~/dotfiles/AGENTS.md, or github:owner/repo/path/AGENTS.md@ref
# or
instructions:
  from: own
  harnesses: [claude, codex, grok, opencode, omp, pi]   # default: each installed harness with a global file
```

The one copy is `~/.toolbed/instructions/AGENTS.md`. `toolbed sync` makes the global file of each target harness a link to it, backs up the file that was there, and records the link in `cache/placed.json`. A file with the same text as the copy becomes a link. A file with other text stays as it is, and sync notes it: a file of yours always wins. When the entry goes, or when a harness leaves `harnesses:`, the link becomes a plain file with the same text again.

- `own`: the copy is yours. Edit `~/.toolbed/instructions/AGENTS.md`, and each harness reads the change.
- `local:<path>`: the copy is a link to a file in your home, for example in your dotfiles. An edit there reaches each harness.
- `github:<owner>/<repo>[/<path>][@<ref>]`: `sync` fetches the file and locks its hash and its commit in `toolbed.lock`. With no path, the source is `AGENTS.md` at the root of the repository. `toolbed instructions set <source>` locks the ref again.

```bash
toolbed instructions                                  # the source, the one copy, and the state of each harness file
toolbed instructions diff [harness]                   # the text change of each file that differs from the one copy
toolbed instructions import claude                    # adopt ~/.claude/CLAUDE.md as the one copy
toolbed instructions set github:o/r/docs/AGENTS.md@main --harness codex --harness pi
toolbed instructions set --off                        # remove the entry; each link becomes a plain file
toolbed instructions scan [root]                      # the CLAUDE.md and GEMINI.md of a folder tree
toolbed instructions scan . --fix                     # replace each file with other text by @AGENTS.md
```

`toolbed doctor` notes each file that differs from the one copy. A repository can hold a `CLAUDE.md` or a `GEMINI.md` for the agents that do not read its `AGENTS.md`. `toolbed instructions scan` checks that each one is the stub `@AGENTS.md` or a link to the `AGENTS.md` next to it. A file with other text is drift: `--fix` asks once, backs up the old file, and writes the stub. `toolbed uninstall` turns each link back into a plain file, so each harness keeps your rules. Only the user file sets `instructions:`: an include or a product layer cannot.

## MCP servers

A tool entry can have an `mcp:` part. It names a local command or a remote URL. `sync` writes one entry for each server into the user config of each installed target harness: Claude Code, Claude Desktop, Codex, OpenCode, and Grok. Cursor is read only, and OMP has no user MCP file. An entry of the user with the same name always wins.

```yaml
tools:
  slack-cli:
    mcp: {command: [slack-cli, mcp]}
  github-mcp:
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_TOKEN]}
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
  example:
    mcp: {url: https://api.example.com/mcp, auth: bearer, env: [EXAMPLE_KEY]}
  plain:
    mcp: {url: https://example.com/mcp}
```

A command entry points to the link in `<home>/bin`, so a pin moves the server too. A local server that names env vars starts through `toolbed mcp exec <tool>`, which takes each value from the env of the process, else from the login store. A remote server goes through the `toolbed mcp connect <tool>` bridge. No app config holds a secret. Claude Desktop runs only stdio servers, so a remote entry there uses the bridge command.

The lock keeps the declared MCP part:

```yaml
tools:
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
```

`toolbed mcp ls` lists the servers, and `toolbed mcp ls --found` lists the entries in the harness files with `owned` true for entries that toolbed wrote. `toolbed which mcp <name>` shows where a server is declared and what each harness has. `toolbed remove <tool> --mcp` removes only the MCP part. `sync` writes the marked block `toolbed mcp` in a TOML file and rewrites only the `mcpServers` or `mcp` members of a JSON file; a JSON file with comments is left as it is and gets a note with the text to add by hand. Each changed file gets a backup in `<home>/backups/<time>/`. `doctor` reports an entry of the user, an edited entry, an entry to add by hand, the OMP gap, and a file that does not parse.

## Logins

A tool entry can have a login, and `toolbed login` checks and completes the logins of the declared tools. Each app and each product starts the same binary as the same user, so they all read the same login.

There are three kinds of login:

| Kind | Entry | Where the secret lives | How to log in |
|---|---|---|---|
| A tool login in its own home | `login: [...]` and `check: [...]` | The home of the tool, in its own files | `toolbed login` asks, then runs the login command |
| A remote MCP server with OAuth | `mcp: {url: ..., auth: oauth}` | The toolbed store | `toolbed mcp login <tool>` |
| A local MCP server that takes an env token | `mcp: {env: [NAME]}` | The toolbed store | `toolbed login` asks for each missing value |

```yaml
tools:
  slack-cli:
    login: [slack-cli, auth, import]
    check: [slack-cli, auth, status]
  sling:
    check: [sling, conns, list]
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
  github-mcp:
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_PERSONAL_ACCESS_TOKEN]}
```

`toolbed login` goes over each tool that needs a login. It runs the `check` command, asks before it runs the `login` command, runs the OAuth login of a remote server, and asks for each env token that the store does not have. With no terminal it asks nothing and prints the command to run. `--json` gives the results: `tool`, `kind`, `state`, `detail`, `ran`, and `fix`. `detail` is the first line of the check output, the OAuth expiry, or `from the env`. It never holds a secret. The states are `ok`, `needed`, `ended`, `failed`, and `skipped`. `login` exits 1 when a result is `failed` or `needed`.

`toolbed ls` has a `LOGIN` column, and `toolbed doctor` checks the logins. `toolbed sync` ends with the count of logins to do. `toolbed state pack` moves the login folders of the tools (kind A), not the toolbed store (kinds B and C). `state ls` and `state pack` show each store login as `toolbed (<backend>)`, for example `toolbed (keychain)`.

## Install the declared tools

`sync` makes a machine match the lock. For each declared tool, in this order:

1. A copy is on this machine at the locked version: toolbed uses it.
2. The lock has an exact source (`github:`, `aqua:`, `go:`, `cargo:`, `npm:`, `pypi:`) and a download for this platform: toolbed installs that version in your user space through mise and checks the sha256.
3. The lock says `source: system`: a system manager installs the tool. Homebrew installs with no root, but it gives its current version, so `sync` says "close version". For apt, dnf, apk, and pacman, `sync` prints the `sudo` command and exits 127. toolbed never runs sudo.
4. No source for this platform: `sync` prints the `add --from` command and exits 127.

toolbed does not bundle mise. When it must install a tool, it downloads one pinned mise release into `cache/mise/` and checks its sha256. It never uses the mise of your PATH, and it keeps your global mise tools out. The installs go to the default mise data folder, so your own mise sees them too.

`lock` finds the source of each tool and writes the download and the sha256 of each platform: the `from:` of the config, then the source of the manager of your copy (cargo, npm, go, and others), then a GitHub URL of the Homebrew formula or the mise registry, else `system`. A raw `github:` source that no registry lists gives a warning.

```text
$ toolbed sync --locked
✓  sling 1.6.8     github release  exact
✓  gh 2.102.0      aqua            exact
✓  jq 1.7.1        Homebrew        your copy
!  imagemagick     apt             run: sudo apt-get install -y imagemagick
bin: 3 linked · 0 stubbed · 0 removed
```

## Version mismatches

`<home>/bin` links to the one copy of each tool on this machine, so a mismatch can exist only between this machine and the lock. An example: `brew upgrade himalaya` moves this machine to 3.0.0, and the lock keeps 1.2.0. toolbed shows a mismatch, and it never resolves one without you. `version_match` (`exact`, `minor`, or `major`; the default is `minor`) says how close the local version must be. A tool entry can set its own `version_match`.

The check is cheap. toolbed keeps the real path, the size, and the mtime of each copy in `cache/machine.json`, and runs a manager only when a copy changed. You can delete that file: the next call makes it again, and a mismatch shows one more time.

```text
$ toolbed ls himalaya
TOOL      VERSION  INSTALLED BY  SOURCE                    STATE  NOTE
himalaya  3.0.0    Homebrew      github:pimalaya/himalaya  -      ! lock says 1.2.0

$ toolbed pin himalaya
✓ lock: himalaya 1.2.0 → 3.0.0 (github:pimalaya/himalaya, 4 platforms)
  other machines get 3.0.0 at their next sync
```

- `pin <tool>` follows this machine: the lock moves to the local version and locks the downloads again. Other machines get the new version at their next `sync`.
- `pin <tool> --keep` keeps the locked version: the pinned mise installs it as a second copy, and the link in `<home>/bin` points to it for strict runs. Your shell keeps its own copy first. `ls` shows "two copies" until you run `pin` with no `--keep`. A tool with `source: system` cannot keep an old version, because a system manager gives only its current version.

Collisions are notes, and toolbed changes none of them: two copies of a command on PATH (the first wins), a folder pin (`mise.toml`, `.tool-versions`, `.nvmrc`, `.node-version`, `.python-version`, `.ruby-version`) that differs from the lock (the folder pin wins for that runtime), two tools that give one command (set `bins:` in one entry; until then the tool of the higher layer gets the link), and two builds of one version with a different `--version` output.

A library caller gets one line for each new mismatch from `Bed.Notices` with `Once`, for example at each shell start.

## Doctor

`doctor` checks the managers, the links in `<home>/bin`, the versions, the lock, the collisions, the state folders, and the binary that wrote the lock. It exits 1 when a problem is left. `doctor --fix` fixes the links and the lock entries, and leaves the notes and the version mismatches for you. `doctor --dry-run` lists the fixes and runs none.

```text
$ toolbed doctor
Managers    ✓ 2 found: brew, npm
Links       ✓ 12 of 12 commands have a link or a stub
Versions    ✗ himalaya: 3.0.0 here, lock 1.2.0 → toolbed pin himalaya
Lock        ✓ 12 tools locked for darwin-arm64
Collisions  ! node: the folder pin wins for node: 22 in ~/src/web/.nvmrc; the lock has 20.11.0
State       ✓ ~/.sling: present
Binary      ✓ toolbed 0.1.0

1 problem, 1 note.
```

A user manager file that does not parse stays out, and `doctor` shows it as a problem. A product adds its own checks with `DoctorOptions.Extra`.

## Missing tools

`~/.toolbed/bin` holds a link for each command of a declared tool, and a stub for a command that is not on this machine yet. The first call of a stub installs the tool, prints one line on stderr, and runs it. Then a link replaces the stub. `auto_install: false` in the config turns this off: the stub prints the `sync` command and exits 127.

```text
$ jq .name package.json
toolbed: installing jq 1.7.1 from aqua (jqlang/jq) · sha256 ✓ · 1.1 MB
```

A command that no layer declares never installs. `toolbed hint <cmd>` tells where the managers of this machine have it and exits 127. A shell hook can call it when a command is not found.

## Shells and agents

`setup` and `hook add` put one marked block at the end of your shell file (`~/.bashrc`, `~/.zshrc`, or `~/.config/fish/config.fish`). The block puts `~/.toolbed/bin` last on PATH and adds a not-found hook that calls `toolbed hint`. When the binary is not there, the block does nothing and prints nothing. It runs no manager and uses no network at shell start. An old not-found hook of your shell still runs after the hint.

```text
# >>> toolbed >>> managed; remove with `toolbed hook remove`
if [ -x '/opt/homebrew/bin/toolbed' ]; then eval "$('/opt/homebrew/bin/toolbed' env --shell bash)"; fi
# <<< toolbed <<<
```

Before each change of a shell file or an agent config, toolbed copies the file to `~/.toolbed/backups/<time>/`. `hook remove` and `uninstall` remove only the marked lines, so the file is the same as before, byte for byte.

| Agent | Entry | State |
|---|---|---|
| Claude Code | A `SessionStart` hook in `~/.claude/settings.json` (`CLAUDE_CONFIG_DIR` moves it). It appends the PATH line to `$CLAUDE_ENV_FILE` and prints the version notices. Hooks of other tools in the file stay. | Tested in a live session |
| Codex | A marked `[shell_environment_policy.set]` block with `PATH` in `~/.codex/config.toml` (`CODEX_HOME` moves it). When your file sets that table already, add the PATH by hand. | Not tested in a live session yet |

`setup` adds an agent entry only when it is tested: the Claude Code entry now, the Codex entry later. For Codex it prints `toolbed exec -- codex`, which starts the agent with the tools on PATH. `doctor` reports a missing, outdated, or duplicate block.

`env` prints the lines of the block for your shell. `exec -- <cmd>` runs a command with the tools last on PATH. With `--strict`, PATH is only the tools and the system folders. With `--needs FILE`, PATH has only the tools of that needs file, through a view in `~/.toolbed/cache/views/`. `doctor --fix` removes a view that is older than a week.

`skills` prints the skill for agents on stdout: the index, a skill, or a sub-file (`toolbed skills toolbed/MISSING.md`). `skills --setup <dir>` writes the pointer skill `<dir>/toolbed/SKILL.md`: the name, the description, and a table of the `toolbed skills` commands. This is the main form, and a `skills:` line of `toolbed.yaml` uses it. `skills --export <dir>` writes the full text to `<dir>/toolbed/` for an offline copy. `skills --json` prints the index as JSON.

`uninstall` removes the blocks, the agent entries, the links and stubs, and the views. Your config, your lock, the backups, and each installed tool stay. `uninstall --purge` also removes the home, except `backups/`.

## Move to a new machine

The config and the lock move the tools. `state pack` moves their state: the folders that the `state:` entries name, with their skip lists. The file is a gzip tar with a manifest, the lock entries of the selected tools, and the needs names, so `sync --locked` works on a machine with no lock yet.

```text
$ toolbed state pack --needs ~/work/repo/.toolbed.yaml -o tools-state.tgz
sling     ~/.sling                                148 MB  skipped bin 6.5 GB, logs 281 MB
himalaya  ~/Library/Application Support/himalaya  24 KB
gh        keychain → log in again on the new machine (gh auth login)
tools-state.tgz holds logins and secrets of these tools. Send it only over a private channel.

new$ toolbed state unpack tools-state.tgz && toolbed sync --locked
```

- The file holds logins and secrets, and has no encryption. It has mode 0600. Send it only over a private channel, or pipe it: `toolbed state pack -o - | ssh new toolbed state unpack -`.
- A state folder must be below your home folder. The manifest keeps it as `~/…`, so another user name on the new machine works.
- Unpack merges. It keeps the other files of a folder that exists, and copies each file that it changes to `~/.toolbed/backups/<time>/state/` first. A file that is newer on the new machine stays, unless you give `--overwrite-newer`.
- Unpack refuses an archive entry with an absolute name, with `..`, or with a link out of its folder.
- Unpack adds the lock entries that this lock does not have, and never changes one that is there. It prints `lock differs` for a tool with another version.
- A login in the keychain of the system (for example the token of `gh`) does not move. `state ls` and `state pack` name it, and `unpack` prints the command that logs in again.
- A pack from another system unpacks to the same `~/…` path, with a warning, because a tool can read another folder there.

The package `statepack` gives the same plan, pack, and unpack to a product.

## Windows

`setup` on Windows does three things in place of the shell block:

- It puts `%USERPROFILE%\.toolbed\bin` last in the user PATH (`HKCU\Environment`). Each new program gets it, also a program that no shell starts. Open a new terminal after `setup`. It never changes the machine PATH and never asks for an admin.
- It adds a marked block to the "current user, all hosts" profile of each PowerShell: `Documents\WindowsPowerShell\profile.ps1`, and `Documents\PowerShell\profile.ps1` when PowerShell 7 is there. `--shell bash` adds the block for Git Bash to `~/.bashrc`.
- It makes `bin\<command>.exe` for each command. Windows links need an admin, so each `.exe` is a hard link to one small shim program, and `bin\<command>.shim` names the copy. The shim gives the arguments, stdin, stdout, the exit code, and Ctrl+C to the copy. When the shim stops, the copy stops. A `.cmd` or `.bat` copy gets a `.cmd` file in place of the shim.

`doctor` checks the user PATH, the shim, and the profiles. When the execution policy of Windows PowerShell stops `profile.ps1`, it shows a note. The user PATH still has the tools. `uninstall` removes the user PATH entry and the blocks: the value and the files are the same as before, byte for byte.

## Home

The home is `~/.toolbed` (`%USERPROFILE%\.toolbed` on Windows). `TOOLBED_HOME` and `--home` change it.

```text
toolbed.yaml   # yours
toolbed.lock   # written by the tool
managers/      # your own manager files
layers/        # product layers
bin/           # links and stubs, this machine only
skills/        # copies of skills placed into the harnesses
instructions/  # the one copy of the global instructions
mcpauth/       # logins, env tokens, and OAuth clients of MCP servers
backups/       # files before each edit or unpack
cache/         # downloads, views, placed.json, and the write lock
```

## Managers

toolbed reads the managers through YAML manager files: brew, apt (dpkg), dnf (rpm), apk, pacman, nix (read only), npm, pnpm, bun, uv, pipx, cargo, go, gem, mise, and nvm, and on Windows winget, scoop, and chocolatey. Put your own file in `~/.toolbed/managers/`. A file with the same name replaces the built-in file.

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
| `remove <tool>` | Removes the entry. Never uninstalls your copy. | `--project-file` `--mcp` |
| `ls [tool...]` | Tool, version, installed by, source, state, skills, MCP kind, login, and a version mismatch. | `--needs FILE` |
| `which <cmd>` | Tells where a command comes from and why. | |
| `login [tool...]` | Runs the check of each tool that needs a login, and logs in to each tool that needs it. | |
| `which mcp <name>` | Tells where an MCP server is declared and what each harness has. | |
| `mcp ls` | Lists the MCP servers; `--found` lists the entries in the harness files. | `--found` |
| `mcp exec <tool>` | Runs a local MCP server with its token env from the env or the login store. | |
| `mcp login\|logout\|status\|connect` | Logs in to a remote MCP server, ends a login, shows the login state, or runs the stdio bridge. | `--scope` `--port` |
| `lock [tool...]` | Finds the source of each tool and locks the download of each platform. | `--platform` |
| `sync [tool...]` | Installs the declared tools that this machine does not have, and makes the links and stubs. | `--locked` `--needs FILE` |
| `pin <tool>` | Ends a version mismatch: moves the lock to the version of this machine, or keeps the locked version as a second copy. | `--keep` |
| `doctor` | Checks the managers, the links, the versions, the lock, the collisions, the state folders, the logins, the views, the shell blocks, the agent entries, the MCP entries, and the binary. | `--fix` |
| `setup` | Finds the managers, adds the shell block and the tested agent entries, and makes the links. | `--shell` `--harness` `--no-hooks` |
| `uninstall` | Removes the blocks, the entries, the links, and the views. Never uninstalls a tool. | `--purge` |
| `env` | Prints the PATH line and the not-found hook for a shell. | `--shell` `--claude` `--strict` `--needs FILE` |
| `exec -- <cmd>` | Runs a command with the tools on PATH. | `--strict` `--needs FILE` |
| `hook add\|remove\|status` | Adds, removes, or shows the shell blocks and the agent entries. | `--shell` `--harness` |
| `state ls [tool...]` | Lists the state folders, their sizes, the skipped paths, and the logins that a folder copy does not move. | `--needs FILE` |
| `state pack [tool...]` | Packs the state folders into one file with mode 0600. The file holds logins and secrets. | `-o FILE` `--needs FILE` |
| `state unpack <file>` | Unpacks a state file into the same folders. A changed file goes to a backup first. Adds the missing lock entries. | `--overwrite-newer` |
| `import` | Reads the session logs of Claude Code, Codex, omp, and OpenCode, finds the tools that the agents ran, and adds the tools that you select. Never installs. `--from harnesses` adopts the skill folders instead. | `--from` `--used-since` `--used-by` `--min-sessions` `--project-file` `--select` `--log-root` |
| `export [tool...]` | Makes a set of the tools, the lock, and the skills that only this machine has. A set holds no logins, tokens, state, or binaries. | `--from FILE` `-o FILE\|-` `--yaml` `--name NAME` `--dry-run` |
| `add <set file or URL>` | Shows the set, asks one time, unpacks it under `sets/`, adds one include, merges the lock, and runs a sync. | `--name NAME` `--dry-run` |
| `remove set:<name>` | Removes the include, the set folder after a backup, the skill links, and the tool lock entries. Never uninstalls a copy or deletes a login. | |
| `skills [ref]` | Prints the skill for agents. `--setup` writes pointer skills and `--export` writes the full text. | `--setup DIR` `--export DIR` |
| `skills scan` | Groups the skill entries of the installed harness folders without changing a file. | `--project` `--record` |
| `skills undo [stamp]` | Puts back the skill folders before an import from its backup. Lists the backups with no stamp. | `--dry-run` |
| `instructions` | Shows the global instructions: the source, the one copy, and the state of the file of each harness. | |
| `instructions diff\|import` | Shows the text change of each file that differs from the one copy, or adopts the file of one harness as the one copy. | `--dry-run` |
| `instructions set` | Sets the source of the global instructions and the harnesses that link to it. `--off` removes the entry. | `--harness ID` `--off` `--dry-run` |
| `instructions scan` | Checks the `CLAUDE.md` and `GEMINI.md` of a folder tree. `--fix` replaces each file with other text by the stub. | `--fix` `--dry-run` |
| `version` | Prints the build. | |

Planned: `audit` and `export container`.

```text
$ toolbed which jq
jq → /opt/homebrew/bin/jq 1.7.1 (Homebrew jq, the one copy)
  declared as jq in toolbed.yaml (yours) · no source
```

Exit codes: 0 on success, 1 on an error, 2 on a usage error or on a question with no terminal and no `--yes`, and 127 when a tool is not on this machine and nothing installed it (it needs root, or it has no source).

`TOOLBED_READ_ONLY=1` makes each command that writes fail. Use it for an agent that must not change the ledger.

## Import from session logs

`import` reads the session logs of Claude Code, Codex, omp, and OpenCode from the last 30 days. It groups each command by the repository of its work folder, finds the manager and the source of each tool, and puts each tool in one group: yours (many repositories), project (one repository), base (a tool that each machine has), ad-hoc (few sessions), noise (a common word), or declared (already in a layer). Shell history is read only with `--used-by shell`.

```text
$ toolbed import --from brew
9 sessions (claude, codex, omp, opencode) · 9 files · 2 packages · grouped by repository root

yours: 3 or more projects → tools:
gh  2.0.0  9 sessions  a 3, b 3, c 3  github:cli/cli
jq  1.7.1  9 sessions  a 3, b 3, c 3  aqua:jqlang/jq

next: toolbed import --from brew --select gh,jq --yes
```

On a terminal, a picker shows the groups and asks once for the base tools. Without a terminal, `import` prints the plan and exits 2: run it again with `--select <names> --yes`. `--json` prints the plan and writes nothing. A project tool goes into `.toolbed.yaml` at the repository root with `--project-file`. `--log-root LABEL=KIND:PATH` adds a log root or a history file; for `claude`, `codex`, `omp`, and `opencode`, `PATH` is the harness home. `import` never installs a tool. The package `sessionlog` reads the logs and is public.

## Sets

A set carries the entries, the lock, and the copies of skills that exist only on one machine to another person or machine. `export` writes a set. `add` takes a set file or an `https` address, checks each hash, shows what the set adds, asks one time, unpacks it under `<home>/sets/<name>/`, adds one include line, merges the lock entries, and runs a sync. `remove set:<name>` removes the include, the set folder after a backup, the skill links, and the tool lock entries, and never uninstalls a copy or deletes a login.

`export` writes a gzip tar with `manifest.json`, `toolbed.yaml`, `toolbed.lock`, and a copy of each skill that has no public source. A command skill and a git skill travel as their source and lock hash. Toolbed asks one time for each own or local skill before it copies the skill. It refuses a file that looks like a secret, skips `.git`, `node_modules`, and `.DS_Store`, and keeps the file modes.

```text
$ toolbed export --from ~/agents/web-researcher/toolbed.yaml -o web-researcher.toolbed.tgz
$ toolbed export gh jq --yaml > cli-basics.toolbed.yaml
$ toolbed add ./web-researcher.toolbed.tgz
$ toolbed remove set:web-researcher
```

With `--yaml`, toolbed writes one text file with the entries and a `lock:` key when no skill must travel as files. A set never holds logins, tokens, env values, state folders, or binaries. The skill travel rule is the same for export and sync: a skill with a public source travels as its source and hash; a skill with no public source travels as a copy under `skills/<name>/`, and the receiver gets the copy that the set carries. A new hash of a set skill moves the lock with a report line and a skill changed event.

`toolbed.ExportName` gives the set name of an output file. `toolbed.LintPortable` checks a config that can travel. The public package `setpack` writes the tar, its manifest, and reads or unpacks a set with `Open` and `Archive`. `Bed.FetchSet`, `Bed.AddSet`, and `Bed.RemoveSet` receive and remove sets. The contract files `contract/set-manifest.v1.json`, `contract/export-report.v1.json`, and `contract/set-plan.v1.json` show the shapes.

## Use it as a library

```go
bed, err := toolbed.Open(ctx, toolbed.Options{
	Home:     home,
	Path:     os.Getenv("PATH"),
	WorkDir:  wd,
	UserHome: userHome,
	Asker:    asker,
	Events:   func(e toolbed.Event) { fmt.Println(e.Kind, e.Tool, e.Text) },
})
rep, err := bed.Sync(ctx, toolbed.SyncOptions{})
hooks, err := bed.Hooks().Status(ctx, harness.HookSelect{})
```

The library asks questions through the `Asker` that the caller gives, and sends progress to `Events`. A product mounts the command tree under its own binary with `cli.Command` or `cli.Run`, and gives its own layer in `cli.Options.Layers`.

A product that needs one exact version of a tool for itself calls `Bed.Exact`. It gives the version and the download and SHA-256 of each platform. The copy does not depend on the tools of the person: it is not in a layer or the lock and gets no link or stub in `<home>/bin`. With `ExactOptions.Install`, toolbed installs a missing copy with its pinned mise. There is no command for this.

## License

MIT
