package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liamawhite/workstreams/pkg/multiplexer"
	"github.com/liamawhite/workstreams/pkg/workflow"
)

type mockMultiplexer struct {
	feature multiplexer.Feature
	opens   int
	err     error
}

func (m *mockMultiplexer) Current(context.Context) (multiplexer.Identity, error) {
	return multiplexer.Identity{}, multiplexer.ErrNoContext
}
func (m *mockMultiplexer) OpenWorkstream(context.Context, multiplexer.Workstream) error {
	m.opens++
	return m.err
}
func (m *mockMultiplexer) OpenFeature(_ context.Context, f multiplexer.Feature) error {
	m.feature = f
	m.opens++
	return m.err
}
func (m *mockMultiplexer) RenameWorkstream(context.Context, multiplexer.Workstream) error {
	return m.err
}
func (m *mockMultiplexer) RenameFeature(context.Context, multiplexer.Feature) error { return m.err }

func TestInjectedMultiplexerAndContextFile(t *testing.T) {
	root := t.TempDir()
	upstream := filepath.Join(root, "upstream")
	for _, args := range [][]string{{"init", "--quiet", "--initial-branch=main", upstream}, {"-C", upstream, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "Initial"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v\n%s", err, out)
		}
	}
	store, err := workflow.NewStore(filepath.Join(root, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddType(context.Background(), "istio", upstream, filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	mux := &mockMultiplexer{}
	run := func(args ...string) (string, error) {
		command := NewCommand(store, mux)
		var out bytes.Buffer
		command.SetOut(&out)
		command.SetErr(&out)
		command.SetArgs(args)
		err := command.Execute()
		return out.String(), err
	}
	if _, err := run("add", "work", "--type", "istio"); err != nil {
		t.Fatal(err)
	}
	contextFile := filepath.Join(root, "context")
	if _, err := run("feature", "add", "feature", "--type", "istio", "--workstream", "work", "--context-file", contextFile, "--context-format", "nul"); err != nil {
		t.Fatal(err)
	}
	if mux.opens != 2 || mux.feature.ID == "" || mux.feature.Workstream.Home != mux.feature.Env["WORKSTREAM_HOME"] {
		t.Fatal("commands bypassed the injected multiplexer/context")
	}
	data, err := os.ReadFile(contextFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("WORKSTREAM_FEATURE_KEY\x00feature\x00")) {
		t.Fatal("invalid NUL context")
	}
	if output, err := run("current", "--type", "istio", "--workstream", "work", "--feature", "feature"); err != nil || output != "work\n" {
		t.Fatalf("current workstream display name: %q, %v", output, err)
	}
	mux.err = errors.New("mock terminal failure")
	if _, err := run("feature", "add", "saved", "--type", "istio", "--workstream", "work"); err == nil || !strings.Contains(err.Error(), "task data is saved") {
		t.Fatalf("failure: %v", err)
	}
	if _, err := store.Select("istio", "work", "saved"); err != nil {
		t.Fatal("lost task after terminal failure")
	}
}

func TestBackendSelectionUsesFlagsAndResolvedConfiguration(t *testing.T) {
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_SOCKET_PATH", "")
	for _, test := range []struct {
		name string
		mode string
		want string
	}{
		{name: "ordinary shell override", mode: "none"},
		{name: "invalid backend", mode: "invalid", want: "unknown multiplexer"},
		{name: "auto discovery failure", mode: "auto", want: "HERDR_SOCKET_PATH"},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := NewCommand(nil, nil)
			var output bytes.Buffer
			command.SetOut(&output)
			command.SetErr(&output)
			command.SetArgs([]string{"types", "list", "--json", "--config-dir", t.TempDir(), "--multiplexer", test.mode})
			err := command.Execute()
			if test.want != "" {
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("got %v, expected %q", err, test.want)
				}
				return
			}
			if err != nil || strings.TrimSpace(output.String()) != "[]" {
				t.Fatalf("ordinary-shell command: %q, %v", output.String(), err)
			}
		})
	}
}

func TestInjectedBackendDoesNotDiscoverTheLiveTerminal(t *testing.T) {
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_SOCKET_PATH", "")
	store, err := workflow.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	command := NewCommand(store, &mockMultiplexer{})
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetArgs([]string{"types", "list", "--json"})
	if err := command.Execute(); err != nil || strings.TrimSpace(output.String()) != "[]" {
		t.Fatalf("injected backend depended on Herdr discovery: %q, %v", output.String(), err)
	}
}

type batchMultiplexer struct {
	mockMultiplexer
	features []multiplexer.Feature
	failAt   int
}

func (m *batchMultiplexer) OpenFeature(_ context.Context, feature multiplexer.Feature) error {
	m.opens++
	m.feature = feature
	m.features = append(m.features, feature)
	if m.opens == m.failAt {
		return errors.New("mock feature failure")
	}
	return nil
}

