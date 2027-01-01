// Package multiplexer defines terminal operations without depending on a terminal
// implementation. Adapters own their sockets, terminal IDs, and session bindings.
package multiplexer

import (
	"context"
	"errors"
)

// ErrNoContext means the backend has no managed selection in the current terminal.
var ErrNoContext = errors.New("no multiplexer context")

// Identity is stable across display-name changes and terminal restarts.
type Identity struct {
	Type         string `json:"type"`
	WorkstreamID string `json:"workstream_id"`
	FeatureID    string `json:"feature_id,omitempty"`
}

// Workstream describes the terminal workspace requested by the application.
type Workstream struct {
	Identity
	Name string
	Home string
	Dir  string
	Env  map[string]string
}

// Feature describes a feature tab within a workstream. All new shells start at
// Workstream.Home; Dir is the task directory, not the shell working directory.
type Feature struct {
	Workstream Workstream
	ID         string
	Name       string
	Dir        string
	Env        map[string]string
}

// Multiplexer opens or focuses managed terminals idempotently. Domain identities,
// not display labels, determine whether a terminal already exists. Rename methods
// update existing terminals without creating one or changing its directory.
// No method launches or prompts an agent.
type Multiplexer interface {
	Current(context.Context) (Identity, error)
	OpenWorkstream(context.Context, Workstream) error
	OpenFeature(context.Context, Feature) error
	RenameWorkstream(context.Context, Workstream) error
	RenameFeature(context.Context, Feature) error
}

// None leaves terminal management to the calling shell.
type None struct{}

func (None) Current(context.Context) (Identity, error)          { return Identity{}, ErrNoContext }
func (None) OpenWorkstream(context.Context, Workstream) error   { return nil }
func (None) OpenFeature(context.Context, Feature) error         { return nil }
func (None) RenameWorkstream(context.Context, Workstream) error { return nil }
func (None) RenameFeature(context.Context, Feature) error       { return nil }
