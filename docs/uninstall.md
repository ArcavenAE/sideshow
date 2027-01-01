# Uninstalling a pack

```sh
sideshow uninstall <pack>             # list what would go, remove nothing
sideshow uninstall <pack> --yes       # remove every version
sideshow uninstall <pack>@<version> --yes   # remove one version
```

## Before you start: every repo that enabled it

Order matters. The pack's own cleanup runs only while it is still enabled, so
in each repo:

```sh
cd /path/to/repo
sideshow deactivate <pack>   # removes the default-agent flip
sideshow disable <pack>      # removes what enable wrote
```

`uninstall` refuses while the ledger says a repo still has one of the versions
enabled, and names the repos. For a repo that no longer exists, run
`sideshow disable <pack> --repo <its old path>` to clear the row.

## What it removes

Only what sideshow wrote and recorded:

- skills and commands that `commands sync` recorded in its manifest;
- the rendered copy under the sideshow data dir (`bound/`);
- the store version folders and the `current` link;
- the pack's registry entry.

It refuses the active version while other versions remain; run
`sideshow use <pack> <other>` first.

## What it leaves, and how to finish by hand

| Residue | Where | Note |
|---|---|---|
| Read permission for the store | `permissions.allow` in `~/.claude/settings.json` or a project's `.claude/settings.json` | One entry covers every pack. Remove it only after the last pack is gone. |
| Custom-skill source registrations | `sideshow project unregister <pack> --repo <path>` | Run before uninstalling, per repo that ran `project init`. |
| Files from `project init` or `init --scope project` | in each repo, for example `_<pack>/` and `.gitignore` markers | `_<pack>-custom/` and `_<pack>-output/` are your work. Keep them. |
| Factory state | `.factory/` in each repo | Your work. Keep it. |
| Enablement left by another channel | `enabledPlugins` in settings | Not written by sideshow; see `claude-plugin-conversion-reference.md`. |
| macOS quarantine attributes | on files you downloaded | Harmless once the files are gone. |
