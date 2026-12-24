# AGENTS.md

Instructions for humans and coding agents working in this repository.

toolbed is a public Go library and a binary. It is the ledger of the tools that the agents of one machine use: it records which tools they need, which manager installed each tool on this machine, and where another machine gets the same version. It is a ledger and a resolver, not a package manager: it does no dependency solving, it does not upgrade a manager of the user, it never runs sudo, and it never starts an admin process on Windows.

This file is the design contract. When this file and the code disagree, check the code, then fix this file.

Prefer types that own behavior. Prefer fewer, denser files. Prefer explicit wiring over package-level state. Do not make `util` packages, one-function files, or interfaces that have a single implementation.

## Concepts

- **Tool**: a name in a layer, for example `imagemagick`. A tool gives one or more commands.
- **Command**: a program name on PATH, for example `magick` and `convert`. The lock keeps the commands of each tool in `bins`.
- **Copy**: one file on PATH that a manager installed, or that a person put there. The first copy on PATH is the one that runs.
- **Manager**: a package manager of the machine (Homebrew, apt, npm, cargo, go, mise, and others).
- **Manager file**: a YAML file that tells how to detect a manager, list its packages, find the owner of a path, and give its install command. The built-in files are in `manager/builtin/`. A file in `<home>/managers/` with the same name replaces a built-in file.
- **Layer**: one source of tool names. In the order of priority: yours (`toolbed.yaml`), its includes in order (and their includes), product layers (a file that only a product writes, also `<home>/layers/*.yaml`) and their includes, repo (`.toolbed.yaml` at the root of a repository), needs (a needs file). For each field, the first layer that sets it wins.
- **Include layer**: a file that another layer names with `include:`. Each included file is one more layer right after the file that names it. A config file can also list `needs:`: tool names that another layer declares.
- **Lock entry**: the version, the source, the commands, the assets, the skills, and the MCP part of one tool in `toolbed.lock`. It holds no local path and not the manager that installed the tool here. "Installed by" is always checked live.
- **MCP part**: one MCP server of a tool. It is a local `command` or a remote `url` with no auth, OAuth, or bearer auth. `sync` writes one entry for each server into the user config of each installed target harness and records the names that it owns in `placed.json`. An entry of the user with the same name always wins. A local server with env names starts through `toolbed mcp exec`; a remote server starts through the `toolbed mcp connect` bridge. The lock keeps the declared part, never a path or a secret.
- **Skill**: one folder with a `SKILL.md`. A tool entry names one source: the skill standard of a CLI (`command`), a git source (`github:`), an own copy (`own`), or a local folder (`local:`). The one copy is in `<home>/skills/<name>/`; a variant is `<home>/skills/<name>@<variant>/`. The lock keeps the content hash of each skill, and the commit of a git source. A new hash of a command or git source is a note and the store keeps the locked copy; an own or local hash follows the copy with a report line and an event.
- **Instructions**: the global instruction file of each harness, for example `~/.claude/CLAUDE.md` and `~/.codex/AGENTS.md`. The top-level `instructions:` entry of the user file names one source: an own copy (`own`), a local file (`local:`), or a git file (`github:`). Sync keeps one copy in `<home>/instructions/AGENTS.md` and links the file of each target harness to it, with a backup and a record in `cache/placed.json`. The lock keeps the hash and the commit of a git source. A file of the user with other text always wins: toolbed never overwrites it.
- **Source**: where any machine gets the exact version: `github:`, `aqua:`, `go:`, `cargo:`, `npm:`, `pypi:`, `conda:`, or `system`. A `from` in a repository file counts only when the person trusts that repository (`Bed.TrustRepo`), as for a skill. A needs file keeps its `from`.
- **Platform**: an os and an arch, for example `darwin-arm64`.
- **Link** and **stub**: the files in `<home>/bin`. A link points to the one copy. A stub installs a declared tool at its first call. Links and stubs belong to this machine only. On Windows a link is `<command>.exe`, a hard link to the shim program, plus the sidecar `<command>.shim` with the target; a stub is a sidecar with no target. A `.cmd` or `.bat` target gets a `.cmd` forwarder.

## Boundaries

