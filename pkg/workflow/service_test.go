package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/liamawhite/workstreams/pkg/multiplexer"
)

// recordingMultiplexer is deliberately backend-free: tests verify application
// lifecycle requests without a terminal process, protocol, or backend variables.
type recordingMultiplexer struct {
	current      multiplexer.Identity
	currentErr   error
	operationErr error
	calls        []string
	workstream   multiplexer.Workstream
	feature      multiplexer.Feature
}

func (m *recordingMultiplexer) Current(context.Context) (multiplexer.Identity, error) {
	if m.current.WorkstreamID == "" && m.currentErr == nil {
		return m.current, multiplexer.ErrNoContext
	}
	return m.current, m.currentErr
}
func (m *recordingMultiplexer) OpenWorkstream(_ context.Context, w multiplexer.Workstream) error {
	m.calls = append(m.calls, "open-workstream")
	m.workstream = w
	return m.operationErr
}
func (m *recordingMultiplexer) OpenFeature(_ context.Context, f multiplexer.Feature) error {
	m.calls = append(m.calls, "open-feature")
	m.feature = f
	return m.operationErr
}
func (m *recordingMultiplexer) RenameWorkstream(_ context.Context, w multiplexer.Workstream) error {
	m.calls = append(m.calls, "rename-workstream")
	m.workstream = w
	return m.operationErr
}
func (m *recordingMultiplexer) RenameFeature(_ context.Context, f multiplexer.Feature) error {
	m.calls = append(m.calls, "rename-feature")
	m.feature = f
	return m.operationErr
}

func TestServiceRequestsMultiplexerLifecycleAndRetainsDataOnFailure(t *testing.T) {
	store, upstream := fixture(t)
	addType(t, store, upstream, "istio")
	mux := &recordingMultiplexer{}
	service := &Service{Store: store, Multiplexer: mux}
	ctx := context.Background()
	w, err := service.Create(ctx, "istio", "", "Work")
	if err != nil {
		t.Fatal(err)
	}
	f, err := service.Create(ctx, "istio", w.Workstream.Key, "Feature")
	if err != nil {
		t.Fatal(err)
	}
	if mux.feature.Workstream.Home != f.Type.Home.Path || mux.feature.Env["WORKSTREAM_FEATURE_ID"] != f.Feature.ID {
		t.Fatal("wrong feature shell context")
	}
	originalID := f.Feature.ID
	f, err = service.Rename(ctx, f, "Renamed")
	if err != nil {
		t.Fatal(err)
	}
	if mux.feature.ID != originalID || mux.feature.Name != "Renamed" {
		t.Fatal("rename lost stable feature identity")
	}
	if got := strings.Join(mux.calls, ","); got != "open-workstream,open-feature,rename-feature" {
		t.Fatalf("calls: %s", got)
	}
	mux.operationErr = errors.New("backend unavailable")
	failed, err := service.Create(ctx, "istio", w.Workstream.Key, "Recoverable")
	if err == nil || !strings.Contains(err.Error(), "task data is saved") {
		t.Fatalf("unhelpful terminal failure: %v", err)
	}
	saved, err := store.Select("istio", "work", "recoverable")
	if err != nil || saved.Feature.ID != failed.Feature.ID {
		t.Fatal("terminal failure lost saved task")
	}
	mux.operationErr = nil
	if err := service.Open(ctx, saved); err != nil {
		t.Fatal(err)
	}
}

