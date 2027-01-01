package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/liamawhite/workstreams/pkg/multiplexer"
)

// Service coordinates task persistence and terminal operations. The domain store
// never depends on a multiplexer; callers inject a backend here.
type Service struct {
	Store       *Store
	Multiplexer multiplexer.Multiplexer
}

type Selectors struct{ Type, Workstream, Feature string }

// Resolve uses explicit selectors, then backend identity, then validated shell
// identity. It does not inspect a working directory or terminal-specific variables.
func (s *Service) Resolve(ctx context.Context, explicit Selectors, env map[string]string) (Selection, error) {
	if explicit.Type != "" && explicit.Workstream != "" {
		return s.Store.Select(explicit.Type, explicit.Workstream, explicit.Feature)
	}
	var base Selection
	identity, err := s.Multiplexer.Current(ctx)
	if err == nil {
		if explicit.Type != "" && explicit.Type != identity.Type {
			return s.Store.Select(explicit.Type, "", explicit.Feature)
		}
		if explicit.Workstream != "" {
			return s.Store.Select(identity.Type, explicit.Workstream, explicit.Feature)
		}
		featureID := identity.FeatureID
		if explicit.Feature != "" {
			featureID = ""
		}
		base, err = s.Store.ByID(identity.Type, identity.WorkstreamID, featureID)
		if err != nil {
			return base, fmt.Errorf("multiplexer context is stale: %w", err)
		}
	} else if !errors.Is(err, multiplexer.ErrNoContext) {
		return base, fmt.Errorf("resolve multiplexer context: %w", err)
	} else if env["WORKSTREAM_TYPE"] != "" && (explicit.Type == "" || explicit.Type == env["WORKSTREAM_TYPE"]) {
		if explicit.Workstream != "" {
			return s.Store.Select(env["WORKSTREAM_TYPE"], explicit.Workstream, explicit.Feature)
		}
		if env["WORKSTREAM_ID"] == "" {
			return s.Store.Select(env["WORKSTREAM_TYPE"], "", explicit.Feature)
		}
		featureID := env["WORKSTREAM_FEATURE_ID"]
		if explicit.Feature != "" {
			featureID = ""
		}
		base, err = s.Store.ByID(env["WORKSTREAM_TYPE"], env["WORKSTREAM_ID"], featureID)
		if err != nil {
			return base, fmt.Errorf("shell context is stale: %w", err)
		}
		if base.Type.Home.Path != env["WORKSTREAM_HOME"] || base.Workstream.Key != env["WORKSTREAM_KEY"] {
			return base, errors.New("shell context does not match its home/workstream metadata")
		}
		if base.Feature != nil && base.Feature.Key != env["WORKSTREAM_FEATURE_KEY"] {
			return base, errors.New("shell feature key does not match its ID")
		}
	}
	selectors := Selectors{Type: base.Type.Key}
	if base.Workstream != nil {
		selectors.Workstream = base.Workstream.Key
	}
	if base.Feature != nil {
		selectors.Feature = base.Feature.Key
	}
	if explicit.Type != "" && explicit.Type != selectors.Type {
		selectors = Selectors{Type: explicit.Type}
	}
	if explicit.Workstream != "" {
		selectors.Workstream = explicit.Workstream
		selectors.Feature = ""
	}
	if explicit.Feature != "" {
		selectors.Feature = explicit.Feature
	}
	if selectors.Type == "" {
		return Selection{}, errors.New("select a type with --type; the home directory alone does not identify a workstream")
	}
	return s.Store.Select(selectors.Type, selectors.Workstream, selectors.Feature)
}

func terminalWorkstream(selection Selection) multiplexer.Workstream {
	return multiplexer.Workstream{
		Identity: multiplexer.Identity{Type: selection.Type.Key, WorkstreamID: selection.Workstream.ID},
		Name:     selection.Workstream.Name, Home: selection.Type.Home.Path,
		Dir: selection.WorkstreamDir(), Env: (Selection{Type: selection.Type, Workstream: selection.Workstream}).Environment(),
	}
}

func terminalFeature(selection Selection) multiplexer.Feature {
	return multiplexer.Feature{Workstream: terminalWorkstream(selection), ID: selection.Feature.ID,
		Name: selection.Feature.Name, Dir: selection.FeatureDir(), Env: selection.Environment()}
}

