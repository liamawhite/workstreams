# workstreams

Manage independent features inside workstreams, with one home repository per type.
Every selected shell starts at the home root with explicit task context. Home
repositories own agent instructions, shared Git storage, and feature worktrees.

## Installation

Download the archive for your platform from the [releases page](https://github.com/liamawhite/workstreams/releases)
and put the binary on your `PATH`. Each archive includes `workstreams.sh` and
this README.

Or install from a checkout of this source:

```sh
go install .
```

Source the matching shell wrapper in bash or zsh:

```sh
source /path/to/workstreams.sh
```

It changes to the selected home root and exports the task context. The wrapper
reads NUL-delimited fields from the Go CLI without Python, jq, or `eval`.

## Types and home repositories

Each type has an independent home repository and local checkout. Configuration
stays in `~/.workstreams`. For a new type:

```sh
workstreams types add istio \
  --repository git@github.com:liamawhite/istio-development.git
workstreams home setup --type istio
workstreams types list
```

Type homes default to `~/workstreams/<type-key>/`, so the Istio home above is
`~/workstreams/istio/`. The directory key is derived from the type's name. Use
`--home /another/path` with `types add` to override it. The selected absolute path
is stored in the type's existing `home.path` field in
`~/.workstreams/types/<type-key>/config.yaml` (or under the selected configuration
directory). Existing configured homes are unchanged.

Adding a type registers its configuration. Setup clones a missing home once or
validates its existing Git root and origin. It does not reset existing work,
change remotes, or run old type hooks. Add other
types with their own repository URLs and distinct home paths. Configuration lives
in `types/<key>/config.yaml` within the selected configuration directory.

## Workstreams and features

```sh
workstreams add gateway-improvements --type istio
workstreams feature add connection-draining
workstreams feature add certificate-reload
workstreams feature switch connection-draining
workstreams feature open connection-draining certificate-reload
workstreams feature list
```

Run `workstreams` to open the workstream picker, or `workstreams feature` for the
current workstream's feature picker. Use arrows or `j`/`k` to navigate, Enter to
open, `/` to filter, and `a` or Ctrl+N to create. Escape clears a filter before
closing the picker; Ctrl+C closes from any state. During filtering, Ctrl+N creates
while ordinary letters remain search text.

In the feature picker, Space toggles a feature and Enter opens the selected set.
With nothing selected, Enter opens the highlighted feature. Workstream and type
pickers remain single-selection.

`feature switch` and its `feature open` alias accept multiple keys from the same
workstream. Features open in the supplied order, with duplicates ignored; the
last distinct feature becomes active and supplies the shell context. All selected
features are validated before opening any tabs. If terminal opening fails midway,
the CLI reports what opened and retains those tabs for a retry.

Without shell integration, supply explicit selectors:

```sh
workstreams feature switch connection-draining \
  --type istio --workstream gateway-improvements
```

Workstream keys are unique within their type; feature keys are unique within
their workstream. The same keys can exist independently across different types.
Display names can change without moving directories or changing stable IDs:

```sh
workstreams feature rename connection-draining 'Connection draining'
workstreams feature archive certificate-reload
workstreams feature list --all
workstreams feature restore certificate-reload
```

Archiving a feature removes its registered source worktrees and their local
branches from the shared `.repos` stores. Metadata and notes stay in the home;
remote branches are retained. Archiving discards modified, untracked, and ignored
files in those source worktrees and deletes their local branches even when their
commits have not been pushed or merged. Locked feature worktrees are removed too.
No remote connection is needed. Commit and push anything you want to keep before
archiving. Ownership checks still prevent removal of unrelated checkouts or a
branch checked out elsewhere.

An interrupted cleanup leaves the feature active and records progress in
`.archive-cleanup.yaml` in the feature directory. Retry the archive command to
finish. Restoring a feature makes its metadata active again; recreate its source
worktrees when resuming work. Archiving a whole workstream remains metadata-only.

## Directory layout

```text
~/workstreams/istio/              # istio-development home checkout
  AGENTS.md
  CLAUDE.md
  .repos/                         # shared Git storage, owned by home tooling
  workstreams/
    gateway-improvements/
      .workstream.yaml
      features/
        connection-draining/
          .feature.yaml
          istio/                  # worktree, created by home tooling
        certificate-reload/
          .feature.yaml
          istio/
          envoy/
```

Workstreams creates task directories and metadata. The home repo's instructions
and helpers create shared source repositories and independent feature worktrees.
Agents are started manually at the home root and inherit the selected task context.

## Scripting and shell prompts

```sh
workstreams current               # active workstream's display name
workstreams context --json        # complete identity, paths, and environment
```

Because every shell can share the home root, identity comes from explicit
selectors, an injected multiplexer backend, or validated shell context rather than
from the current directory alone. Selecting a workstream clears stale feature
variables. Run `workstreams --help` for all commands and flags.

## Herdr integration

Terminal operations use a backend-neutral `Multiplexer` interface. Inside a
Herdr-managed shell or popup, the default `--multiplexer auto` selects the Herdr
adapter. It talks directly to the local socket; the Herdr CLI, Python, and jq are
not required for these operations. Outside Herdr, the same commands use
ordinary-shell behavior.

Selecting a workstream creates or focuses its workspace. Selecting a feature
creates or focuses its named tab. New shells start at the home repository root
with the selected task environment. An initial workstream tab is named
`Overview` and has no feature assigned. Workstreams never launches or prompts an
agent; start agents manually from feature shells.

Backend selection can be overridden for a command:

```sh
workstreams --multiplexer none switch gateway-improvements --type istio
workstreams --multiplexer herdr feature switch connection-draining
```

`none` bypasses terminal integration while retaining shell context handoff.
`herdr` requires a Herdr-managed terminal and reports missing connection context
instead of falling back silently. Discovery belongs to the application boundary;
workflow services and command handlers receive the injected interface.

Terminal bindings are local state under
`<config-dir>/multiplexers/herdr/`, scoped to the socket endpoint and stable task
IDs. Workspace and tab labels are presentation, not identity. Renaming a task
updates its managed surface without moving directories. Closed surfaces are
recreated when reopened; unrelated spaces with matching labels are never adopted.
Keep the binding state when moving an existing configuration.
Bindings use Herdr's workspace and tab IDs, which survive session restoration;
display metadata is not required for identity. Reuse requires a surviving bound
tab in the saved workspace. When replacing a session entirely instead of
restoring it, remove that socket's binding file so reused IDs are not mistaken
for the old session.

Spaces created by the earlier shell bridge have no adapter bindings. The first
adapter-managed selection creates a new surface rather than silently claiming an
old space. Existing processes and source checkouts remain intact. If a create
request loses its response, the adapter reports the uncertain operation instead
of retrying and risking duplicates. Task metadata remains saved for recovery.

Herdr popup commands can invoke `workstreams --multiplexer herdr` or
`workstreams --multiplexer herdr feature` directly. The shell wrapper still
performs shell-local directory and environment
switching; sidebar styling and optional display metadata synchronization remain
Herdr configuration.
