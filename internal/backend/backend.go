// Package backend selects terminal adapters at the application's composition
// boundary. Workflow services and command handlers receive only the interface.
package backend

import (
	"fmt"
	"path/filepath"

	"github.com/liamawhite/workstreams/pkg/multiplexer"
	"github.com/liamawhite/workstreams/pkg/multiplexer/herdr"
)

// Select discovers the requested backend without connecting to a terminal. An
// injected environment lookup keeps discovery testable and out of the domain.
func Select(mode, configDir string, getenv func(string) string) (multiplexer.Multiplexer, error) {
	switch mode {
	case "none":
		return multiplexer.None{}, nil
	case "auto":
		if getenv("HERDR_ENV") != "1" {
			return multiplexer.None{}, nil
		}
	case "herdr":
	default:
		return nil, fmt.Errorf("unknown multiplexer %q; choose auto, none, or herdr", mode)
	}
	config, err := discoverHerdr(configDir, getenv)
	if err != nil {
		return nil, err
	}
	return herdr.New(config)
}

func discoverHerdr(configDir string, getenv func(string) string) (herdr.Config, error) {
	if getenv("HERDR_ENV") != "1" {
		return herdr.Config{}, fmt.Errorf("herdr requires a managed terminal (HERDR_ENV=1); use --multiplexer none for ordinary-shell operation")
	}
	socketPath := getenv("HERDR_SOCKET_PATH")
	if socketPath == "" {
		return herdr.Config{}, fmt.Errorf("herdr did not provide HERDR_SOCKET_PATH; use --multiplexer none to bypass terminal integration")
	}
	// Popup commands receive an explicit active pane. A normal shell instead
	// resolves the calling pane, even if the user focuses another terminal.
	paneID := getenv("HERDR_ACTIVE_PANE_ID")
	if paneID == "" {
		paneID = getenv("HERDR_PANE_ID")
	}
	if paneID == "" {
		return herdr.Config{}, fmt.Errorf("herdr did not provide an active or calling pane ID; use --multiplexer none to bypass terminal integration")
	}
	return herdr.Config{
		SocketPath:   socketPath,
		StateDir:     filepath.Join(configDir, "multiplexers", "herdr"),
		CallerPaneID: paneID,
	}, nil
}
