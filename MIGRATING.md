# Workstreams v1 migration

v1 replaces per-workstream clones and type hooks with one home repository per
type, workstreams inside that home, and independent features within a workstream.
The installed v0 CLI, existing directories, and running terminals are unchanged
until you explicitly replace them. The first development release is
`v1.0.0-dev1`; publish the final implementation as `v1.0.0`.

## First setup

Keep a separate configuration directory during the pilot so the v0 CLI can keep
using its existing configuration. For example:

```sh
export WORKSTREAMS_CONFIG_DIR="$HOME/.config/workstreams-v1"
workstreams types add istio \
  --repository git@github.com:liamawhite/istio-development.git
workstreams home setup --type istio
```

New types default to `~/workstreams/<type-key>/`; this example registers
`~/workstreams/istio/`. `types add --home /another/path` selects an explicit
override. Type registration stores the resolved absolute path in the existing
type configuration's `home.path` field and does not clone until `home setup` or
workstream creation. Existing configured home paths remain
unchanged; this default does not move existing repositories or old workstreams.

If a legacy directory already occupies the default path, setup validates it and
refuses an incompatible checkout or non-repository directory. Choose an override
or migrate that directory deliberately; existing files are not overwritten.

Workstream `add` also ensures the home checkout exists. Setup validates an existing
checkout and its configured origin without fetching, resetting, or changing its remotes.
Use the exact origin URL stored in an existing checkout. New clones are staged
before being moved into place; clone failure leaves no initialized home.

Configure each additional type with its own repository URL and distinct home
path. Type configuration is stored at `types/<key>/config.yaml` inside the selected
configuration directory and can be edited there. Do not copy v0 hook-based
configuration into that directory: schema 0/unknown configurations are rejected
with migration guidance, and no legacy hooks execute.

## Workstreams and features

```sh
workstreams add gateway-improvements --type istio
workstreams feature add connection-draining --type istio --workstream gateway-improvements
workstreams feature switch connection-draining --type istio --workstream gateway-improvements
workstreams feature list --type istio --workstream gateway-improvements --json
workstreams feature rename connection-draining 'Connection draining' --type istio --workstream gateway-improvements
workstreams context --type istio --workstream gateway-improvements --feature connection-draining --json
```

Without arguments, `workstreams` opens a global picker. `workstreams feature`
opens a picker for the active workstream. Both support creation with `a` and
cancellation with Escape. Names derive immutable lowercase directory keys;
rename only changes the display name. Metadata uses schema 2 and stable UUIDs.
Identical workstream/feature keys in different types are independent.

The CLI creates directories and metadata only. Root instructions, `.repos/`, source
repository remotes, feature worktrees, and development setup belong to the home
repository. It never generates instructions, clones source dependencies, or
launches/prompts agents. Start agents manually at the home root.

## Shell integration

Source the v1 `workstreams.sh` from bash or zsh. The wrapper changes to the home
root and exports the selected context after successful creation or switching:

```sh
source /path/to/workstreams.sh
workstreams switch gateway-improvements --type istio
workstreams feature switch connection-draining
```

Agents inherit `WORKSTREAM_HOME`, `WORKSTREAM_TYPE`, `WORKSTREAM_ID`,
`WORKSTREAM_KEY`, `WORKSTREAM_DIR`, `WORKSTREAM_FEATURE_ID`,
`WORKSTREAM_FEATURE_KEY`, and `WORKSTREAM_FEATURE_DIR`. Selecting a workstream
clears feature variables. A manually started agent should resolve its task using
`workstreams context --json` as documented by the home's root instructions.

The v0 `WS_CHDIR:` stderr marker is gone. v1 uses `--context-file <path>` for a
structured handoff, JSON by default or `--context-format nul` for native shell
reads. The bundled wrapper reads NUL-delimited fields without `eval`, Python, or
jq. Diagnostics remain on stderr. Replace the old shell wrapper and binary
together; do not point the v0 wrapper at the new binary.

## Multiplexer boundary

Application lifecycle operations call `multiplexer.Multiplexer`, not a particular
terminal's CLI or socket. It supports current identity, opening/focusing a
workstream or feature, and renaming their terminal surfaces. Operations use stable
domain IDs rather than terminal IDs or display labels.

This first implementation uses `multiplexer.None` for ordinary-shell operation.
Tests inject recording mocks. The Herdr adapter, backend selection, terminal
bindings, and keyboard shortcuts are a subsequent implementation step. The CLI
and domain do not inspect `HERDR_*` variables. Nothing in the interface launches
an agent. Archive is a data operation and does not kill terminal processes.

## Retaining and migrating existing work

`archive` hides a workstream/feature from the default list or picker and retains
all files. `list --all` includes archived entries; `restore` makes them active
again. Recursive `remove`/`rm` is deliberately unavailable because Git worktrees
must be inspected and removed through the home repository's helpers.

For each old workstream, inventory untracked/uncommitted files, local branches,
unpushed commits, notes, and running agents. Create appropriate v1 workstreams and
features, import needed branches/commits into the home's shared Git storage, and
transfer unsaved work deliberately into feature worktrees. Verify the destination
before retiring old data. Do not move `.git` files or reset running checkouts.

Keep the v0 binary, its configuration, and old directories available until each
effort is migrated. Roll back by restoring the old binary and shell wrapper
together, using their old configuration. Never point the v0 CLI at v1 metadata.
