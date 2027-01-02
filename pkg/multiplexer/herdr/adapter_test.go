package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liamawhite/workstreams/pkg/multiplexer"
)

type adapterCall struct {
	Method string
	Params map[string]any
}

type adapterFault struct {
	Reject bool
	Drop   bool
}

type adapterServer struct {
	t           *testing.T
	socket      string
	mu          sync.Mutex
	calls       []adapterCall
	workspaces  map[string]workspaceInfo
	tabs        map[string]tabInfo
	panes       map[string]paneInfo
	faults      map[string][]adapterFault
	sequence    int
	focusedPane string
}

func newAdapterServer(t *testing.T) *adapterServer {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ws-herdr-adapter-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &adapterServer{t: t, socket: filepath.Join(dir, "socket"),
		workspaces: map[string]workspaceInfo{}, tabs: map[string]tabInfo{}, panes: map[string]paneInfo{}, faults: map[string][]adapterFault{}}
	listener, err := net.Listen("unix", s.socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var handlers sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				s.serve(conn)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		handlers.Wait()
	})
	return s
}

func (s *adapterServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	var request struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.NewDecoder(conn).Decode(&request); err != nil {
		s.t.Errorf("fake socket request: %v", err)
		return
	}
	s.mu.Lock()
	s.calls = append(s.calls, adapterCall{Method: request.Method, Params: request.Params})
	var fault adapterFault
	if queue := s.faults[request.Method]; len(queue) != 0 {
		fault = queue[0]
		s.faults[request.Method] = queue[1:]
	}
	var response map[string]any
	if fault.Reject {
		response = map[string]any{"id": request.ID, "error": APIError{Code: "test_rejected", Message: "request rejected before mutation"}}
	} else {
		result, apiErr := s.apply(request.Method, request.Params)
		response = map[string]any{"id": request.ID, "result": result}
		if apiErr != nil {
			response = map[string]any{"id": request.ID, "error": apiErr}
		}
	}
	data, err := json.Marshal(response)
	s.mu.Unlock()
	if err != nil {
		s.t.Errorf("fake socket response: %v", err)
		return
	}
	if !fault.Drop {
		_, _ = conn.Write(append(data, '\n'))
	}
}

func (s *adapterServer) addTab(workspace, label string) (tabInfo, paneInfo) {
	s.sequence++
	tab := tabInfo{ID: fmt.Sprintf("%s:t%d", workspace, s.sequence), WorkspaceID: workspace, Label: label}
	pane := paneInfo{ID: fmt.Sprintf("%s:p%d", workspace, s.sequence), WorkspaceID: workspace, TabID: tab.ID}
	s.tabs[tab.ID], s.panes[pane.ID] = tab, pane
	return tab, pane
}

// apply runs under mu and models only the API subset the adapter may use.
func (s *adapterServer) apply(method string, params map[string]any) (any, *APIError) {
	str := func(key string) string { value, _ := params[key].(string); return value }
	switch method {
	case "session.snapshot":
		live := snapshot{Protocol: 22}
		for _, workspace := range s.workspaces {
			live.Workspaces = append(live.Workspaces, workspace)
		}
		for _, tab := range s.tabs {
			live.Tabs = append(live.Tabs, tab)
		}
		return map[string]any{"snapshot": live}, nil
	case "workspace.create":
		s.sequence++
		workspace := workspaceInfo{ID: fmt.Sprintf("w%d", s.sequence), Label: str("label"), Tokens: map[string]string{}}
		s.workspaces[workspace.ID] = workspace
		tab, pane := s.addTab(workspace.ID, "1")
		return map[string]any{"workspace": workspace, "tab": tab, "root_pane": pane}, nil
	case "workspace.report_metadata":
		workspace := s.workspaces[str("workspace_id")]
		if workspace.ID == "" {
			return nil, &APIError{Code: "not_found", Message: "unknown workspace"}
		}
		for key, value := range params["tokens"].(map[string]any) {
			workspace.Tokens[key] = value.(string)
		}
		s.workspaces[workspace.ID] = workspace
	case "workspace.rename":
		workspace := s.workspaces[str("workspace_id")]
		workspace.Label = str("label")
		s.workspaces[workspace.ID] = workspace
	case "workspace.focus":
		if s.workspaces[str("workspace_id")].ID == "" {
			return nil, &APIError{Code: "not_found", Message: "unknown workspace"}
		}
	case "tab.create":
		if s.workspaces[str("workspace_id")].ID == "" {
			return nil, &APIError{Code: "not_found", Message: "unknown workspace"}
		}
		tab, pane := s.addTab(str("workspace_id"), str("label"))
		return map[string]any{"tab": tab, "root_pane": pane}, nil
	case "tab.rename":
		tab := s.tabs[str("tab_id")]
		if tab.ID == "" {
			return nil, &APIError{Code: "not_found", Message: "unknown tab"}
		}
		tab.Label = str("label")
		s.tabs[tab.ID] = tab
	case "tab.focus":
		if s.tabs[str("tab_id")].ID == "" {
			return nil, &APIError{Code: "not_found", Message: "unknown tab"}
		}
		for id, pane := range s.panes {
			if pane.TabID == str("tab_id") {
				s.focusedPane = id
				break
			}
		}
	case "pane.current":
		id := str("caller_pane_id")
		if id == "" {
			id = s.focusedPane
		}
		pane, exists := s.panes[id]
		if !exists {
			return nil, &APIError{Code: "not_found", Message: "unknown caller pane"}
		}
		return map[string]any{"pane": pane}, nil
	default:
		return nil, &APIError{Code: "unsupported", Message: method}
	}
	return map[string]any{"type": "ok"}, nil
}

