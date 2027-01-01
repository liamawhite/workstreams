package cmd

import (
	"bytes"
	"context"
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
