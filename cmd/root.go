package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/liamawhite/workstreams/internal/backend"
	"github.com/liamawhite/workstreams/pkg/multiplexer"
	"github.com/liamawhite/workstreams/pkg/workflow"
	"github.com/spf13/cobra"
)

var Version = "1.1.0"
var Commit = "none"
var BuildTime = "unknown"

// NewCommand is the composition boundary: handlers never inspect backend socket
// paths, terminal IDs, or backend-specific environment variables. A nil backend
// selects the configured implementation after flags and the store are resolved.
func NewCommand(store *workflow.Store, mux multiplexer.Multiplexer) *cobra.Command {
	a := &application{service: &workflow.Service{Store: store, Multiplexer: mux}}
	root := &cobra.Command{
		Use: "workstreams", Short: "Manage home repositories, workstreams, and features",
		SilenceUsage: true, SilenceErrors: true, Version: Version,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if a.contextFormat != "json" && a.contextFormat != "nul" {
				return errors.New("--context-format must be json or nul")
			}
			if a.service.Store == nil {
				var err error
				a.service.Store, err = workflow.NewStore(a.configDir)
				if err != nil {
					return err
				}
			}
			if mux == nil {
				var err error
				a.service.Multiplexer, err = backend.Select(a.backend, a.service.Store.ConfigDir, os.Getenv)
				if err != nil {
					return err
				}
			}
			return nil
		},
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return a.pickWorkstream(cmd) },
	}
	root.PersistentFlags().StringVar(&a.configDir, "config-dir", os.Getenv("WORKSTREAMS_CONFIG_DIR"), "configuration directory (default ~/.workstreams)")
	root.PersistentFlags().StringVar(&a.backend, "multiplexer", "auto", "terminal backend: auto, none, or herdr")
	root.PersistentFlags().StringVar(&a.selectors.Type, "type", "", "type key")
	root.PersistentFlags().StringVar(&a.selectors.Workstream, "workstream", "", "workstream key within the selected type")
	root.PersistentFlags().StringVar(&a.selectors.Feature, "feature", "", "feature key within the selected workstream")
	root.PersistentFlags().BoolVar(&a.json, "json", false, "print compact machine-readable JSON")
	root.PersistentFlags().StringVar(&a.contextFile, "context-file", "", "write structured shell context after successful selection")
	root.PersistentFlags().StringVar(&a.contextFormat, "context-format", "json", "shell context file format: json or nul")
	root.AddCommand(a.typesCommand(), a.homeCommand(), a.featureCommand())
	root.AddCommand(a.currentCommand())
	for _, action := range []string{"add", "switch", "list", "rename", "archive", "restore"} {
		root.AddCommand(a.taskCommand(action, false))
	}
	root.AddCommand(&cobra.Command{Use: "context", Short: "Resolve the active task identity", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selection, err := a.resolve(cmd)
			if err != nil {
				return err
			}
			return a.output(cmd, handoff(selection))
		}})
	root.AddCommand(&cobra.Command{Use: "version", Short: "Print build information", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.output(cmd, map[string]string{"version": Version, "commit": Commit, "build_time": BuildTime})
		}})
	root.AddCommand(&cobra.Command{Use: "remove <key>", Aliases: []string{"rm"}, Short: "Explain v1 archival behavior", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return errors.New("v1 does not recursively delete workstreams; use archive to retain worktrees and unfinished work")
		}})
	return root
}

type application struct {
	service                                        *workflow.Service
	selectors                                      workflow.Selectors
	configDir, contextFile, contextFormat, backend string
	json                                           bool
}

type shellContext struct {
	SchemaVersion int                `json:"schema_version"`
	Cwd           string             `json:"cwd"`
	Env           map[string]string  `json:"env"`
	Selection     workflow.Selection `json:"selection"`
}

func handoff(selection workflow.Selection) shellContext {
	return shellContext{SchemaVersion: 1, Cwd: selection.Type.Home.Path, Env: selection.Environment(), Selection: selection}
}

func (a *application) output(cmd *cobra.Command, value any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	if !a.json {
		encoder.SetIndent("", "  ")
	}
	return encoder.Encode(value)
}

func (a *application) selected(cmd *cobra.Command, selection workflow.Selection) error {
	value := handoff(selection)
	if err := a.writeContext(value); err != nil {
		return err
	}
	return a.output(cmd, value)
}

func (a *application) selectedMany(cmd *cobra.Command, selections []workflow.Selection) error {
	if len(selections) == 0 {
		return errors.New("no features were opened")
	}
	if len(selections) == 1 {
		return a.selected(cmd, selections[0])
	}
	value := handoff(selections[len(selections)-1])
	if err := a.writeContext(value); err != nil {
		return err
	}
	return a.output(cmd, struct {
		shellContext
		Opened []workflow.Selection `json:"opened"`
	}{shellContext: value, Opened: selections})
}

func (a *application) writeContext(value shellContext) error {
	if a.contextFile != "" {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if a.contextFormat == "nul" {
			var fields bytes.Buffer
			fmt.Fprintf(&fields, "__cwd\x00%s\x00", value.Cwd)
			keys := make([]string, 0, len(value.Env))
			for key := range value.Env {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				fmt.Fprintf(&fields, "%s\x00%s\x00", key, value.Env[key])
			}
			data = fields.Bytes()
		}
		file, err := os.CreateTemp(filepath.Dir(a.contextFile), ".context-*")
		if err != nil {
			return err
		}
		defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
		if _, err := file.Write(data); err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		if err := os.Rename(file.Name(), a.contextFile); err != nil {
			return err
		}
	}
	return nil
}

func shellEnvironment() map[string]string {
	env := map[string]string{}
	for _, key := range []string{"WORKSTREAM_TYPE", "WORKSTREAM_HOME", "WORKSTREAM_ID", "WORKSTREAM_KEY", "WORKSTREAM_FEATURE_ID", "WORKSTREAM_FEATURE_KEY"} {
		env[key] = os.Getenv(key)
	}
	return env
}

func (a *application) resolve(cmd *cobra.Command) (workflow.Selection, error) {
	return a.service.Resolve(cmd.Context(), a.selectors, shellEnvironment())
}

func Execute() {
	if err := NewCommand(nil, nil).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
