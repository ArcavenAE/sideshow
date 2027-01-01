# Consumer-Repo Convention

**Status:** committed, session-029 (aae-orc-794h)

How to use a sideshow-managed content pack (bmad, vsdd, etc.) in a
project repo, without conflicting with sideshow's user-scope
installation or with other people collaborating on the same project.

## Audience

Someone who has installed sideshow, pulled in a pack via `sideshow
install <pack>`, and now wants to *use* that pack in a specific
repo.

## The split: user-scope vs project-scope

```
~/                                       USER-SCOPE (sideshow-managed)
├── .local/share/sideshow/packs/         ── pack content, versioned
│   └── bmad/
│       ├── 6.3.0/                       ── immutable pack install
│       └── current -> 6.3.0
└── .claude/skills/                      ── tool bindings, sideshow-synced
    └── bmad-*/                          ── bmad skills (all 97 for 6.3.0)

project-repo/                            PROJECT-SCOPE (per-repo)
├── _bmad-custom/                        ── CHECKED IN: overrides
│   ├── agents/                          ──   project-specific agents (TOML)
│   ├── skills/                          ──   custom-built skills (bmb output;
│   │   └── <name>/SKILL.md              ──   bound to ~/.claude/skills/ on sync)
│   ├── workflows/                       ──   per-workflow customize.toml
│   ├── config.toml                      ──   pack-level customization
│   └── memories/                        ──   project-specific context
├── _bmad-output/                        ── CHECKED IN: the project's deliverables
│   ├── planning-artifacts/              ──   PRDs, stories, decisions
│   └── implementation-artifacts/        ──   implementation docs
├── _bmad/                               ── GITIGNORED: sideshow scaffolding
│   └── custom/  -> ../_bmad-custom/     ──   bridge symlink to checked-in dir
│                                            (bmad-customize and the bmad runtime
│                                             read/write through this symlink;
│                                             pack content itself stays at
│                                             user-scope)
└── .claude/                             ── GITIGNORED: tool binding duplicates
    └── skills/bmad-*/                        (sideshow syncs user-scope; these
                                              are redundant if present)
```

## What goes where

