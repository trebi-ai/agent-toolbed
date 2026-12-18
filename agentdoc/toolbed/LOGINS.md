# Logins

A tool entry can have a login. `toolbed login` goes over each tool that needs a login: it runs the check, asks before it runs a login command, runs the OAuth login of a remote server, and asks for each env token that the store does not have. `toolbed ls` and `toolbed doctor` show the state of each login.

## Three kinds of login

| Kind | Config | Where the secret lives | Command |
| --- | --- | --- | --- |
| Tool login | `login: [...]` and `check: [...]` | The home of the tool, in its own files | `toolbed login <tool>` |
| Remote OAuth | `mcp: {url: ..., auth: oauth}` | The toolbed store: keychain, secret service, or file | `toolbed mcp login <tool>` |
| Env token | `mcp: {env: [NAME]}` | The toolbed store, or the env of the process | `toolbed login <tool>` |

A tool entry with `check:` only runs the check and reports the state. A check that fails and has no `login:` command gives a fix line. Each app and each product starts the same binary as the same user, so they all read the same login.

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

## Check and log in

1. Run `toolbed login --json` to see the results without a question. A result has `tool`, `kind`, `state`, `detail`, `ran`, and an optional `fix`. `detail` is the first line of the check output, the OAuth expiry, or `from the env`. It never holds a secret.
2. Run `toolbed login` on a terminal to answer the questions. With no terminal it asks nothing and prints the command to run.
3. Run `toolbed login <tool>` to check or log in to one tool. `--yes` answers yes to each question.

`login` exits 1 when a result is `failed` or `needed`. The states are `ok`, `needed`, `ended`, `failed`, and `skipped`.

## Move to a new machine

`state pack` moves the state folders of the tools. It moves the tool login (kind A). It does not move the toolbed store (kinds B and C): the OAuth login and each env token stay in the store of this machine.

`toolbed state ls` and `toolbed state pack` list each of those logins with `toolbed (<backend>)`, for example `toolbed (keychain)`. On the new machine, run the command that the plan gives: `toolbed login <tool>` or `toolbed mcp login <tool>`.

## The store

The store keeps OAuth tokens, env tokens, and own app secrets. It uses the keychain on macOS, Secret Service on Linux, and a file with mode 0600 in the toolbed home when neither is present. The config and the lock never hold a secret. The env value of a tool stays out of the cache file `cache/logins.json`, which keeps only the state, the detail, and the check time.
