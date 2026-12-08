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
