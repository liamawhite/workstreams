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
