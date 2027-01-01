package tui

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/liamawhite/workstreams/pkg/workflow"
)

func TestPickerHandlesKeyPressesAndKeepsAlternateScreen(t *testing.T) {
	m := model{title: "Features", items: []Item{
		{Label: "First", Value: workflow.Selection{Feature: &workflow.Record{ID: "first"}}},
		{Label: "Second", Value: workflow.Selection{Feature: &workflow.Record{ID: "second"}}},
	}}
	updated, _ := m.Update(tea.KeyReleaseMsg{Code: 'j', Text: "j"})
	m = updated.(model)
	if m.cursor != 0 {
		t.Fatal("key release moved the selection")
	}
	updated, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = updated.(model)
	view := m.View()
	if !view.AltScreen || !strings.Contains(view.Content, "> Second") {
		t.Fatal("picker lost its alternate screen or navigation")
	}
	updated, command := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(model)
	if m.result.Selected == nil || m.result.Selected.Feature.ID != "second" || command == nil {
		t.Fatal("Enter did not select the focused feature")
	}
	if _, ok := command().(tea.QuitMsg); !ok {
		t.Fatal("Enter did not quit the picker")
	}
}

func TestNameInputAndCancellationWithV2Keys(t *testing.T) {
	input := textinput.New()
	input.Focus()
	m := model{title: "New feature", editing: true, input: input}
	updated, _ := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = updated.(model)
	if m.input.Value() != "q" {
		t.Fatal("q should be text while editing a name")
	}
	updated, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if updated.(model).name != "q" {
		t.Fatal("Enter did not submit the input")
	}
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEscape}, {Code: 'c', Mod: tea.ModCtrl}} {
		updated, command := m.Update(key)
		if updated.(model).name != "" || command == nil {
			t.Fatal("cancel submitted the name or failed to quit")
		}
		if _, ok := command().(tea.QuitMsg); !ok {
			t.Fatal("cancel did not quit")
		}
	}
}
