//go:build integration

package functional_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liamawhite/workstreams/pkg/workflow"
)

var binary, wrapper string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "workstreams-functional-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary = filepath.Join(dir, "workstreams")
	wrapper, err = filepath.Abs("../../workstreams.sh")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	if out, err := exec.Command("go", "build", "-o", binary, "../..").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type environment struct {
	dir string
	env []string
}

func newEnvironment(t *testing.T) environment {
	t.Helper()
	dir := t.TempDir()
	env := []string{}
	for _, entry := range os.Environ() {
		key := strings.SplitN(entry, "=", 2)[0]
		if key == "HOME" || key == "PATH" || strings.HasPrefix(key, "WORKSTREAM") || strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "HERDR_") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "HOME="+dir, "PATH="+filepath.Dir(binary)+":"+os.Getenv("PATH"), "WORKSTREAMS_CONFIG_DIR="+filepath.Join(dir, "config"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	return environment{dir: dir, env: env}
}

func (e environment) run(t *testing.T, executable string, args ...string) string {
	t.Helper()
	command := exec.Command(executable, args...)
	command.Dir = e.dir
	command.Env = e.env
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", executable, args, err, out)
	}
	return string(out)
}

func (e environment) upstream(t *testing.T) string {
	t.Helper()
	path := filepath.Join(e.dir, "upstream")
	e.run(t, "git", "init", "--quiet", "--initial-branch=main", path)
	if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte("/workstreams/\n/.repos/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	e.run(t, "git", "-C", path, "add", ".gitignore")
	e.run(t, "git", "-C", path, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "Initial")
	return path
}

func TestFeatureArchiveCleansSourceCheckout(t *testing.T) {
	e := newEnvironment(t)
	upstream := e.upstream(t)
	e.run(t, binary, "types", "add", "service", "--repository", upstream)
	e.run(t, binary, "add", "release", "--type", "service")
	out := e.run(t, binary, "feature", "add", "rollout", "--type", "service", "--workstream", "release", "--json")
	var result struct {
		Selection workflow.Selection `json:"selection"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	f := result.Selection
	repository := filepath.Join(f.Type.Home.Path, ".repos", "source.git")
	checkout := filepath.Join(f.FeatureDir(), "source")
	e.run(t, "git", "clone", "--bare", "--", upstream, repository)
	e.run(t, "git", "--git-dir="+repository, "worktree", "add", "--no-track", "-b", "ws/release/rollout", checkout, "main")
	e.run(t, "git", "-C", checkout, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "Unpublished work")
	if err := os.WriteFile(filepath.Join(checkout, "unfinished.txt"), []byte("Discard with the archived checkout\n"), 0644); err != nil {
		t.Fatal(err)
	}
	e.run(t, binary, "feature", "archive", "rollout", "--type", "service", "--workstream", "release")
	if _, err := os.Stat(checkout); !os.IsNotExist(err) {
		t.Fatalf("archive retained source checkout: %v", err)
	}
	refs := e.run(t, "git", "--git-dir="+repository, "for-each-ref", "--format=%(refname)", "refs/heads/ws/release/rollout")
	if strings.TrimSpace(refs) != "" {
		t.Fatal("archive retained the source branch")
	}
	e.run(t, binary, "feature", "restore", "rollout", "--type", "service", "--workstream", "release")
	if _, err := os.Stat(filepath.Join(f.FeatureDir(), ".feature.yaml")); err != nil {
		t.Fatalf("archive removed feature metadata: %v", err)
	}
}

func TestCLIWorkflowAcrossTypes(t *testing.T) {
	e := newEnvironment(t)
	upstream := e.upstream(t)
	for _, name := range []string{"istio", "personal"} {
		args := []string{"types", "add", name, "--repository", upstream}
		if name == "personal" {
			args = append(args, "--home", filepath.Join(e.dir, "custom-personal-home"))
		}
		e.run(t, binary, args...)
		e.run(t, binary, "add", "Shared work", "--type", name)
		output := e.run(t, binary, "feature", "add", "Same feature", "--type", name, "--workstream", "shared-work", "--json")
		var result struct {
			Cwd       string             `json:"cwd"`
			Selection workflow.Selection `json:"selection"`
		}
		if err := json.Unmarshal([]byte(output), &result); err != nil {
			t.Fatal(err)
		}
		if result.Selection.Feature.Key != "same-feature" || result.Selection.Type.Key != name || result.Cwd != result.Selection.Type.Home.Path {
			t.Fatal("wrong feature selection")
		}
		expectedHome := filepath.Join(e.dir, "workstreams", "istio")
		if name == "personal" {
			expectedHome = filepath.Join(e.dir, "custom-personal-home")
		}
		expectedHome, err := filepath.EvalSymlinks(expectedHome)
		if err != nil || result.Cwd != expectedHome {
			t.Fatalf("type %s home: got %q, want %q; %v", name, result.Cwd, expectedHome, err)
		}
		e.run(t, binary, "feature", "rename", "same-feature", "Renamed feature", "--type", name, "--workstream", "shared-work")
		e.run(t, binary, "feature", "archive", "same-feature", "--type", name, "--workstream", "shared-work")
		if output := e.run(t, binary, "feature", "list", "--type", name, "--workstream", "shared-work", "--json"); strings.TrimSpace(output) != "[]" {
			t.Fatal("archive remains in active list")
		}
		e.run(t, binary, "feature", "restore", "same-feature", "--type", name, "--workstream", "shared-work")
		e.run(t, binary, "feature", "switch", "same-feature", "--type", name, "--workstream", "shared-work")
	}
	if output := e.run(t, binary, "--version"); !strings.HasPrefix(output, "workstreams version 1.") {
		t.Fatalf("wrong major version: %s", output)
	}
}

func TestShellContextWithoutAnExternalParser(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			e := newEnvironment(t)
			upstream := e.upstream(t)
			home := filepath.Join(e.dir, "home $(touch PWNED)")
			e.run(t, binary, "types", "add", "istio", "--repository", upstream, "--home", home)
			script := `source "$1"
workstreams add "Shared work" --type istio >/dev/null || exit 1
workstreams feature add "Same feature" >/dev/null || exit 2
test "$PWD" = "$WORKSTREAM_HOME" || exit 3
test "$WORKSTREAM_FEATURE_KEY" = "same-feature" || exit 4
workstreams context --json >/dev/null || exit 5
workstreams switch shared-work >/dev/null || exit 6
test -z "${WORKSTREAM_FEATURE_ID:-}" || exit 7
test -z "${WORKSTREAM_FEATURE_DIR:-}" || exit 8
printf 'CONTEXT_OK\n'
`
			output := e.run(t, shell, "-f", "-c", script, "workstreams-test", wrapper)
			if !strings.Contains(output, "CONTEXT_OK") {
				t.Fatal(output)
			}
			if _, err := os.Stat(filepath.Join(e.dir, "PWNED")); !os.IsNotExist(err) {
				t.Fatal("shell text was evaluated")
			}
		})
	}
}

func featureEnvironment(t *testing.T) environment {
	t.Helper()
	e := newEnvironment(t)
	upstream := e.upstream(t)
	e.run(t, binary, "types", "add", "life", "--repository", upstream)
	e.run(t, binary, "add", "design", "--type", "life")
	for _, key := range []string{"garage", "office-east", "office-west"} {
		e.run(t, binary, "feature", "add", key, "--type", "life", "--workstream", "design")
	}
	return e
}

func TestOpenMultipleFeaturesAndLastContext(t *testing.T) {
	e := featureEnvironment(t)
	contextPath := filepath.Join(e.dir, "context.json")
	output := e.run(t, binary, "feature", "open", "office-west", "garage", "office-west", "office-east",
		"--type", "life", "--workstream", "design", "--context-file", contextPath, "--json")
	var result struct {
		Cwd       string               `json:"cwd"`
		Env       map[string]string    `json:"env"`
		Selection workflow.Selection   `json:"selection"`
		Opened    []workflow.Selection `json:"opened"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	want := []string{"office-west", "garage", "office-east"}
	if len(result.Opened) != len(want) {
		t.Fatalf("opened %d features, want %d: %s", len(result.Opened), len(want), output)
	}
	for i, selection := range result.Opened {
		if selection.Feature == nil || selection.Feature.Key != want[i] {
			t.Fatalf("opened feature %d: %#v, want %s", i, selection.Feature, want[i])
		}
	}
	if result.Selection.Feature == nil || result.Selection.Feature.Key != "office-east" ||
		result.Env["WORKSTREAM_FEATURE_KEY"] != "office-east" || result.Cwd != result.Selection.Type.Home.Path {
		t.Fatalf("batch did not select the last distinct feature at the home root: %s", output)
	}
	contextData, err := os.ReadFile(contextPath)
	if err != nil {
		t.Fatal(err)
	}
	var handoff struct {
		Selection workflow.Selection `json:"selection"`
		Env       map[string]string  `json:"env"`
	}
	if err := json.Unmarshal(contextData, &handoff); err != nil {
		t.Fatal(err)
	}
	if handoff.Selection.Feature == nil || handoff.Selection.Feature.ID != result.Selection.Feature.ID ||
		handoff.Env["WORKSTREAM_FEATURE_ID"] != result.Selection.Feature.ID {
		t.Fatalf("wrong single-feature handoff: %s", contextData)
	}

	// Repeating one feature retains the ordinary single-selection response.
	output = e.run(t, binary, "feature", "switch", "garage", "garage", "--type", "life", "--workstream", "design", "--json")
	var single map[string]json.RawMessage
	if err := json.Unmarshal([]byte(output), &single); err != nil {
		t.Fatal(err)
	}
	if _, ok := single["opened"]; ok {
		t.Fatalf("one distinct feature unexpectedly returned a batch: %s", output)
	}
}

func TestBatchFeatureFailureDoesNotWriteContext(t *testing.T) {
	for _, test := range []struct {
		name string
		keys []string
	}{
		{name: "missing-first", keys: []string{"missing", "garage", "office-east"}},
		{name: "missing-middle", keys: []string{"garage", "missing", "office-east"}},
		{name: "missing-last", keys: []string{"garage", "office-east", "missing"}},
		{name: "archived", keys: []string{"garage", "office-west"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := featureEnvironment(t)
			if test.name == "archived" {
				e.run(t, binary, "feature", "archive", "office-west", "--type", "life", "--workstream", "design")
			}
			contextPath := filepath.Join(e.dir, "failed-context.json")
			args := append([]string{"feature", "open"}, test.keys...)
			args = append(args, "--type", "life", "--workstream", "design", "--context-file", contextPath)
			command := exec.Command(binary, args...)
			command.Dir, command.Env = e.dir, e.env
			if output, err := command.CombinedOutput(); err == nil {
				t.Fatalf("invalid batch succeeded: %s", output)
			}
			if _, err := os.Stat(contextPath); !os.IsNotExist(err) {
				t.Fatalf("failed batch wrote a successful shell handoff: %v", err)
			}
		})
	}
}

func TestShellSelectsLastFeatureInBatch(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			e := featureEnvironment(t)
			script := `source "$1"
workstreams feature switch garage office-west office-east garage --type life --workstream design >/dev/null || exit 1
test "$PWD" = "$WORKSTREAM_HOME" || exit 2
test "$WORKSTREAM_KEY" = design || exit 3
test "$WORKSTREAM_FEATURE_KEY" = office-east || exit 4
test "$WORKSTREAM_FEATURE_DIR" = "$WORKSTREAM_HOME/workstreams/design/features/office-east" || exit 5
workstreams context --json || exit 6
`
			output := e.run(t, shell, "-f", "-c", script, "workstreams-test", wrapper)
			var context struct {
				Selection workflow.Selection `json:"selection"`
			}
			if err := json.Unmarshal([]byte(output), &context); err != nil {
				t.Fatal(err)
			}
			if context.Selection.Feature == nil || context.Selection.Feature.Key != "office-east" {
				t.Fatalf("shell context differs from the final distinct feature: %s", output)
			}
		})
	}
}
