package cmd

import (
	"errors"

	"github.com/liamawhite/workstreams/internal/tui"
	"github.com/liamawhite/workstreams/pkg/workflow"
	"github.com/spf13/cobra"
)

func (a *application) pickWorkstream(cmd *cobra.Command) error {
	if a.json {
		return errors.New("use list --type <type> --json for noninteractive output")
	}
	types, err := a.service.Store.Types()
	if err != nil {
		return err
	}
	items := []tui.Item{}
	for _, t := range types {
		if a.selectors.Type != "" && a.selectors.Type != t.Key {
			continue
		}
		workstreams, err := a.service.Store.List(t.Key, "", false)
		if err != nil {
			return err
		}
		for _, item := range workstreams {
			items = append(items, tui.Item{Label: t.Name + " / " + item.Workstream.Name, Value: item})
		}
	}
	result, err := tui.Pick("Workstreams", items, true)
	if err != nil {
		return err
	}
	if result.Create {
		choices := []tui.Item{}
		for _, t := range types {
			if a.selectors.Type == "" || t.Key == a.selectors.Type {
				choices = append(choices, tui.Item{Label: t.Name, Value: workflow.Selection{Type: t}})
			}
		}
		if len(choices) == 0 {
			return errors.New("configure a type first with types add <name> --repository <url> (home defaults to ~/workstreams/<type>)")
		}
		choice, err := tui.Pick("Choose type", choices, false)
		if err != nil || choice.Selected == nil {
			return err
		}
		name, err := tui.Name("New workstream")
		if err != nil || name == "" {
			return err
		}
		selection, err := a.service.Create(cmd.Context(), choice.Selected.Type.Key, "", name)
		if err != nil {
			return err
		}
		return a.selected(cmd, selection)
	}
	if result.Selected == nil {
		return nil
	}
	if err := a.service.Open(cmd.Context(), *result.Selected); err != nil {
		return err
	}
	return a.selected(cmd, *result.Selected)
}

func (a *application) pickFeature(cmd *cobra.Command) error {
	if a.json {
		return errors.New("use feature list --json for noninteractive output")
	}
	parent, err := a.resolve(cmd)
	if err != nil {
		return err
	}
	if parent.Workstream == nil {
		return errors.New("select a workstream first")
	}
	features, err := a.service.Store.List(parent.Type.Key, parent.Workstream.Key, false)
	if err != nil {
		return err
	}
	items := []tui.Item{}
	for _, item := range features {
		items = append(items, tui.Item{Label: item.Feature.Name, Value: item})
	}
	result, err := tui.PickMany(parent.Workstream.Name+" / Features", items, true)
	if err != nil {
		return err
	}
	if result.Create {
		name, err := tui.Name("New feature")
		if err != nil || name == "" {
			return err
		}
		selection, err := a.service.Create(cmd.Context(), parent.Type.Key, parent.Workstream.Key, name)
		if err != nil {
			return err
		}
		return a.selected(cmd, selection)
	}
	selections := result.Selections
	if len(selections) == 0 && result.Selected != nil {
		selections = []workflow.Selection{*result.Selected}
	}
	if len(selections) == 0 {
		return nil
	}
	opened, err := a.service.OpenFeatures(cmd.Context(), selections)
	if err != nil {
		return err
	}
	return a.selectedMany(cmd, opened)
}