- toolbed is product neutral. Do not put a product name, a product env var, or product policy in the code, the docs, or a commit. A product gives its layer files, its command path, its `Asker`, and its `Events` through `toolbed.Options`. The organization path `trebi-ai/` is the only exception. `TestNoProductWords` checks this.
- The library reads no env var. The caller gives the PATH, the work folder, the user home, and `Getenv`. `cmd/toolbed` reads `TOOLBED_HOME` once.
- Vendor facts (the config folder, the skill folders, the global instruction file, and the user MCP file of each harness, and the stored sessions) come from agent-wire, through `harness.Facts` and `sessionlog`. The hook entries stay in `harness`. The module imports agent-wire and never imports agent-visor. agent-visor may import the module.

## Library first

Each command is one method of `Bed` (or of `harness.Hooks`) with a typed result. `cli` parses the flags, asks through its terminal `Asker`, and renders the text or JSON. `cli` imports no `internal/` package (`TestCLINoInternalImports`). A new command adds a line to the parity table (`TestCommandParity`).

The public API is the root package, `mcpauth`, `harness`, `manager`, `statepack`, `sessionlog`, `agentdoc`, and `cli`.

## Repository structure

```text
*.go                 # package toolbed: Home, Config, RepoFile, Layer, Set, Lock, Source, Platform, Bed, Which, Row
manager/             # manager files: format, Registry, Manager, owner lookup, probes
manager/builtin/     # the built-in manager files (embedded)
sessionlog/          # the shell calls of agent sessions (through agent-wire) and of shell history
cli/                 # the exported command tree; a product mounts it under its own binary
statepack/           # pack and unpack of the state folders of the tools; the login table (embedded)
contract/            # JSON fixtures of the state manifest and the state plan for products
cmd/toolbed/   # thin main
cmd/toolbed-shim/ # the shim program of <home>\bin on Windows
contract/            # the sidecar format that the shim and toolbed share
internal/mise/       # the pinned mise release (a zip with mise.exe on Windows), its private config root, mise.lock
internal/shimfile/   # the .shim sidecar: read and write
internal/fakebin/    # test isolation, fake manager programs, and a fake mise
internal/fileedit/   # the file editor with backups and the named marked blocks
harness/             # hooks of shells and harnesses, the Windows user PATH, the shell text, the vendor facts, and the placed record
mcpauth/             # the login store, the OAuth client, and the stdio bridge for MCP servers
agentdoc/            # the embedded skill for agents and the skills output
```

The root package is named `toolbed`, not `agenttoolbed`, so a call site reads `toolbed.Open`. The import path still names the module.

Dependency direction is one way:

```text
cmd/toolbed ──▶ cli ──▶ toolbed ──▶ manager
```

- `manager` imports only the leaf `internal/shimfile`, to follow a `.shim` file to its copy. `statepack`, `internal/mise`, and `internal/shimfile` import nothing from this repository. `sessionlog` imports agent-wire and nothing from this repository. `sessionlog` uses the command parser `shellcmd` of agent-wire. `mcpauth` imports only `internal/filelock` from this repository. `cli` maps a config `state:` entry to a `statepack.Entry`. The root package uses `sessionlog` for `import`, `mcpauth` for logins, and `internal/mise` and `internal/shimfile`.
- `cli` uses only the exported API of the root package, `mcpauth`, `manager`, `statepack`, `sessionlog`, `harness`, and `agentdoc`.
- `harness` imports agent-wire and `internal/fileedit`. `internal/fileedit` and `agentdoc` import nothing from this repository. The root package may import `harness` and `mcpauth`; `harness` never imports the root package.
- Only the root package, `mcpauth`, `manager`, `statepack`, `sessionlog`, `harness`, `agentdoc`, and `cli` are part of the public API. Put other code under `internal/`.

## Rules for files and the machine

