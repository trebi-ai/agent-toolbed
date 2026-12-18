# Send and receive a set of tools

A set holds the entries, the lock, and the skill copies that exist only on one machine. `toolbed export` makes a set. `toolbed add` takes a set file or an https address, shows what the set adds, asks one time, and adds one include. `toolbed remove set:<name>` removes the include and the set folder.

A set never holds logins, tokens, env values, state folders, or binaries. It refuses a file that looks like a secret. The format is a gzip tar with `manifest.json` first, or one YAML file with a top `lock:` key when no skill must travel as files.

## Rules for agents

- Show the plan before you add a set. Run `toolbed add <file> --dry-run`.
- Ask the user before you run `toolbed add <file>`, unless the user asked for that set already.
- Do not edit a set file by hand. The manifest hash of each file must match.
- `remove set:<name>` never uninstalls a copy and never deletes a login.

## Make and receive a set

```bash
toolbed export gh jq -o cli-basics.toolbed.tgz
toolbed add ./cli-basics.toolbed.tgz
toolbed remove set:cli-basics
```

A skill with a public source travels as its source and lock hash. A skill with no public source travels as a copy in the set under `skills/<name>/`. The receiver gets the copy that the set carries, so a new hash moves the lock with a report line and a skill changed event. `set:<name>` resolves to `skills/<name>` next to the config file of the set.