| Path in consumer repo | Action | Why |
|---|---|---|
| `_<pack>-custom/`     | **Check in**  | Project-specific overrides. These ARE the project's choices. |
| `_<pack>-output/`     | **Check in**  | Agent-produced deliverables (PRDs, stories, architecture, implementation docs). These ARE the project's output. |
| `_<pack>/`            | **Gitignore** | Pack content lives at `~/.local/share/sideshow/packs/<pack>/<v>/`. If present in-project beyond the customization-bridge symlink, it's stale from an upstream installer run — do not commit. |
| `_<pack>/custom/` (symlink) | **Gitignore** (the link itself; target is checked in) | Customization-bridge symlink → `../_<pack>-custom/`. Created at `sideshow project init` for packs that ship an upstream `custom/` sub-convention (bmad 6.4+). Lets upstream's `bmad-customize` skill and runtime resolver write to the checked-in per-repo dir. See [`customization-bridge.md`](customization-bridge.md). |
| `.claude/commands/<pack>-*.md` | **Gitignore** | sideshow syncs to `~/.claude/commands/` at user-scope. Per-project duplicates conflict. |
| `.claude/skills/<pack>-*/`     | **Gitignore** | sideshow syncs to `~/.claude/skills/` at user-scope. Per-project duplicates conflict. |
| `_<pack>-custom/skills/<name>/` | **Check in** | Custom-built skills (bmb-authored agents, project-local skills). Each dir needs a `SKILL.md` entry point. Bound to `~/.claude/skills/` on `commands sync` via the custom-sources registry (repo registered by `sideshow project init <pack>`, or auto-registered when sync runs inside the repo). Pack canonical ids win name collisions. Copied verbatim — no path rewrites, no fallback footer. |
| `sideshow.lock`       | **Check in**  | Declares the pack versions a clone needs. `sideshow setup` reads it. See [Second developer](#second-developer). |

**Previous design note:** sideshow's original charter said
`_<pack>-output/` was *gitignored*. That was wrong — it confused
scaffolding with deliverables. The dir holds the user's generated
artifacts, and those belong in version control. Session-029 corrected
this.

## Second developer

A clone carries `.factory/` state and `_<pack>-custom/`, but not the pack:
each machine installs and enables it once. The repo says which, in a
committed `sideshow.lock` at its root:

```toml
schema_version = "0.1.0"

[packs.vsdd-factory]
version = "1.0.0-rc.23"       # exact version, no ranges
activation_required = true    # each developer enables it in this repo
# sha256 = "<digest>"         # optional: pin the signed release tarball
```

After cloning:

```sh
gh release download vsdd-factory-v1.0.0-rc.23 -R ArcavenAE/sideshow-packs -D ~/Downloads/vsdd-factory
sideshow setup --from vsdd-factory=$HOME/Downloads/vsdd-factory
sideshow activate vsdd-factory   # optional: make its agent the repo default
```

What `setup` does, for each declared pack:

- Installs the version if the store lacks it, from the `--from` path. It does
  not download. A signed release folder is verified as `sideshow install`
  verifies it (needs `cosign`). A plain directory is accepted unverified,
  unless the lock pins `sha256`.
- Leaves the machine's active version as it was, except on a pack's first
  install.
- Enables it in this repo at scope `local` when `activation_required` is
  true, so machine paths stay in `.claude/settings.local.json`, which you
  keep out of git. The committed `.claude/settings.json` is not written.
- Never activates a persona and writes no Claude Code permissions.

A lock may declare several packs, but **only one of them may set
`activation_required = true`**: each enabled pack sets `CLAUDE_PLUGIN_ROOT` in
the repo, which holds one value. `setup` refuses a lock that asks for two.

`setup` writes links with absolute paths into the repo. Git would commit them,
and they would dangle on the next machine, so ignore them (no trailing slash:
git does not match a link against one). The prefix is the pack's binding
prefix, `vsdd` for vsdd-factory:

```gitignore
/.claude/settings.local.json
/.claude/agents/vsdd-*
/.claude/skills/vsdd-*
/plugins/vsdd-factory
```

Before changing anything it checks the lock, the store, the registry, the
ledger, each source (verifying a signed release unpacks it to temporary
storage) and, where activation is asked for, everything `enable` checks before it
writes. What can still fail is the writing itself, which `--dry-run` does not
try. An install that did not finish, or is still running, is refused with the `sideshow install
--force` command that writes over it; `setup` never does that by itself. Only
`setup` reads the unfinished mark: `list`, `use`, `enable` and `doctor` do not
report it, so run `setup` after an install that failed. A repo
recorded as enabled is refused when recorded files are missing (a fresh clone
at a used path) or when it was enabled at scope `project`. Libraries are not
installed by `setup`.
It refuses when
another version is already enabled in the repo (run `sideshow disable <pack>`
first), when a `--from` path holds another version, and on an unknown key or
`schema_version` in the lock. Running it again changes nothing. `--dry-run`
prints what it would do. A `sha256` pin on a version already in the store is
compared only when the store recorded its digest; otherwise `setup` says it
did not re-check.

## Installer flag guidance

When you run an upstream installer (e.g. `npx bmad-method install`)
inside a sideshow-managed repo — which you may need to do for some
workflows — **always pass `--tools none`**. Otherwise the installer
writes `.claude/skills/<pack>-*/` into the project, which duplicates
what sideshow already syncs to user-scope.

Running the upstream installer AT ALL in a sideshow-managed repo is
discouraged. sideshow install is the canonical path. The ArcavenAE
frozen-composition pipeline (aae-orc-ibil) eliminates the need for
local npx entirely — signed tarballs are fetched and verified, never
executed.

## Two-system conflict model

Scenario: person A on machine 1, person B on machine 2, both working
on the same repo. Both use sideshow to consume bmad.

Each person's sideshow writes to **their own** user-scope:
- A's `~/.local/share/sideshow/packs/bmad/` is entirely separate from B's.
- A's `~/.claude/skills/` is entirely separate from B's.

The only state that ends up in the repo is per-project:
- `_<pack>-custom/` — regular mergeable files; conflicts resolved the
  usual way.
- `_<pack>-output/` — same.

Conflicts across systems happen ONLY where they'd happen without
sideshow (editing the same project file). sideshow itself cannot cause
cross-machine corruption because it doesn't commit anything.

**Version drift** is a separate issue. If A has bmad@6.3.0 and B has
bmad@6.2.2, `_<pack>-custom/` content may reference pack features
only one version supports. `sideshow.lock` (aae-orc-333y) pins
the exact version at repo level so collaborators converge.

## Template `.gitignore` fragment

Drop this at the bottom of your project's `.gitignore`, or let
`sideshow project init <pack>` (aae-orc-f6ei) add it for you with
marker sentinels:

```gitignore
# managed by sideshow — do not edit within markers
# sideshow:gitignore:bmad:begin
/_bmad/
/.claude/commands/bmad-*.md
/.claude/skills/bmad-*/
# sideshow:gitignore:bmad:end
```

The markers let sideshow update entries idempotently when pack
versions change.

Per-pack packs ship their own gitignore entries via `pack.yaml`'s
`distribute.gitignore` list (f6ei). The fragment above is derived
from bmad's pack.yaml once it's declared.

## FAQ

**Q: If I committed `_bmad/` by accident, should I remove it?**
Yes. `git rm -rf _bmad/` + add the gitignore entry. The content lives
at `~/.local/share/sideshow/packs/bmad/current/` — nothing lost.

**Q: What about `docs/` that bmad's installer writes?**
That's a placeholder for your project knowledge. Check in, gitignore,
or remove per your preference. Not a pack artifact.

**Q: What about `_bmad-output/planning-artifacts/` subdirectories the
installer creates empty?**
Check them in. They'll fill up as your workflows run. The directory
structure conveys intent even if initial contents are empty.

**Q: Can I use sideshow-managed bmad AND keep a local `_bmad/`
install for offline work?**
You can, but it defeats the point. The user-scope install is designed
to be the single source of truth. If you need offline: cache the
sideshow user-scope pack store (`~/.local/share/sideshow/packs/`) on
the offline machine via rsync or similar.

**Q: An agent says "The output folder is `_bmad-output`, because
`_bmad/config.toml` is missing." What does that mean?**
The repo is not bound to the installed pack, or the `_bmad/config.toml`
link points at a pack version that is no longer there (a dangling link
after a version switch). The bmad skills read their settings through
`_bmad/scripts/resolve_config.py`, which needs that file. Without it the
skills carry on with neutral defaults, so `user_name`, language and module
settings are not applied. In a repo with no `_bmad/scripts` at all, party
mode also finds no installed roster and casts its seats inline with memory
off. Run `sideshow project init bmad` in the repo to bind it; output still
lands in `_bmad-output/`. `sideshow project init` and `sideshow commands
sync` print one warning when `_bmad/config.toml` does not resolve, and the
warning names the same command.

## Related

- `aae-orc-794h` — this doc (shipped).
- `aae-orc-f6ei` — sideshow distributes the gitignore fragment (next).
- `aae-orc-333y` — `sideshow.lock` for cross-user version pinning.
- `aae-orc-d9a3` — stale-binding cleanup on pack version transition.
- `aae-orc-5g9m` — `customization-bridge.md` (this doc's companion).
- `aae-orc-mkpo` — bridge symlink implementation.
- sideshow/charter.md — canonical design shapes.