- Write no file outside the home, except the repository file (`--project-file`), the shell files, the harness configs of the hook commands, the user MCP files of Claude Code, Claude Desktop, Codex, OpenCode, and Grok, the global instruction files of the harnesses, the `CLAUDE.md` and `GEMINI.md` that `instructions scan --fix` replaces in a repository, the state folders that `state unpack` writes, and the file of `state pack -o`. toolbed only reads the Cursor MCP file and never writes it. toolbed also writes links in the skill folders of the harnesses and of the repository of the work folder, and the marked block of `.git/info/exclude` with a backup. It changes and removes only the links and MCP entries that `cache/placed.json` lists. Make a backup in `<home>/backups/<time>/` before each change of a shell file, a harness config, an exclude file, or a file of a state folder.
- toolbed writes the global instruction file of each target harness (`~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md`, `~/.grok/AGENTS.md`, `~/.config/opencode/AGENTS.md`, `~/.omp/agent/AGENTS.md`, `~/.pi/agent/AGENTS.md`, or their env-moved paths) as a link to the one copy of the instructions, with a backup. It changes only the files that `placed.json` lists or that link to the one copy. A file with other text stays. Only the user file sets `instructions:`: an include and a product layer cannot. `instructions scan --fix` also replaces a `CLAUDE.md` or `GEMINI.md` of a repository that has other text than the `AGENTS.md` next to it: it asks first, backs up the old file, and writes the stub `@AGENTS.md`.
- No local path goes into the config or the lock. A path differs between machines. The exceptions are a `local:` skill source with `~/` in the yours layer, a `local:` instructions source in the user file, an absolute path in a product layer, and a `./` path in a repository file. An `include:` path can be a `~/` path, a relative path, `set:<name>`, or an absolute path. An absolute path gives a doctor note.
- `add`, `remove`, and `import` edit the text of the YAML file by entry, so the comments, the blank lines, and the order of the user stay.
- Each read-change-write of the config or the lock holds the advisory lock `<home>/cache/write.lock`, and reads the files again under it.
- `<home>/cache/placed.json` records each entry that toolbed writes outside its home. A link whose target is in `<home>/skills` is owned even with no record, and a link to the one copy of the instructions is owned even with no record.
- Each file write goes through a temporary file and a rename. Files have mode 0600 and folders 0700.
- Never change the PATH order of the user: the toolbed folder goes last.
- Never run sudo, and never start an admin process on Windows. For a manager that needs root, print the command and exit 127. Never run an uninstall command of a manager.
- On Windows, write the user PATH (`HKCU\Environment\Path`) only through `harness`, with a backup of the old value. Never write the machine PATH. Tests use a fake of the registry value.
- Each command takes `--json`, `--yes`, and `--config PATH`. Each command that writes takes `--dry-run`. In the read-only mode (`TOOLBED_READ_ONLY` or `cli.Options.ReadOnly`), each command that writes fails.
- Exit codes: 0 on success, 1 on an error, 2 on a usage error or on a question with no terminal and no `--yes`, 127 when a tool is not on this machine and nothing installed it.
- Install only through the pinned mise (`internal/mise`) or a manager that needs no root. Never use the mise of the user PATH. Never put mise shims on PATH: a link in `<home>/bin` points to the install folder.
- `<home>/bin/toolbed` belongs to the binary or to a product. Reconcile never removes it, and never touches a file that it did not write.

## State files

A state folder can hold logins and secrets. Never print or log the content of a state file or of a state archive. The archive has mode 0600. Unpack refuses an absolute name, `..`, and a link out of its folder, and writes through a temporary file and a rename. A test never reads a real state folder of the machine.

## Public API

This module is public, and products pin it. Treat an exported identifier as a promise.

- Return concrete types. Each product defines the small interface that it needs.
- Options are structs with an empty value that works. Add a field, do not add a positional argument.
- Statuses, kinds, layers, and platforms are closed enums declared once. Do not spell an enum value inline.
- Before v1.0.0, a breaking change is allowed. Write it in `CHANGELOG.md`.

## Types, methods, functions

- If several functions share the same first argument of type `T` / `*T`, they belong on `T` as methods.
- Put related state on a struct. Inject dependencies in `NewT(...)` or `Open(...)`.
- Unexported fields by default. Export a field only when it is part of the API and needs no invariant.
- Consistent receivers per type: all pointer or all value.
- Package-level functions are OK for constructors, pure conversions that do not belong to one type, and orchestration across two or more types (`manager.OwnerOf`).
- Do not extract a one-off function unless it is reused or it names a real concept.

## Files

One file per type or per topic, not one file per function.

- A new function goes in the existing file for its type or topic.
- Make a new file only for a new type or a second named concern.
- Forbidden: `helpers.go`, `utils.go`, `misc.go`, and files named after one function.
- A new manager is a new YAML file in `manager/builtin/`, not Go code. Add Go only for a probe that a YAML file cannot express (`go-buildinfo`).
- Tests: `foo_test.go` next to `foo.go`.

## Interfaces

- Accept interfaces, return concrete structs.
- Keep interfaces small and defined by the consumer. Do not define an interface for mocking.