func featureBatchFixture(t *testing.T) (*workflow.Store, *batchMultiplexer, func(...string) (string, error)) {
	t.Helper()
	root := t.TempDir()
	upstream := filepath.Join(root, "upstream")
	for _, args := range [][]string{{"init", "--quiet", "--initial-branch=main", upstream}, {"-C", upstream, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "Initial"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v\n%s", err, out)
		}
	}
	store, err := workflow.NewStore(filepath.Join(root, "config"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.AddType(ctx, "life", upstream, filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetupHome(ctx, "life"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, "life", "", "design"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"garage", "office-east", "office-west"} {
		if _, err := store.Create(ctx, "life", "design", key); err != nil {
			t.Fatal(err)
		}
	}
	mux := &batchMultiplexer{}
	run := func(args ...string) (string, error) {
		command := NewCommand(store, mux)
		var output bytes.Buffer
		command.SetOut(&output)
		command.SetErr(&output)
		command.SetArgs(append(args, "--type", "life", "--workstream", "design", "--json"))
		err := command.Execute()
		return output.String(), err
	}
	return store, mux, run
}

func TestBatchFeatureOpeningPreservesOrderAndFinalContext(t *testing.T) {
	_, mux, run := featureBatchFixture(t)
	contextFile := filepath.Join(t.TempDir(), "context.json")
	output, err := run("feature", "open", "garage", "office-west", "office-east", "garage", "--context-file", contextFile)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		shellContext
		Opened []workflow.Selection `json:"opened"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	want := []string{"garage", "office-west", "office-east"}
	if len(result.Opened) != len(want) || len(mux.features) != len(want) {
		t.Fatalf("opened %d selections with %d terminal calls", len(result.Opened), len(mux.features))
	}
	for i, key := range want {
		if result.Opened[i].Feature.Key != key || mux.features[i].Env["WORKSTREAM_FEATURE_KEY"] != key || mux.features[i].Workstream.Home != result.Cwd {
			t.Fatalf("feature %d lost order or context: %+v", i, mux.features[i])
		}
	}
	if result.Selection.Feature.Key != "office-east" || result.Env["WORKSTREAM_FEATURE_KEY"] != "office-east" {
		t.Fatal("batch output did not select the final unique feature")
	}
	data, err := os.ReadFile(contextFile)
	if err != nil {
		t.Fatal(err)
	}
	var contextResult map[string]json.RawMessage
	if err := json.Unmarshal(data, &contextResult); err != nil {
		t.Fatal(err)
	}
	if _, exists := contextResult["opened"]; exists || !bytes.Contains(data, []byte(`"WORKSTREAM_FEATURE_KEY":"office-east"`)) {
		t.Fatal("context handoff must contain only the final shell context")
	}

	mux.opens, mux.features = 0, nil
	contextFile = filepath.Join(t.TempDir(), "context.nul")
	if _, err := run("feature", "sw", "office-east", "garage", "office-east", "--context-file", contextFile, "--context-format", "nul"); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(contextFile)
	if err != nil {
		t.Fatal(err)
	}
	if mux.opens != 2 || !bytes.Contains(data, []byte("WORKSTREAM_FEATURE_KEY\x00garage\x00")) {
		t.Fatal("NUL handoff did not follow first-occurrence deduplication order")
	}

	mux.opens, mux.features = 0, nil
	output, err = run("feature", "switch", "garage", "garage")
	if err != nil {
		t.Fatal(err)
	}
	if mux.opens != 1 || strings.Contains(output, `"opened"`) {
		t.Fatal("a single unique feature changed the existing output shape")
	}
}

func TestBatchFeaturePreflightRejectsInvalidOrArchivedWithoutOpening(t *testing.T) {
	store, mux, run := featureBatchFixture(t)
	archived := true
	if _, err := store.Update(context.Background(), "life", "design", "office-west", "", &archived); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		keys []string
		want string
	}{
		{name: "missing later feature", keys: []string{"garage", "missing"}, want: "missing"},
		{name: "archived later feature", keys: []string{"garage", "office-west"}, want: "archived"},
	} {
		t.Run(test.name, func(t *testing.T) {
			contextFile := filepath.Join(t.TempDir(), "context")
			args := append([]string{"feature", "open"}, test.keys...)
			args = append(args, "--context-file", contextFile)
			output, err := run(args...)
			if err == nil || !strings.Contains(err.Error(), test.want) || mux.opens != 0 || output != "" {
				t.Fatalf("preflight: output %q, opens %d, error %v", output, mux.opens, err)
			}
			if _, err := os.Stat(contextFile); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failed selection wrote a successful context handoff")
			}
		})
	}
}

func TestBatchFeatureFailureRetainsCompletedOpensWithoutContextHandoff(t *testing.T) {
	store, mux, run := featureBatchFixture(t)
	mux.failAt = 2
	contextFile := filepath.Join(t.TempDir(), "context")
	if err := os.WriteFile(contextFile, []byte("previous context"), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := run("feature", "switch", "garage", "office-west", "office-east", "--context-file", contextFile)
	if err == nil || !strings.Contains(err.Error(), "opened features garage") || !strings.Contains(err.Error(), `opening "office-west" failed`) || mux.opens != 2 || output != "" {
		t.Fatalf("partial failure: output %q, opens %d, error %v", output, mux.opens, err)
	}
	data, err := os.ReadFile(contextFile)
	if err != nil || string(data) != "previous context" {
		t.Fatal("partial failure overwrote the calling shell's existing context")
	}
	for _, key := range []string{"garage", "office-west", "office-east"} {
		if _, err := store.Select("life", "design", key); err != nil {
			t.Fatalf("partial failure removed task data: %v", err)
		}
	}
}