func (s *Service) Open(ctx context.Context, selection Selection) error {
	if selection.Workstream == nil {
		return errors.New("select a workstream first")
	}
	if selection.Workstream.Archived || selection.Feature != nil && selection.Feature.Archived {
		return errors.New("selection is archived; restore it before opening")
	}
	if err := validateHome(ctx, selection.Type); err != nil {
		return err
	}
	var err error
	if selection.Feature == nil {
		err = s.Multiplexer.OpenWorkstream(ctx, terminalWorkstream(selection))
	} else {
		err = s.Multiplexer.OpenFeature(ctx, terminalFeature(selection))
	}
	if err != nil {
		return fmt.Errorf("task data is saved, but opening the terminal failed; select it again to retry: %w", err)
	}
	return nil
}

// OpenFeatures validates the complete request before opening any terminals.
// Repeated identities are opened once in request order; the last feature is
// consequently focused. A terminal failure retains completed opens for retry.
func (s *Service) OpenFeatures(ctx context.Context, selections []Selection) ([]Selection, error) {
	if len(selections) == 0 {
		return nil, errors.New("select at least one feature")
	}
	validated := make([]Selection, 0, len(selections))
	seen := map[string]bool{}
	for _, requested := range selections {
		if requested.Workstream == nil || requested.Feature == nil || requested.Feature.ID == "" {
			return nil, errors.New("each selection must identify a feature within a workstream")
		}
		selection, err := s.Store.ByID(requested.Type.Key, requested.Workstream.ID, requested.Feature.ID)
		if err != nil {
			return nil, fmt.Errorf("validate feature %q: %w", requested.Feature.Key, err)
		}
		if selection.Workstream.Archived || selection.Feature.Archived {
			return nil, fmt.Errorf("feature %q is archived or belongs to an archived workstream; restore it before opening", selection.Feature.Key)
		}
		if len(validated) > 0 {
			parent := validated[0]
			if selection.Type.Key != parent.Type.Key || selection.Workstream.ID != parent.Workstream.ID {
				return nil, errors.New("all features must belong to the same type and workstream")
			}
		}
		if !seen[selection.Feature.ID] {
			seen[selection.Feature.ID] = true
			validated = append(validated, selection)
		}
	}
	if err := validateHome(ctx, validated[0].Type); err != nil {
		return nil, err
	}
	opened := make([]Selection, 0, len(validated))
	for _, selection := range validated {
		if err := s.Multiplexer.OpenFeature(ctx, terminalFeature(selection)); err != nil {
			if len(opened) == 0 {
				return opened, fmt.Errorf("opening feature %q failed; task data is retained, select it again to retry: %w", selection.Feature.Key, err)
			}
			names := make([]string, 0, len(opened))
			for _, completed := range opened {
				names = append(names, completed.Feature.Key)
			}
			return opened, fmt.Errorf("opened features %s, but opening %q failed; completed terminals and task data are retained, select again to retry: %w", strings.Join(names, ", "), selection.Feature.Key, err)
		}
		opened = append(opened, selection)
	}
	return opened, nil
}

func (s *Service) Create(ctx context.Context, typeKey, workstream, name string) (Selection, error) {
	if workstream == "" {
		if _, err := s.Store.SetupHome(ctx, typeKey); err != nil {
			return Selection{}, err
		}
	}
	selection, err := s.Store.Create(ctx, typeKey, workstream, name)
	if err != nil {
		return selection, err
	}
	return selection, s.Open(ctx, selection)
}

func (s *Service) Rename(ctx context.Context, selection Selection, name string) (Selection, error) {
	if err := validateName(name); err != nil {
		return selection, err
	}
	feature := ""
	if selection.Feature != nil {
		feature = selection.Feature.Key
	}
	if selection.Workstream == nil {
		return selection, errors.New("select a workstream first")
	}
	updated, err := s.Store.Update(ctx, selection.Type.Key, selection.Workstream.Key, feature, name, nil)
	if err != nil {
		return updated, err
	}
	if updated.Feature == nil {
		err = s.Multiplexer.RenameWorkstream(ctx, terminalWorkstream(updated))
	} else {
		err = s.Multiplexer.RenameFeature(ctx, terminalFeature(updated))
	}
	if err != nil {
		return updated, fmt.Errorf("name is saved, but renaming the terminal failed: %w", err)
	}
	return updated, nil
}