## Constructors, wiring, state

- No package-level mutable state. Allowed package-level vars: sentinel errors, `regexp.MustCompile`, `//go:embed` contents, and `version`. Anything else needs `//nolint:gochecknoglobals` with a reason on the same line.
- No `init()`.
- Read env vars once, in `cmd/toolbed` or in the product.

## Context, errors, concurrency

- `context.Context` is the first argument of each function that does I/O, runs a command, or waits.
- Each manager command has a timeout: 3 s for detect, 20 s for a list.
- Wrap errors with context: `fmt.Errorf("read %s: %w", path, err)`. A config error names the file and the line.
- Sentinel errors at package level (`ErrInvalid`, `ErrNotFound`, `ErrNoRepository`, `ErrReadOnly`). Compare with `errors.Is`.
- Do not panic in library code.
- Do not ignore an error with `_ =` unless the reason is on that line.

## Logging

The library takes `Options.Logger`. When it is nil, the library uses `slog.Default()`. Libraries return errors; log at the edge. Never log an env value.

## Tests

- Table-driven tests next to the code that they cover. Use `t.Parallel()` when the test has no shared mutable state.
- Each test package has `func TestMain(m *testing.M) { fakebin.Main(m) }`. It sets a temporary `HOME` and `TOOLBED_HOME` and an empty `PATH`.
- A test never runs a real manager, a real mise, or a real harness, and never reaches the network. `fakebin.Main` sets a proxy that refuses each request; use a local `httptest` server for a download. `fakebin.Dir.Mise` makes a fake mise. The test with the build tag `live` downloads the real pinned mise; run it only by hand.
- Fake manager programs come from `fakebin.New(t)` on a temporary PATH that the test gives in `Options.Path`. They are links to one script, because some systems check each new program file at its first run, which is slow.
- The fake programs are sh scripts, so these tests skip on Windows. The other tests run there.
- The shim tests start real child processes. They have the build tag `windows_shim`: `go test -tags windows_shim ./cmd/toolbed-shim/`.
- Golden files live in `testdata/`. Write them again with `go test -run <Test> -update`, then read the diff.
- Run only the impacted tests: the tests of the code that you change, of the direct callers of a changed exported name, and of the readers of a changed shared file (a contract, a schema, a fixture). They must cover each changed behavior. Use `go test -race ./<package>/`. Do not run all tests. CI runs them.

## Lint and format

New code must pass:

```bash
GOWORK=off golangci-lint run ./...
GOWORK=off go vet ./...
GOWORK=off GOOS=windows go vet ./...
GOWORK=off go test -race ./<package>/   # each impacted package
```

See `.golangci.yaml`. It has the standard rules plus `bodyclose`, `errorlint`, `noctx`, `funlen` (80 lines, 60 statements), `gocyclo` (15), `funcorder`, and `gochecknoglobals`. CI runs the tests on the Linux and macOS runners and on Windows, and the linter on Linux, on each push and pull request.

- Format with `gofmt` and `goimports`. Do not hand-format imports.
- Do not add `//nolint` without a reason on the same line.
- Set `GOWORK=off` when a `go.work` file in a parent folder does not list this module.
- `go.mod` pins Go with the line `toolchain go1.26.5`. `mise.toml` sets `GOTOOLCHAIN` to the same version. Run `mise trust` once in each new clone or worktree. To change the version, change the `toolchain` line and `mise.toml` together.

## Releases

A tag `vX.Y.Z` runs `.github/workflows/release.yml`. It builds the binary for darwin, linux, and windows (amd64 and arm64), puts `toolbed-shim.exe` in each Windows zip, uploads the archives, `SHA256SUMS`, and `install.sh`, and writes `Formula/toolbed.rb` in `trebi-ai/homebrew-tap`.

## Prose

Write docs, comments, and commit messages in ASD-STE100 Simplified Technical English: one topic per sentence, active voice, present tense, short sentences. Docs use one paragraph per line with no hard wraps. Comments are brief. Name no product and no ticket.

## What not to do

- Do not put product words or product policy in this repository.
- Do not add dependency solving, upgrades of the managers of the user, or sudo.
- Do not store a local path or "installed by" in the config or the lock.
- Do not write a file outside the home without a backup.
- Do not add a package-level helper for logic that is used once and belongs on an existing type.