func (s *adapterServer) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, call := range s.calls {
		if call.Method == method {
			count++
		}
	}
	return count
}

func (s *adapterServer) lastCall(method string) adapterCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.calls) - 1; i >= 0; i-- {
		if s.calls[i].Method == method {
			return s.calls[i]
		}
	}
	s.t.Fatalf("no call to %s", method)
	return adapterCall{}
}

func adapterFixture(t *testing.T) (*adapterServer, string, multiplexer.Feature) {
	t.Helper()
	s := newAdapterServer(t)
	w := multiplexer.Workstream{
		Identity: multiplexer.Identity{Type: "istio", WorkstreamID: "compression-id"},
		Name:     "compression", Home: "/owned/istio home", Dir: "/owned/istio home/workstreams/compression",
		Env: map[string]string{"WORKSTREAM_TYPE": "istio", "WORKSTREAM_ID": "compression-id", "WORKSTREAM_FEATURE_ID": ""},
	}
	f := multiplexer.Feature{Workstream: w, ID: "runtime-id", Name: "runtime", Dir: w.Dir + "/features/runtime",
		Env: map[string]string{"WORKSTREAM_TYPE": "istio", "WORKSTREAM_ID": "compression-id", "WORKSTREAM_FEATURE_ID": "runtime-id"}}
	return s, t.TempDir(), f
}

