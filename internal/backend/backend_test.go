package backend

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/liamawhite/workstreams/pkg/multiplexer"
)

func environment(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestSelectOrdinaryShellAndExplicitBypass(t *testing.T) {
	for _, test := range []struct {
		name string
		mode string
		env  map[string]string
	}{
		{name: "outside Herdr", mode: "auto", env: map[string]string{}},
		{name: "stale socket outside Herdr", mode: "auto", env: map[string]string{"HERDR_SOCKET_PATH": "/missing/socket", "HERDR_PANE_ID": "w1:p1"}},
		{name: "explicit bypass inside Herdr", mode: "none", env: map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": "/missing/socket"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			mux, err := Select(test.mode, t.TempDir(), environment(test.env))
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := mux.(multiplexer.None); !ok {
				t.Fatalf("got %T, expected ordinary-shell backend", mux)
			}
		})
	}
}

func TestSelectReportsInvalidConfiguration(t *testing.T) {
	for _, test := range []struct {
		name string
		mode string
		env  map[string]string
		want string
	}{
		{name: "unknown mode", mode: "tmux", want: "choose auto, none, or herdr"},
		{name: "explicit Herdr outside terminal", mode: "herdr", want: "HERDR_ENV=1"},
		{name: "missing socket", mode: "auto", env: map[string]string{"HERDR_ENV": "1"}, want: "HERDR_SOCKET_PATH"},
		{name: "missing caller", mode: "herdr", env: map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": "/socket"}, want: "pane ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Select(test.mode, t.TempDir(), environment(test.env))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, expected %q", err, test.want)
			}
		})
	}
}

func TestHerdrDiscoveryUsesPopupPaneAndSelectedConfigDirectory(t *testing.T) {
	dir := t.TempDir()
	values := map[string]string{
		"HERDR_ENV": "1", "HERDR_SOCKET_PATH": "/local/session.sock",
		"HERDR_PANE_ID": "w1:p1", "HERDR_ACTIVE_PANE_ID": "w2:p2",
	}
	config, err := discoverHerdr(dir, environment(values))
	if err != nil {
		t.Fatal(err)
	}
	if config.CallerPaneID != "w2:p2" || config.SocketPath != "/local/session.sock" || config.StateDir != filepath.Join(dir, "multiplexers", "herdr") {
		t.Fatalf("wrong backend configuration: %+v", config)
	}
	delete(values, "HERDR_ACTIVE_PANE_ID")
	config, err = discoverHerdr(dir, environment(values))
	if err != nil || config.CallerPaneID != "w1:p1" {
		t.Fatalf("did not retain caller context: %+v, %v", config, err)
	}
}
