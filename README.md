# workstreams

Manage independent features inside workstreams, with one home repository per type.
Every selected shell starts at the home root with explicit task context. Home
repositories own agent instructions, shared Git storage, and feature worktrees.

**v1 is a breaking change.** Read [MIGRATING.md](MIGRATING.md) before replacing a
v0 binary or shell wrapper. The first development release is `v1.0.0-dev1`.

## Installation

Download the archive for your platform from the [releases page](https://github.com/liamawhite/workstreams/releases)
and put the binary on your `PATH`. Each archive includes `workstreams.sh` and
`MIGRATING.md`.

Or install this development release from source:

```sh
go install github.com/liamawhite/workstreams@v1.0.0-dev1
```

Source the matching shell wrapper in bash or zsh:

```sh
source /path/to/workstreams.sh
```

It changes to the selected home root and exports the task context. The wrapper
reads NUL-delimited fields from the Go CLI without Python, jq, or `eval`.

## Types and home repositories

Each type has an independent home repository and local checkout. During migration,
use a separate configuration directory so v0 can continue using its old data:

```sh
export WORKSTREAMS_CONFIG_DIR="$HOME/.config/workstreams-v1"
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
workstreams feature list
```

Run `workstreams` to open the workstream picker, or `workstreams feature` for the
current workstream's feature picker. Use `j`/`k` to navigate, Enter to select,
`a` to create, and Escape to cancel.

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

Archiving retains all files and worktrees. Recursive removal is unavailable;
worktree-aware cleanup belongs to the home repository's tooling.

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

Terminal operations use a backend-neutral `Multiplexer` interface. This release
includes ordinary-shell behavior and test mocks; the Herdr adapter and keyboard
integration follow separately. Workstreams never launches or prompts an agent.
