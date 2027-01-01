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

- A skill or command recorded in the `commands sync` manifest, while it holds
  the same files and bytes that sync writes from the store version (or from a
  registered custom-skill source). One that differs, has an added file, or that
  another pack also records is kept, named, and dropped from the manifest.
- The rendered copy under the sideshow data dir (`bound/`).
- Each store version folder whose `pack.yaml` or other version manifest names
  it, that the registry holds a hash for, or whose install did not finish.
  Other folders beside them are kept and named. A file you added inside a
  version folder goes with it.
- The `current` link, then the pack and `bound/` folders if they are empty.
- The pack's registry entry.

It refuses the active version while other versions remain; run
`sideshow use <pack> <other>` first.

## When it refuses

Nothing is removed, and the message names the path, when:

- the manifest records something that is not directly in the skills or
  commands folder (for example, sync ran with another `CLAUDE_CONFIG_DIR`;
  run uninstall with that value);
- `sync-manifest.yaml` or `registry.yaml` is a link out of the store, or a
  version or rendered folder is not at its own place in the store;
- a version or rendered folder holds `.git`, `.factory`, a worktree or a
  custom or output tree;
- `current` is not a link;
- `repo-bindings.yaml` has a row that cannot be matched to a repo or version;
- the pack name is spelled differently from its store folder.

Uninstall, install, use, sync and enable take one lock on the store and wait
for each other.

## What it leaves, and how to finish by hand

| Residue | Where | Note |
|---|---|---|
| Read permission for the store | `permissions.allow` in `~/.claude/settings.json` or a project's `.claude/settings.json` | One entry covers every pack. Remove it only after the last pack is gone. |
| Custom-skill source registrations | `sideshow project unregister <pack> --repo <path>` | Run before uninstalling, per repo that ran `project init`. |
| Files from `project init` or `init --scope project` | in each repo, for example `_<pack>/` and `.gitignore` markers | `_<pack>-custom/` and `_<pack>-output/` are your work. Keep them. |
| Factory state | `.factory/` in each repo | Your work. Keep it. |
| Enablement left by another channel | `enabledPlugins` in settings | Not written by sideshow; see `claude-plugin-conversion-reference.md`. |
| macOS quarantine attributes | on files you downloaded | Harmless once the files are gone. |
