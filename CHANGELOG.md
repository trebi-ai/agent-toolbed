# Changelog

## Unreleased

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
