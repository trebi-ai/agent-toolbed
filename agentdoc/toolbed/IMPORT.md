# Import tools from session logs

`import` reads the session logs of Claude Code, Codex, omp, and OpenCode, and finds the commands that your sessions ran. It maps each command to the package that gives it on this machine. It groups the sessions by the repository of the work folder. It never installs a tool. It adds names to the config and writes their lock entries.

## Recipe: import the Homebrew tools of the past 30 days

1. Find the tools. This step writes nothing:

```bash
toolbed import --from brew --used-since 30d --json
```

2. Show the groups to the user. Give the name, the sessions, and the projects of each tool.
3. Ask the user about the base tools (git, python, go, coreutils, and others). Ask one time. They are not in the default selection.
4. Ask the user which tools to add. The `next` field of the JSON is the command for the default selection (yours and project).
5. Add the tools that the user agrees to. Use the same scan flags as in step 1:

```bash
toolbed import --from brew --used-since 30d --select jq,gh,sling --yes
```

6. Tell the user what changed. When a repository file changed, tell the user to commit it with git.

Do not run `toolbed sync` or a manager install after an import, unless the user asks.

## Groups

- yours: the tool ran in 3 or more projects, with at least `--min-sessions` sessions in each. It goes to `tools:` in `toolbed.yaml`. It is selected.
- project: the tool ran in 1 or 2 such projects. It goes to `tools:`, or with `--project-file` to `.toolbed.yaml` of each repository. It is selected.
- base: git, python, go, coreutils, and other tools that most machines have. Not selected. Ask once.
- ad-hoc: the tool ran in fewer than `--min-sessions` sessions, or in no project with that many. Not selected and not locked.
- declared: a layer declares the tool already. Import skips it.
- noise: the only matches are common words, such as `import` in a pasted script. Import hides it.

A project is the repository root of the work folder. A git worktree, and a folder in `.wt/<task>/`, counts as its main repository. A folder that is not in a repository counts as its own project. The home folder and the temp folders are no project.

## Flags

- `--from brew,go,cargo,npm,uv`: the managers to read. The default is each manager of this machine.
- `--used-since 30d`: the time window: `30d`, `2w`, `36h`, or a date such as `2026-11-01`. `--since` is the same flag.
- `--used-by claude,codex,omp,opencode,shell`: the logs to read. The default is all except `shell`. A shell history has no work folder and often no time, so its calls only add ad-hoc tools.
- `--min-sessions N`: the fewest sessions for a tool, and for a project of a tool. The default is 3.
- `--project-file`: write the project tools to the repository file of each repository. A folder that is not a repository gets the tool in `tools:`, and the result has a `skipped` entry.
- `--select a,b`: the tools to import. A package name (`imagemagick`) or a command name (`magick`) works. Together with `--yes`, it writes.
- `--yes` with no `--select`: import the default selection (yours and project).
- `--log-root LABEL=KIND:PATH`: one more log root or history file, for example the logs of another harness home. KIND is `claude`, `codex`, `omp`, `opencode`, `bash`, `zsh`, or `fish`. For `claude`, `codex`, `omp`, and `opencode`, PATH is the harness home.
- `--dry-run`: show the result and write nothing.

## Warnings

Each candidate has `warnings`. `no_source`: no exact source for other machines was found in 5 seconds. `close_version`: only a system manager gives the tool, so another machine can get a close version. `many_owners`: two packages give one command. `common_word`: one command is a common word. `lock_differs`: the lock has another version. `not_repository`: a project of the tool is a folder, not a repository.
