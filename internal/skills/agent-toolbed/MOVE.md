# Move tools and state

The config `toolbed.yaml` and the lock `toolbed.lock` tell another machine which tools to install and which version of each. They hold no local path.

## Move the tools to a new machine

1. Copy `~/.agent-toolbed/toolbed.yaml` and `~/.agent-toolbed/toolbed.lock` to the new machine, for example with a dotfiles repository.
2. On the new machine, run:

```bash
agent-toolbed setup
agent-toolbed sync --locked
```

`sync --locked` installs only the versions of the lock. It fails for a tool with no lock entry. A tool that only a system manager has can get a close version, and a manager that needs root prints its `sudo` command.

3. Run `agent-toolbed doctor` to check the result.

A repository lists its tools in `.agent-toolbed.yaml`. That file travels with `git clone`, so the new machine gets those needs too.

## Move the state of a tool

Not built yet: `state`. This version does not have the command.

A tool entry can name its state folder, for example `state: {path: ~/.sling, skip: [bin, logs]}`. The state command packs the state folders of the declared tools into one file, and unpacks it on the new machine:

```bash
agent-toolbed state pack --needs .agent-toolbed.yaml -o tools-state.tar
agent-toolbed state unpack tools-state.tar
```

Logins in the keychain of the system do not move. The user logs in again on the new machine.
