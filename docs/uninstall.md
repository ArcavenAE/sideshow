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

Nothing else may change the skills and commands folders while `uninstall` or
`commands sync` runs.

## What it removes

- A skill or command recorded in the `commands sync` manifest, while it holds
  the same files and bytes that sync writes from the store version (or from a
  registered custom-skill source). One that differs, has an added file, or that
  another pack also records is kept, named, and dropped from the manifest.
- From each store version folder and rendered copy (`bound/`), the files that
  `install` or `enable` listed as written, while they are unchanged, then the
  folders left empty. Anything added or changed stays and is named. The lists
  are kept under `filelists/` in the store.
- The `current` link, then the pack and `bound/` folders if they are empty.
- The pack's registry entry.

Other folders beside the versions, and staging folders an install left, are
kept and named. It refuses the active version while other versions remain; run
`sideshow use <pack> <other>` first.

A run that stops part way is finished by running the same command again. A
skill folder that was only half removed no longer matches what sync writes, so
it is kept and named. A run that stops after the last mark is gone and before
the empty pack folder goes can leave that folder and its `bound/` folder
empty.

## Versions installed by an older sideshow

A version installed before file lists has none, so `uninstall` refuses it. Run
`sideshow install <pack> --from <source> --force` first. That writes over the
files the source also has, so your edits to those are lost, and it keeps every
other file. A library, which `--force` does not accept, is removed if it still
matches its recorded tree hash. A rendered copy with no list is kept and named.

If the source of such a version is gone, remove its folder by hand, then run
`sideshow uninstall <pack>`. That version's file list under `filelists/` and
its rendered copy under `bound/` can stay behind.

A file list that is damaged or belongs to another folder is refused when the
folder it lists is still there: move it aside, then run the same command again.

After `uninstall <pack>@<version>`, a version folder that kept files can still
look like a version to `use` and `list`.

Skills synced by an older sideshow that differ from what this one writes are
kept. Run `sideshow commands sync` first if the list shows skills you did not
edit. A custom skill whose source holds a link is kept for the same reason.

## When it refuses

Before the first removal, it refuses and names the path when:

- the manifest records something that is not directly in the skills or
  commands folder (for example, sync ran with another `CLAUDE_CONFIG_DIR`;
  run uninstall with that value);
- the skills or commands folder leads into `.git`, `.factory`, a worktree or a
  custom or output tree;
- `sync-manifest.yaml` or `registry.yaml` is a link out of the store, or a
  version or rendered folder is not at its own place in the store;
- a version or rendered folder holds `.git`, `.factory`, a worktree or a
  custom or output tree (a pack installed from the root of a checkout has
  `.git`; remove that one by hand);
- `current` would be removed and is not a link;
- a file list is a link or is not at its own place under `filelists/`, or the
  folder it lists is still there and the list is damaged or belongs to another
  folder;
- a version with files has no file list (see above);
- `repo-bindings.yaml` has a row that cannot be matched to a repo, or whose
  version and store path do not agree;
- the pack name is spelled differently from its store folder.

`uninstall`, `install`, `use`, `commands sync` and `enable` take one lock on
the store and wait for each other. The lock covers those five; run uninstall
while nothing else is editing the skills, commands or store folders. On a
system without the lock, they refuse.

A skill or command that an interrupted process left partly removed stays. The
next `commands sync` or `uninstall` names it once and no longer records it. When
a removal returns an error, uninstall stops, says so and keeps the record.

## What it leaves, and how to finish by hand

| Residue | Where | Note |
|---|---|---|
| Read permission for the store | `permissions.allow` in `~/.claude/settings.json` or a project's `.claude/settings.local.json` | One entry covers every pack. When the last pack goes, `uninstall` asks about your settings file and the current folder's, with `--yes` too; only `y` or `yes` removes it. Other projects' files are yours to edit. |
| Custom-skill source registrations | `sideshow project unregister <pack> --repo <path>` | Run before uninstalling, per repo that ran `project init`. |
| Files from `project init` or `init --scope project` | in each repo, for example `_<pack>/` and `.gitignore` markers | `_<pack>-custom/` and `_<pack>-output/` are your work. Keep them. |
| Factory state | `.factory/` in each repo | Your work. Keep it. |
| Enablement left by another channel | `enabledPlugins` in settings | Not written by sideshow; see `claude-plugin-conversion-reference.md`. |
| macOS quarantine attributes | on files you downloaded | Harmless once the files are gone. |
