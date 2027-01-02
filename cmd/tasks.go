package cmd

import (
	"errors"
	"fmt"

	"github.com/liamawhite/workstreams/pkg/workflow"
	"github.com/spf13/cobra"
)

func (a *application) typesCommand() *cobra.Command {
	root := &cobra.Command{Use: "types", Aliases: []string{"type"}, Short: "Configure home-backed types"}
	root.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		types, err := a.service.Store.Types()
		if err != nil {
			return err
		}
		return a.output(cmd, types)
	}})
	var repository, home string
	add := &cobra.Command{Use: "add <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		t, err := a.service.Store.AddType(cmd.Context(), args[0], repository, home)
		if err != nil {
			return err
		}
		return a.output(cmd, t)
	}}
	add.Flags().StringVar(&repository, "repository", "", "home repository clone URL")
	add.Flags().StringVar(&home, "home", "", "home repository root (default ~/workstreams/<type>)")
	root.AddCommand(add)
	return root
}

func (a *application) homeCommand() *cobra.Command {
	root := &cobra.Command{Use: "home", Short: "Set up the selected type's home checkout"}
	root.AddCommand(&cobra.Command{Use: "setup", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		selection, err := a.resolve(cmd)
		if err != nil {
			return err
		}
		t, err := a.service.Store.SetupHome(cmd.Context(), selection.Type.Key)
		if err != nil {
			return err
		}
		return a.output(cmd, t)
	}})
	return root
}

func (a *application) featureCommand() *cobra.Command {
	root := &cobra.Command{Use: "feature", Aliases: []string{"features"}, Short: "Manage independent features within a workstream", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return a.pickFeature(cmd) }}
	for _, action := range []string{"add", "switch", "list", "rename", "archive", "restore"} {
		root.AddCommand(a.taskCommand(action, true))
	}
	return root
}

func (a *application) taskCommand(action string, feature bool) *cobra.Command {
	use := action
	argc := cobra.NoArgs
	if action != "list" {
		use += " <key>"
		argc = cobra.ExactArgs(1)
	}
	if action == "add" {
		use = "add <name>"
	}
	if action == "switch" && feature {
		use = "switch <key> [key...]"
		argc = cobra.MinimumNArgs(1)
	}
	if action == "rename" {
		use += " <display-name>"
		argc = cobra.ExactArgs(2)
	}
	var all bool
	command := &cobra.Command{Use: use, Args: argc, RunE: func(cmd *cobra.Command, args []string) error {
		selectors := a.selectors
		if action == "switch" || action == "rename" || action == "archive" || action == "restore" {
			if feature {
				selectors.Feature = args[0]
			} else {
				selectors.Workstream = args[0]
				selectors.Feature = ""
			}
		}
		selection, err := a.service.Resolve(cmd.Context(), selectors, shellEnvironment())
		if err != nil {
			return err
		}
		workstream := ""
		if feature {
			if selection.Workstream == nil {
				return errors.New("select a workstream with --workstream or the shell context")
			}
			workstream = selection.Workstream.Key
		}
		switch action {
		case "add":
			selection, err = a.service.Create(cmd.Context(), selection.Type.Key, workstream, args[0])
			if err != nil {
				return err
			}
			return a.selected(cmd, selection)
		case "list":
			items, err := a.service.Store.List(selection.Type.Key, workstream, all)
			if err != nil {
				return err
			}
			return a.output(cmd, items)
		case "switch":
			if feature {
				selections := []workflow.Selection{selection}
				for _, key := range args[1:] {
					requested, err := a.service.Store.Select(selection.Type.Key, workstream, key)
					if err != nil {
						return fmt.Errorf("select feature %q: %w", key, err)
					}
					selections = append(selections, requested)
				}
				opened, err := a.service.OpenFeatures(cmd.Context(), selections)
				if err != nil {
					return err
				}
				return a.selectedMany(cmd, opened)
			}
			if !feature {
				selection.Feature = nil
			}
			if err := a.service.Open(cmd.Context(), selection); err != nil {
				return err
			}
			return a.selected(cmd, selection)
		case "rename":
			if !feature {
				selection.Feature = nil
			}
			selection, err = a.service.Rename(cmd.Context(), selection, args[1])
			if err != nil {
				return err
			}
			return a.output(cmd, selection)
		case "archive", "restore":
			archived := action == "archive"
			featureKey := ""
			if feature {
				featureKey = selection.Feature.Key
			}
			selection, err = a.service.Store.Update(cmd.Context(), selection.Type.Key, selection.Workstream.Key, featureKey, "", &archived)
			if err != nil {
				return err
			}
			return a.output(cmd, selection)
		}
		return fmt.Errorf("unknown action %q", action)
	}}
	if action == "switch" {
		command.Aliases = []string{"sw"}
		if feature {
			command.Aliases = append(command.Aliases, "open")
		}
	}
	if action == "list" {
		command.Flags().BoolVar(&all, "all", false, "include archived tasks")
	}
	if action == "archive" && feature {
		command.Short = "Archive a feature and delete its source worktrees and local branches"
	}
	return command
}
