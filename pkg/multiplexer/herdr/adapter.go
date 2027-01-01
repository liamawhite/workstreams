// Package herdr implements terminal management using Herdr's local socket API.
package herdr

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"github.com/liamawhite/workstreams/pkg/multiplexer"
)

const bindingToken = "workstreams_binding"

type Config struct {
	SocketPath   string
	StateDir     string
	CallerPaneID string
	Timeout      time.Duration
}

type Adapter struct {
	client       *Client
	statePath    string
	callerPaneID string
}

var _ multiplexer.Multiplexer = (*Adapter)(nil)

// New does not contact Herdr, allowing data-only commands to run offline.
func New(config Config) (*Adapter, error) {
	if config.SocketPath == "" || config.StateDir == "" {
		return nil, errors.New("herdr requires a socket path and a binding state directory")
	}
	socket, err := filepath.Abs(config.SocketPath)
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(socket))
	return &Adapter{
		client:       &Client{SocketPath: socket, Timeout: config.Timeout},
		statePath:    filepath.Join(config.StateDir, fmt.Sprintf("%x.json", key[:16])),
		callerPaneID: config.CallerPaneID,
	}, nil
}

type tabBinding struct {
	ID      string `json:"tab_id,omitempty"`
	Pending bool   `json:"pending,omitempty"`
}

type workspaceBinding struct {
	Type         string                 `json:"type"`
	WorkstreamID string                 `json:"workstream_id"`
	ID           string                 `json:"workspace_id,omitempty"`
	Nonce        string                 `json:"nonce"`
	OverviewID   string                 `json:"overview_tab_id,omitempty"`
	Pending      bool                   `json:"pending,omitempty"`
	Features     map[string]*tabBinding `json:"features"`
}

type state struct {
	Version    int                          `json:"version"`
	SocketPath string                       `json:"socket_path"`
	Workspaces map[string]*workspaceBinding `json:"workspaces"`
}

type workspaceInfo struct {
	ID     string            `json:"workspace_id"`
	Label  string            `json:"label"`
	Tokens map[string]string `json:"tokens"`
}

type tabInfo struct {
	ID          string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
}

type paneInfo struct {
	ID          string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	TabID       string `json:"tab_id"`
}

type snapshot struct {
	Protocol   int             `json:"protocol"`
	Workspaces []workspaceInfo `json:"workspaces"`
	Tabs       []tabInfo       `json:"tabs"`
}

