package tui

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/liamawhite/workstreams/pkg/workflow"
)

func fixtureItems() []Item {
	return []Item{
		{Label: "istio / Compression", Value: workflow.Selection{Type: workflow.Type{Name: "istio"}, Workstream: &workflow.Record{ID: "compression", Name: "Compression"}}},
		{Label: "personal / Blog", Value: workflow.Selection{Type: workflow.Type{Name: "personal"}, Workstream: &workflow.Record{ID: "blog", Name: "Blog"}}},
		{Label: "istio / Rate limiting", Value: workflow.Selection{Type: workflow.Type{Name: "istio"}, Workstream: &workflow.Record{ID: "ratelimit", Name: "Rate limiting"}}},
	}
}

func press(m model, key tea.KeyPressMsg) (model, tea.Cmd) {
	updated, command := m.Update(key)
	return updated.(model), command
}

func TestPickerNavigationSelectionAndAlternateScreen(t *testing.T) {
	m := newModel("Workstreams", fixtureItems(), true)
	updated, _ := m.Update(tea.KeyReleaseMsg{Code: 'j', Text: "j"})
	m = updated.(model)
	if m.cursor != 0 {
		t.Fatal("key release moved the selection")
	}
	m, _ = press(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	view := m.View()
	if !view.AltScreen || m.cursor != 1 || !strings.Contains(view.Content, "Blog") {
		t.Fatal("picker lost its alternate screen or navigation")
	}
	m, command := press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.result.Selected == nil || m.result.Selected.Workstream.ID != "blog" || command == nil {
		t.Fatal("Enter did not select the focused workstream")
	}
	if _, ok := command().(tea.QuitMsg); !ok {
		t.Fatal("Enter did not quit the picker")
	}
}

func TestFilteringMatchesNamesAndTypesAndPreservesIdentity(t *testing.T) {
	m := newModel("Workstreams", fixtureItems(), true)
	m, _ = press(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	m, _ = press(m, tea.KeyPressMsg{Code: 'i', Text: "ISTIO"})
	matches := m.matching()
	if len(matches) != 2 || matches[0] != 0 || matches[1] != 2 {
		t.Fatalf("filter did not match type case insensitively: %v", matches)
	}
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.result.Selected == nil || m.result.Selected.Workstream.ID != "ratelimit" {
		t.Fatal("filter navigation returned the wrong original selection")
	}
}

func TestFilterTypingDoesNotTriggerNavigationOrCreate(t *testing.T) {
	m := newModel("Workstreams", fixtureItems(), true)
	m, _ = press(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, text := range []string{"j", "k", "a", "q"} {
		var command tea.Cmd
		m, command = press(m, tea.KeyPressMsg{Code: rune(text[0]), Text: text})
		if m.result.Create || m.result.Selected != nil {
			t.Fatalf("typing %s triggered a picker action", text)
		}
		if command != nil {
			if _, ok := command().(tea.QuitMsg); ok {
				t.Fatalf("typing %s quit filtering", text)
			}
		}
	}
	if m.input.Value() != "jkaq" {
		t.Fatalf("filter text = %q", m.input.Value())
	}
	m, command := press(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.searching || m.input.Value() != "" || command != nil || len(m.matching()) != 3 {
		t.Fatal("Escape did not clear the filter and restore the list")
	}
	_, command = press(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if command == nil {
		t.Fatal("second Escape did not close the picker")
	}
}

func TestNoMatchesCannotSelectAndCanCreate(t *testing.T) {
	m := newModel("Workstreams", fixtureItems(), true)
	m.searching = true
	m.input.SetValue("unmatched")
	m, command := press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if command != nil || m.result.Selected != nil || !strings.Contains(m.content(), "No matches") {
		t.Fatal("Enter on an empty search closed or selected an item")
	}
	m, command = press(m, tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	if !m.result.Create || command == nil {
		t.Fatal("Ctrl+N did not create from an empty search")
	}
	m = newModel("Choose type", nil, false)
	m, command = press(m, tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	if m.result.Create || command != nil {
		t.Fatal("create action was available when creation is disabled")
	}
}

func TestPaginationKeepsFocusedItemVisibleAndBoundsCursor(t *testing.T) {
	items := make([]Item, 30)
	for i := range items {
		items[i].Label = fmt.Sprintf("Item %02d", i)
	}
	m := newModel("Workstreams", items, true)
	m.height = 18
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	if m.cursor != 29 || !strings.Contains(m.content(), "Item 29") || strings.Contains(m.content(), "Item 00") {
		t.Fatal("scrolling did not keep the final item in view")
	}
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.cursor != 29 {
		t.Fatal("cursor moved past the final item")
	}
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.cursor != 24 {
		t.Fatalf("page up did not move a visible page: %d", m.cursor)
	}
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyHome})
	m, _ = press(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.cursor != 0 {
		t.Fatal("cursor moved before the first item")
	}
}

func TestLayoutFitsSmallAndWideTerminals(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 20, Height: 6}, {Width: 40, Height: 12}, {Width: 44, Height: 16}, {Width: 80, Height: 24}, {Width: 120, Height: 36}} {
		for _, editing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dx%d/name=%t", size.Width, size.Height, editing), func(t *testing.T) {
				m := newModel("Workstreams", fixtureItems(), true)
				m.editing = editing
				m.input.SetValue(strings.Repeat("界", 50))
				m.input.Focus()
				updated, _ := m.Update(size)
				m = updated.(model)
				content := m.content()
				if width := lipgloss.Width(content); width > size.Width {
					t.Fatalf("layout width %d exceeds terminal width %d:\n%s", width, size.Width, content)
				}
				if height := lipgloss.Height(content); height > size.Height {
					t.Fatalf("layout height %d exceeds terminal height %d:\n%s", height, size.Height, content)
				}
			})
		}
	}
}

func TestNameInputValidationAndCancellation(t *testing.T) {
	input := textinput.New()
	input.Focus()
	m := newModel("New feature", nil, false)
	m.editing, m.input = true, input
	m, command := press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if command != nil || m.validation == "" {
		t.Fatal("blank name was submitted")
	}
	m, _ = press(m, tea.KeyPressMsg{Code: 'q', Text: "  quality  "})
	if m.input.Value() != "  quality  " || m.validation != "" {
		t.Fatal("typing should update the name and clear validation")
	}
	updated, command := press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if updated.name != "quality" || command == nil {
		t.Fatal("Enter did not submit a trimmed name")
	}
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEscape}, {Code: 'c', Mod: tea.ModCtrl}} {
		updated, command := press(m, key)
		if updated.name != "" || command == nil {
			t.Fatal("cancel submitted the name or failed to quit")
		}
		if _, ok := command().(tea.QuitMsg); !ok {
			t.Fatal("cancel did not quit")
		}
	}
}

func TestStructuredRowsShowWorkstreamThenType(t *testing.T) {
	m := newModel("Workstreams", fixtureItems(), true)
	view := m.content()
	if strings.Contains(view, "istio / Compression") || !strings.Contains(view, "Compression") || !strings.Contains(view, "istio") {
		t.Fatal("picker did not use separate workstream and type labels")
	}
	m = newModel("compression / Features", []Item{{Label: "runtime", Value: workflow.Selection{Feature: &workflow.Record{Name: "runtime"}, Type: workflow.Type{Name: "istio"}}}}, true)
	if !strings.Contains(m.content(), "Features") || !strings.Contains(m.content(), "compression") || !strings.Contains(m.content(), "runtime") {
		t.Fatal("feature picker lost its parent context")
	}
}