func testAdapter(t *testing.T, s *adapterServer, dir, caller string) *Adapter {
	t.Helper()
	a, err := New(Config{SocketPath: s.socket, StateDir: dir, CallerPaneID: caller, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAdapterCreateAndReopenByIdentity(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	a := testAdapter(t, s, dir, "")
	ctx := context.Background()
	if err := a.OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if err := testAdapter(t, s, dir, "").OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 1 {
		t.Fatal("reopening created duplicate terminals")
	}
	workspaceCall, featureCall := s.lastCall("workspace.create"), s.lastCall("tab.create")
	if workspaceCall.Params["cwd"] != feature.Workstream.Home || featureCall.Params["cwd"] != feature.Workstream.Home {
		t.Fatal("shells did not start at the home root")
	}
	if featureCall.Params["env"].(map[string]any)["WORKSTREAM_FEATURE_ID"] != feature.ID {
		t.Fatal("feature context missing from shell environment")
	}
	if workspaceCall.Params["env"].(map[string]any)["WORKSTREAM_FEATURE_ID"] != "" {
		t.Fatal("overview inherited a feature identity")
	}
	if featureCall.Params["focus"] != false || workspaceCall.Params["focus"] != false {
		t.Fatal("creation focused before bindings were saved")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var overview bool
	for _, tab := range s.tabs {
		overview = overview || tab.Label == "Overview"
	}
	if !overview {
		t.Fatal("initial tab was not named Overview")
	}
	for _, call := range s.calls {
		if strings.HasPrefix(call.Method, "agent.") {
			t.Fatalf("adapter issued agent command %s", call.Method)
		}
	}
}

func TestAdapterDoesNotAdoptMatchingLabels(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	s.mu.Lock()
	s.workspaces["unmanaged"] = workspaceInfo{ID: "unmanaged", Label: "istio/compression", Tokens: map[string]string{}}
	s.addTab("unmanaged", feature.Name)
	s.mu.Unlock()
	if err := testAdapter(t, s, dir, "").OpenFeature(context.Background(), feature); err != nil {
		t.Fatal(err)
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 1 {
		t.Fatal("matching unmanaged labels were adopted")
	}
	if s.lastCall("workspace.focus").Params["workspace_id"] == "unmanaged" {
		t.Fatal("focused unmanaged workspace")
	}
}

func TestAdapterRecreatesClosedTerminals(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	a := testAdapter(t, s, dir, "")
	ctx := context.Background()
	if err := a.OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	tabID := s.lastCall("tab.focus").Params["tab_id"].(string)
	s.mu.Lock()
	delete(s.tabs, tabID)
	s.mu.Unlock()
	if err := a.OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 2 {
		t.Fatal("closed feature was not recreated within its existing workspace")
	}
	workspaceID := s.lastCall("workspace.focus").Params["workspace_id"].(string)
	s.mu.Lock()
	delete(s.workspaces, workspaceID)
	for id, tab := range s.tabs {
		if tab.WorkspaceID == workspaceID {
			delete(s.tabs, id)
		}
	}
	s.mu.Unlock()
	if err := a.OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if s.count("workspace.create") != 2 || s.count("tab.create") != 3 {
		t.Fatal("closed workspace and feature were not recreated")
	}
}

func TestAdapterCurrentUsesCallerAndStableIDs(t *testing.T) {
	s, dir, first := adapterFixture(t)
	a := testAdapter(t, s, dir, "")
	ctx := context.Background()
	if err := a.OpenFeature(ctx, first); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	caller := s.focusedPane
	s.mu.Unlock()
	second := first
	second.ID, second.Name = "analysis-id", "analysis"
	if err := a.OpenFeature(ctx, second); err != nil {
		t.Fatal(err)
	}
	identity, err := testAdapter(t, s, dir, caller).Current(ctx)
	if err != nil || identity.Type != first.Workstream.Type || identity.WorkstreamID != first.Workstream.WorkstreamID || identity.FeatureID != first.ID {
		t.Fatalf("caller identity = %+v, error = %v", identity, err)
	}
	if s.lastCall("pane.current").Params["caller_pane_id"] != caller {
		t.Fatal("Current did not use the explicit caller pane")
	}
	if _, err := testAdapter(t, s, dir, "").Current(ctx); !errors.Is(err, multiplexer.ErrNoContext) {
		t.Fatalf("missing caller should have no implicit focused context: %v", err)
	}
	// A shell in the initial Overview tab must have no feature identity.
	s.mu.Lock()
	for _, pane := range s.panes {
		if s.tabs[pane.TabID].Label == "Overview" {
			caller = pane.ID
		}
	}
	s.mu.Unlock()
	identity, err = testAdapter(t, s, dir, caller).Current(ctx)
	if err != nil || identity.FeatureID != "" || identity.WorkstreamID != first.Workstream.WorkstreamID {
		t.Fatalf("overview identity = %+v, error = %v", identity, err)
	}
}

func TestAdapterRenameNeverCreatesTerminals(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	a := testAdapter(t, s, dir, "")
	ctx := context.Background()
	if err := a.RenameWorkstream(ctx, feature.Workstream); err != nil {
		t.Fatal(err)
	}
	if err := a.RenameFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if s.count("workspace.create") != 0 || s.count("tab.create") != 0 {
		t.Fatal("rename created unopened terminals")
	}
	if err := a.OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	feature.Workstream.Name, feature.Name = "Compression display", "Runtime display"
	if err := a.RenameWorkstream(ctx, feature.Workstream); err != nil {
		t.Fatal(err)
	}
	if err := a.RenameFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if s.lastCall("workspace.rename").Params["label"] != "istio/Compression display" || s.lastCall("tab.rename").Params["label"] != "Runtime display" {
		t.Fatal("rename did not update bound labels")
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 1 {
		t.Fatal("rename created additional terminals")
	}
}

func TestAdapterRefusesWorkspaceWithoutBoundTabs(t *testing.T) {
	for _, change := range []string{"closed", "moved"} {
		t.Run(change, func(t *testing.T) {
			s, dir, feature := adapterFixture(t)
			ctx := context.Background()
			if err := testAdapter(t, s, dir, "").OpenFeature(ctx, feature); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			for id, tab := range s.tabs {
				if change == "closed" {
					delete(s.tabs, id)
				} else {
					tab.WorkspaceID = "unrelated"
					s.tabs[id] = tab
				}
			}
			s.mu.Unlock()
			err := testAdapter(t, s, dir, "").OpenFeature(ctx, feature)
			if err == nil || !strings.Contains(err.Error(), "no surviving bound tabs") {
				t.Fatalf("expected refusal without bound tabs, got %v", err)
			}
			if s.count("workspace.create") != 1 || s.count("tab.create") != 1 {
				t.Fatal("invalid binding created more terminals")
			}
		})
	}
}

func TestAdapterRestoredSessionIgnoresDisplayMetadata(t *testing.T) {
	for _, overviewClosed := range []bool{false, true} {
		t.Run(fmt.Sprintf("overviewClosed=%t", overviewClosed), func(t *testing.T) {
			s, dir, feature := adapterFixture(t)
			ctx := context.Background()
			if err := testAdapter(t, s, dir, "").OpenFeature(ctx, feature); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			caller := s.focusedPane
			for id, workspace := range s.workspaces {
				workspace.Tokens = map[string]string{}
				workspace.Label = "renamed by user"
				s.workspaces[id] = workspace
			}
			for id, tab := range s.tabs {
				if overviewClosed && tab.Label == "Overview" {
					delete(s.tabs, id)
				}
			}
			s.mu.Unlock()
			// A fresh CLI process must resolve context before the picker can run.
			a := testAdapter(t, s, dir, caller)
			identity, err := a.Current(ctx)
			if err != nil || identity.Type != feature.Workstream.Type || identity.WorkstreamID != feature.Workstream.WorkstreamID || identity.FeatureID != feature.ID {
				t.Fatalf("restored context = %+v, error = %v", identity, err)
			}
			if err := a.OpenWorkstream(ctx, feature.Workstream); err != nil {
				t.Fatal(err)
			}
			if err := a.OpenFeature(ctx, feature); err != nil {
				t.Fatal(err)
			}
			feature.Name = "renamed feature"
			if err := a.RenameFeature(ctx, feature); err != nil {
				t.Fatal(err)
			}
			feature.Workstream.Name = "renamed workstream"
			if err := a.RenameWorkstream(ctx, feature.Workstream); err != nil {
				t.Fatal(err)
			}
			if s.count("workspace.create") != 1 || s.count("tab.create") != 1 {
				t.Fatal("restored session created duplicate terminals")
			}
			if s.lastCall("tab.focus").Params["tab_id"] != s.panes[caller].TabID {
				t.Fatal("restored session focused a different feature tab")
			}
		})
	}
}

func TestAdapterSeparatesSocketSessions(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	ctx := context.Background()
	if err := testAdapter(t, s, dir, "").OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	other := newAdapterServer(t)
	if err := testAdapter(t, other, dir, "").OpenFeature(ctx, feature); err != nil {
		t.Fatal(err)
	}
	if other.count("workspace.create") != 1 || other.count("tab.create") != 1 {
		t.Fatal("second socket did not get its own terminal bindings")
	}
	entries, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected separate persisted session bindings: %v, %v", entries, err)
	}
}

func TestAdapterAmbiguousCreationDoesNotDuplicate(t *testing.T) {
	for _, method := range []string{"workspace.create", "tab.create"} {
		t.Run(method, func(t *testing.T) {
			s, dir, feature := adapterFixture(t)
			s.mu.Lock()
			s.faults[method] = []adapterFault{{Drop: true}}
			s.mu.Unlock()
			a := testAdapter(t, s, dir, "")
			if err := a.OpenFeature(context.Background(), feature); err == nil {
				t.Fatal("expected lost response error")
			}
			err := testAdapter(t, s, dir, "").OpenFeature(context.Background(), feature)
			if err == nil || !strings.Contains(err.Error(), "uncertain outcome") {
				t.Fatalf("expected persisted ambiguous-state refusal, got %v", err)
			}
			if s.count(method) != 1 {
				t.Fatal("retry duplicated an ambiguous terminal creation")
			}
		})
	}
}

func TestAdapterExplicitRejectionCanRetry(t *testing.T) {
	for _, method := range []string{"workspace.create", "tab.create"} {
		t.Run(method, func(t *testing.T) {
			s, dir, feature := adapterFixture(t)
			s.mu.Lock()
			s.faults[method] = []adapterFault{{Reject: true}}
			s.mu.Unlock()
			err := testAdapter(t, s, dir, "").OpenFeature(context.Background(), feature)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != "test_rejected" {
				t.Fatalf("expected definite API rejection, got %v", err)
			}
			if err := testAdapter(t, s, dir, "").OpenFeature(context.Background(), feature); err != nil {
				t.Fatalf("retry after explicit rejection: %v", err)
			}
			if s.count(method) != 2 {
				t.Fatal("explicit rejection did not allow a clean retry")
			}
		})
	}
}

func TestAdapterReopenRepairsOverviewRename(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	s.mu.Lock()
	s.faults["tab.rename"] = []adapterFault{{Reject: true}}
	s.mu.Unlock()
	ctx := context.Background()
	err := testAdapter(t, s, dir, "").OpenWorkstream(ctx, feature.Workstream)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "test_rejected" {
		t.Fatalf("expected initial Overview rename rejection, got %v", err)
	}
	overviewID := s.lastCall("tab.rename").Params["tab_id"].(string)
	if err := testAdapter(t, s, dir, "").OpenWorkstream(ctx, feature.Workstream); err != nil {
		t.Fatalf("reopening after Overview rename failure: %v", err)
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 0 {
		t.Fatal("repairing Overview created additional terminals")
	}
	if s.count("tab.rename") != 2 || s.lastCall("tab.rename").Params["tab_id"] != overviewID {
		t.Fatal("reopening did not retry the original Overview rename")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tabs) != 1 || s.tabs[overviewID].Label != "Overview" {
		t.Fatal("initial tab did not recover its canonical Overview label")
	}
}

func TestAdapterRecoversLegacyBindingWithoutMarker(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	a := testAdapter(t, s, dir, "")
	ctx := context.Background()
	if err := a.OpenWorkstream(ctx, feature.Workstream); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(a.statePath)
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce a v1.1 binding saved after the creation reply, but before
	// metadata publication completed. Herdr then restores without metadata.
	var saved map[string]any
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	binding := saved["workspaces"].(map[string]any)[workspaceKey(feature.Workstream)].(map[string]any)
	binding["pending"] = true
	binding["nonce"] = "legacy-marker"
	data, err = json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for id, workspace := range s.workspaces {
		workspace.Tokens = map[string]string{}
		s.workspaces[id] = workspace
	}
	caller := ""
	for _, pane := range s.panes {
		caller = pane.ID
	}
	s.mu.Unlock()
	identity, err := testAdapter(t, s, dir, caller).Current(ctx)
	if err != nil || identity.WorkstreamID != feature.Workstream.WorkstreamID {
		t.Fatalf("legacy context = %+v, error = %v", identity, err)
	}
	if err := testAdapter(t, s, dir, "").OpenWorkstream(ctx, feature.Workstream); err != nil {
		t.Fatalf("recovering legacy binding: %v", err)
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 0 {
		t.Fatal("legacy binding recovery created additional terminals")
	}
	data, err = os.ReadFile(a.statePath)
	if err != nil {
		t.Fatal(err)
	}
	var recovered state
	if err := json.Unmarshal(data, &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.Workspaces[workspaceKey(feature.Workstream)].Pending || strings.Contains(string(data), "nonce") {
		t.Fatal("legacy binding retained pending state or custom marker")
	}
}

func TestAdapterMetadataFailureKeepsConfirmedBinding(t *testing.T) {
	for _, fault := range []adapterFault{{Drop: true}, {Reject: true}} {
		t.Run(fmt.Sprintf("drop=%t", fault.Drop), func(t *testing.T) {
			s, dir, feature := adapterFixture(t)
			s.mu.Lock()
			s.faults["workspace.report_metadata"] = []adapterFault{fault}
			s.mu.Unlock()
			a := testAdapter(t, s, dir, "")
			ctx := context.Background()
			if err := a.OpenWorkstream(ctx, feature.Workstream); err == nil {
				t.Fatal("expected metadata failure")
			}
			data, err := os.ReadFile(a.statePath)
			if err != nil {
				t.Fatal(err)
			}
			var saved state
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			binding := saved.Workspaces[workspaceKey(feature.Workstream)]
			if binding.Pending || binding.ID == "" || binding.OverviewID == "" || strings.Contains(string(data), "nonce") {
				t.Fatal("confirmed IDs were not saved independently of metadata")
			}
			if err := testAdapter(t, s, dir, "").OpenWorkstream(ctx, feature.Workstream); err != nil {
				t.Fatal(err)
			}
			if s.count("workspace.create") != 1 {
				t.Fatal("metadata failure duplicated a workspace")
			}
		})
	}
}

func TestAdapterConcurrentOpenCreatesOnce(t *testing.T) {
	s, dir, feature := adapterFixture(t)
	const opens = 8
	var wg sync.WaitGroup
	results := make(chan error, opens)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for range opens {
		a := testAdapter(t, s, dir, "")
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- a.OpenFeature(ctx, feature)
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if s.count("workspace.create") != 1 || s.count("tab.create") != 1 {
		t.Fatal("concurrent opens created duplicate terminals")
	}
}