func (a *Adapter) withState(ctx context.Context, fn func(*state) error) error {
	if err := os.MkdirAll(filepath.Dir(a.statePath), 0o700); err != nil {
		return err
	}
	lock := flock.New(a.statePath + ".lock")
	locked, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("could not lock Herdr bindings")
	}
	defer func() { _ = lock.Unlock() }()
	s := &state{Version: 1, SocketPath: a.client.SocketPath, Workspaces: map[string]*workspaceBinding{}}
	data, err := os.ReadFile(a.statePath)
	if err == nil {
		if err := json.Unmarshal(data, s); err != nil {
			return fmt.Errorf("read Herdr bindings %s: %w", a.statePath, err)
		}
		if s.Version != 1 || s.SocketPath != a.client.SocketPath || s.Workspaces == nil {
			return fmt.Errorf("invalid Herdr bindings in %s", a.statePath)
		}
		for _, b := range s.Workspaces {
			if b == nil || b.Type == "" || b.WorkstreamID == "" || b.Nonce == "" || b.Features == nil {
				return fmt.Errorf("invalid workspace binding in %s", a.statePath)
			}
			for _, t := range b.Features {
				if t == nil {
					return fmt.Errorf("invalid feature binding in %s", a.statePath)
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fn(s)
}

func (a *Adapter) save(s *state) error {
	f, err := os.CreateTemp(filepath.Dir(a.statePath), ".herdr-bindings-*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if err := json.NewEncoder(f).Encode(s); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.statePath)
}

func (a *Adapter) readSnapshot(ctx context.Context) (snapshot, error) {
	var response struct {
		Snapshot snapshot `json:"snapshot"`
	}
	err := a.client.Call(ctx, "session.snapshot", struct{}{}, &response)
	if err == nil && response.Snapshot.Protocol != 22 {
		err = fmt.Errorf("unsupported Herdr protocol %d; expected 22", response.Snapshot.Protocol)
	}
	return response.Snapshot, err
}

func (s snapshot) workspace(id string) (workspaceInfo, bool) {
	for _, w := range s.Workspaces {
		if w.ID == id {
			return w, true
		}
	}
	return workspaceInfo{}, false
}

func (s snapshot) hasTab(workspaceID, tabID string) bool {
	for _, t := range s.Tabs {
		if t.ID == tabID && t.WorkspaceID == workspaceID {
			return true
		}
	}
	return false
}

func workspaceKey(w multiplexer.Workstream) string { return w.Type + "/" + w.WorkstreamID }

func (a *Adapter) uncertain() error {
	return fmt.Errorf("a previous Herdr creation has an uncertain outcome; inspect the session and reconcile %s before retrying (no additional terminal was created)", a.statePath)
}

// A nonce corroborates a persisted local binding; metadata alone never adopts a
// workspace. This prevents a different session reusing the same opaque ID.
func verify(b *workspaceBinding, live workspaceInfo) error {
	if live.Tokens[bindingToken] != b.Nonce {
		return errors.New("herdr workspace identity changed or its binding marker is missing; refusing to reuse the terminal")
	}
	return nil
}

func (a *Adapter) Current(ctx context.Context) (multiplexer.Identity, error) {
	if a.callerPaneID == "" {
		return multiplexer.Identity{}, multiplexer.ErrNoContext
	}
	var result struct {
		Pane paneInfo `json:"pane"`
	}
	if err := a.client.Call(ctx, "pane.current", map[string]string{"caller_pane_id": a.callerPaneID}, &result); err != nil {
		return multiplexer.Identity{}, err
	}
	var identity multiplexer.Identity
	err := a.withState(ctx, func(s *state) error {
		live, err := a.readSnapshot(ctx)
		if err != nil {
			return err
		}
		for _, b := range s.Workspaces {
			if b.ID != result.Pane.WorkspaceID {
				continue
			}
			w, ok := live.workspace(b.ID)
			if !ok {
				return multiplexer.ErrNoContext
			}
			if err := verify(b, w); err != nil {
				return err
			}
			if b.Pending {
				return a.uncertain()
			}
			identity = multiplexer.Identity{Type: b.Type, WorkstreamID: b.WorkstreamID}
			for id, t := range b.Features {
				if t.ID == result.Pane.TabID && !t.Pending && live.hasTab(b.ID, t.ID) {
					identity.FeatureID = id
					break
				}
			}
			return nil
		}
		return multiplexer.ErrNoContext
	})
	return identity, err
}

func (a *Adapter) markWorkspace(ctx context.Context, b *workspaceBinding, w multiplexer.Workstream) error {
	return a.client.Call(ctx, "workspace.report_metadata", map[string]any{
		"workspace_id": b.ID, "source": "workstreams",
		"tokens": map[string]string{bindingToken: b.Nonce, "workstream": w.Name, "type": w.Type},
	}, nil)
}

func (a *Adapter) renameWorkspace(ctx context.Context, b *workspaceBinding, w multiplexer.Workstream) error {
	if err := a.client.Call(ctx, "workspace.rename", map[string]string{"workspace_id": b.ID, "label": w.Type + "/" + w.Name}, nil); err != nil {
		return err
	}
	return a.markWorkspace(ctx, b, w)
}

func (a *Adapter) ensureWorkspace(ctx context.Context, s *state, w multiplexer.Workstream, live snapshot) (*workspaceBinding, error) {
	key := workspaceKey(w)
	b := s.Workspaces[key]
	if b != nil {
		if b.Pending {
			// A lost reply after marker publication can be recovered safely.
			if existing, ok := live.workspace(b.ID); ok && existing.Tokens[bindingToken] == b.Nonce {
				b.Pending = false
				if err := a.save(s); err != nil {
					return nil, err
				}
			} else {
				return nil, a.uncertain()
			}
		}
		if existing, ok := live.workspace(b.ID); ok {
			if err := verify(b, existing); err != nil {
				return nil, err
			}
			if err := a.renameWorkspace(ctx, b, w); err != nil {
				return nil, err
			}
			for _, tab := range live.Tabs {
				if tab.WorkspaceID == b.ID && tab.ID == b.OverviewID && tab.Label != "Overview" {
					if err := a.client.Call(ctx, "tab.rename", map[string]string{"tab_id": b.OverviewID, "label": "Overview"}, nil); err != nil {
						return nil, err
					}
				}
			}
			return b, nil
		}
	}
	b = &workspaceBinding{Type: w.Type, WorkstreamID: w.WorkstreamID, Nonce: uuid.NewString(), Pending: true, Features: map[string]*tabBinding{}}
	s.Workspaces[key] = b
	if err := a.save(s); err != nil {
		return nil, err
	}
	var created struct {
		Workspace workspaceInfo `json:"workspace"`
		Tab       tabInfo       `json:"tab"`
	}
	err := a.client.Call(ctx, "workspace.create", map[string]any{"cwd": w.Home, "label": w.Type + "/" + w.Name, "env": w.Env, "focus": false}, &created)
	if err != nil {
		var apiError *APIError
		if errors.As(err, &apiError) {
			delete(s.Workspaces, key)
			err = errors.Join(err, a.save(s))
		}
		return nil, err
	}
	if created.Workspace.ID == "" || created.Tab.ID == "" {
		return nil, a.uncertain()
	}
	b.ID, b.OverviewID = created.Workspace.ID, created.Tab.ID
	if err := a.save(s); err != nil {
		return nil, err
	}
	if err := a.markWorkspace(ctx, b, w); err != nil {
		return nil, err
	}
	b.Pending = false
	if err := a.save(s); err != nil {
		return nil, err
	}
	if err := a.client.Call(ctx, "tab.rename", map[string]string{"tab_id": b.OverviewID, "label": "Overview"}, nil); err != nil {
		return nil, err
	}
	return b, nil
}

func (a *Adapter) OpenWorkstream(ctx context.Context, w multiplexer.Workstream) error {
	return a.withState(ctx, func(s *state) error {
		live, err := a.readSnapshot(ctx)
		if err != nil {
			return err
		}
		b, err := a.ensureWorkspace(ctx, s, w, live)
		if err != nil {
			return err
		}
		return a.client.Call(ctx, "workspace.focus", map[string]string{"workspace_id": b.ID}, nil)
	})
}

func (a *Adapter) OpenFeature(ctx context.Context, f multiplexer.Feature) error {
	return a.withState(ctx, func(s *state) error {
		live, err := a.readSnapshot(ctx)
		if err != nil {
			return err
		}
		b, err := a.ensureWorkspace(ctx, s, f.Workstream, live)
		if err != nil {
			return err
		}
		t := b.Features[f.ID]
		if t != nil && t.Pending {
			return a.uncertain()
		}
		if t == nil || !live.hasTab(b.ID, t.ID) {
			t = &tabBinding{Pending: true}
			b.Features[f.ID] = t
			if err := a.save(s); err != nil {
				return err
			}
			var created struct {
				Tab tabInfo `json:"tab"`
			}
			err := a.client.Call(ctx, "tab.create", map[string]any{
				"workspace_id": b.ID, "cwd": f.Workstream.Home, "label": f.Name, "env": f.Env, "focus": false,
			}, &created)
			if err != nil {
				var apiError *APIError
				if errors.As(err, &apiError) {
					delete(b.Features, f.ID)
					err = errors.Join(err, a.save(s))
				}
				return err
			}
			if created.Tab.ID == "" || created.Tab.WorkspaceID != b.ID {
				return a.uncertain()
			}
			t.ID, t.Pending = created.Tab.ID, false
			if err := a.save(s); err != nil {
				return err
			}
		} else if err := a.client.Call(ctx, "tab.rename", map[string]string{"tab_id": t.ID, "label": f.Name}, nil); err != nil {
			return err
		}
		if err := a.client.Call(ctx, "workspace.focus", map[string]string{"workspace_id": b.ID}, nil); err != nil {
			return err
		}
		return a.client.Call(ctx, "tab.focus", map[string]string{"tab_id": t.ID}, nil)
	})
}

// Rename operations only update live bound terminals; they never create shells.
func (a *Adapter) RenameWorkstream(ctx context.Context, w multiplexer.Workstream) error {
	return a.rename(ctx, w, nil)
}

func (a *Adapter) RenameFeature(ctx context.Context, f multiplexer.Feature) error {
	return a.rename(ctx, f.Workstream, &f)
}

func (a *Adapter) rename(ctx context.Context, w multiplexer.Workstream, feature *multiplexer.Feature) error {
	return a.withState(ctx, func(s *state) error {
		b := s.Workspaces[workspaceKey(w)]
		if b == nil {
			return nil
		}
		if b.Pending {
			return a.uncertain()
		}
		live, err := a.readSnapshot(ctx)
		if err != nil {
			return err
		}
		existing, ok := live.workspace(b.ID)
		if !ok {
			return nil
		}
		if err := verify(b, existing); err != nil {
			return err
		}
		if feature == nil {
			return a.renameWorkspace(ctx, b, w)
		}
		t := b.Features[feature.ID]
		if t == nil {
			return nil
		}
		if t.Pending {
			return a.uncertain()
		}
		if !live.hasTab(b.ID, t.ID) {
			return nil
		}
		return a.client.Call(ctx, "tab.rename", map[string]string{"tab_id": t.ID, "label": feature.Name}, nil)
	})
}
