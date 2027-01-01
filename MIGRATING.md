# Workstreams v1 migration

v1 replaces per-workstream clones and type hooks with one home repository per
type, workstreams inside that home, and independent features within a workstream.
The installed v0 CLI, existing directories, and running terminals are unchanged
until you explicitly replace them. The latest published prerelease is
`v1.0.0-dev2`; the Herdr adapter requires a build from this source checkout until
the next release includes it. The final release will be `v1.0.0`.

## First setup

Keep using `~/.workstreams` as the configuration directory. Back it up before
replacing the v0 binary and shell wrapper, then convert each existing type's
`types/<key>/config.yaml` to schema 2. Do not run v0 against the converted data.
For example, an existing Istio type becomes:

```yaml
schema_version: 2
key: istio
name: istio
home:
  repository: git@github.com:liamawhite/istio-development.git
  path: ~/workstreams/istio
```

Remove legacy hook fields from type configurations; v1 does not run those hooks.
Every configured type needs its own home repository and checkout path. Preserve
the old configuration in the backup rather than leaving incompatible records in
the active `types/` directory. For a new installation or a new type, register it
with the CLI instead:

```sh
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
opens a picker for the active workstream. Use arrows or `j`/`k` to move, `/` to
filter, Enter to open, and `a` or Ctrl+N to create. Ctrl+N also creates while
filtering. Escape clears the filter before closing; Ctrl+C closes immediately.
Names derive immutable lowercase directory keys;
rename only changes the display name. Metadata uses schema 2 and stable UUIDs.
Identical workstream/feature keys in different types are independent.

The CLI creates task directories and metadata and opens the selected terminal
surface when a multiplexer is enabled. Root instructions, `.repos/`, source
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

`--multiplexer auto` selects the direct-socket Herdr adapter inside a Herdr-managed
terminal and `multiplexer.None` outside it. Use `--multiplexer none` to bypass
terminal operations or `--multiplexer herdr` to require Herdr explicitly. Backend
discovery and connection variables are contained in the composition layer;
command handlers and the domain do not inspect `HERDR_*` variables. Tests inject
recording mocks or isolated socket servers. Nothing in the interface launches an
agent. Archive is a data operation and does not kill terminal processes.

The adapter owns workspace/tab creation, focusing, and renaming. Every new shell
starts at the home root with explicit context. A new workstream has an `Overview`
tab without a feature; feature selection opens its named tab. The shell wrapper
remains necessary for changing the calling shell's directory and environment.
Popup bindings can call `workstreams --multiplexer herdr` and
`workstreams --multiplexer herdr feature`; a separate shell bridge no longer
needs to create or focus terminal surfaces. Sidebar styling and
optional display metadata synchronization remain independent Herdr configuration.

Local bindings live in `<config-dir>/multiplexers/herdr/` and associate stable task
IDs with a socket endpoint and verified terminal surfaces. Include these files in
local configuration backups; they are not shared task metadata. Display labels
are never sufficient to adopt an existing workspace or tab. Old shell-bridge
spaces have no adapter bindings and are left untouched; first use creates a new
managed surface. Do not retire the old space until its running work is accounted
for. If local bindings are lost, the adapter does not guess from a matching name.

A failed create response may mean Herdr created the surface before the connection
failed. The adapter retains pending operation state and reports this uncertainty
instead of automatically creating a duplicate. Keep the task metadata and inspect
the session before attempting recovery; do not delete state merely to bypass the
error.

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