func TestResolveContextPrecedenceAndStaleness(t *testing.T) {
	store, upstream := fixture(t)
	for _, name := range []string{"istio", "personal"} {
		addType(t, store, upstream, name)
		create(t, store, name, "", "work")
		create(t, store, name, "work", "feature")
		create(t, store, name, "work", "other")
	}
	f, err := store.Select("istio", "work", "feature")
	if err != nil {
		t.Fatal(err)
	}
	env := f.Environment()
	ctx := context.Background()
	mux := &recordingMultiplexer{}
	service := &Service{Store: store, Multiplexer: mux}
	resolved, err := service.Resolve(ctx, Selectors{}, env)
	if err != nil || resolved.Feature.ID != f.Feature.ID {
		t.Fatalf("shell context: %v", err)
	}
	resolved, err = service.Resolve(ctx, Selectors{Feature: "other"}, env)
	if err != nil || resolved.Feature.Key != "other" {
		t.Fatalf("explicit feature: %v", err)
	}
	resolved, err = service.Resolve(ctx, Selectors{Workstream: "work"}, env)
	if err != nil || resolved.Feature != nil {
		t.Fatalf("switch didn't clear feature: %v", err)
	}
	env["WORKSTREAM_HOME"] = "/wrong"
	if _, err := service.Resolve(ctx, Selectors{}, env); err == nil {
		t.Fatal("accepted stale shell home")
	}
	mux.current = multiplexer.Identity{Type: "personal", WorkstreamID: "stale-id"}
	resolved, err = service.Resolve(ctx, Selectors{Type: "istio", Workstream: "work", Feature: "feature"}, env)
	if err != nil || resolved.Feature.ID != f.Feature.ID {
		t.Fatalf("explicit selectors failed to override stale context: %v", err)
	}
	personal, err := store.Select("personal", "work", "other")
	if err != nil {
		t.Fatal(err)
	}
	mux.current = multiplexer.Identity{Type: "personal", WorkstreamID: personal.Workstream.ID, FeatureID: personal.Feature.ID}
	resolved, err = service.Resolve(ctx, Selectors{}, env)
	if err != nil || resolved.Feature.ID != personal.Feature.ID {
		t.Fatalf("backend didn't override shell context: %v", err)
	}
	if _, err := (&Service{Store: store, Multiplexer: multiplexer.None{}}).Resolve(ctx, Selectors{}, nil); err == nil {
		t.Fatal("resolved ambiguous home without identity")
	}
}

func TestArchivedFeaturesDoNotOpenTerminals(t *testing.T) {
	store, upstream := fixture(t)
	addType(t, store, upstream, "istio")
	create(t, store, "istio", "", "work")
	create(t, store, "istio", "work", "feature")
	archived := true
	f, err := store.Update(context.Background(), "istio", "work", "feature", "", &archived)
	if err != nil {
		t.Fatal(err)
	}
	mux := &recordingMultiplexer{}
	service := &Service{Store: store, Multiplexer: mux}
	if err := service.Open(context.Background(), f); err == nil || len(mux.calls) != 0 {
		t.Fatal("opened an archived feature")
	}
	workstream, err := store.Select("istio", "work", "")
	if err != nil {
		t.Fatal(err)
	}
	if workstream.Environment()["WORKSTREAM_FEATURE_ID"] != "" {
		t.Fatal("workstream selection retains feature context")
	}
}

func TestBatchPreflightRejectsCrossParentAndStaleFeatures(t *testing.T) {
	store, upstream := fixture(t)
	addType(t, store, upstream, "life")
	create(t, store, "life", "", "design")
	create(t, store, "life", "", "finance")
	first := create(t, store, "life", "design", "garage")
	stale := create(t, store, "life", "design", "office")
	otherParent := create(t, store, "life", "finance", "planning")
	mux := &recordingMultiplexer{}
	service := &Service{Store: store, Multiplexer: mux}
	ctx := context.Background()
	if _, err := service.OpenFeatures(ctx, []Selection{first, otherParent}); err == nil || !strings.Contains(err.Error(), "same type and workstream") {
		t.Fatalf("cross-workstream batch accepted: %v", err)
	}
	archived := true
	if _, err := store.Update(ctx, "life", "design", "office", "", &archived); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OpenFeatures(ctx, []Selection{first, stale}); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("batch used stale picker metadata: %v", err)
	}
	if _, err := service.OpenFeatures(ctx, nil); err == nil {
		t.Fatal("accepted empty batch")
	}
	if _, err := service.OpenFeatures(ctx, []Selection{first, {Type: first.Type, Workstream: first.Workstream}}); err == nil {
		t.Fatal("accepted a workstream-only item in a feature batch")
	}
	if len(mux.calls) != 0 {
		t.Fatalf("preflight opened terminals before completing validation: %v", mux.calls)
	}
}
