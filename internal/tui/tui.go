package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/liamawhite/workstreams/pkg/workflow"
)

type Item struct {
	Label string
	Value workflow.Selection
}
type Result struct {
	Selected *workflow.Selection
	Create   bool
}

type model struct {
	title                string
	items                []Item
	cursor, height       int
	allowCreate, editing bool
	input                textinput.Model
	result               Result
	name                 string
}

func (m model) Init() tea.Cmd {
	if m.editing {
		return textinput.Blink
	}
	return nil
}
func (m model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := message.(tea.WindowSizeMsg); ok {
		m.height = size.Height
		return m, nil
	}
	key, ok := message.(tea.KeyPressMsg)
	if ok {
		switch key.String() {
		case "ctrl+c", "esc":
			return m, tea.Quit
		case "enter":
			if m.editing {
				m.name = strings.TrimSpace(m.input.Value())
			} else if len(m.items) > 0 {
				selected := m.items[m.cursor].Value
				m.result.Selected = &selected
			}
			return m, tea.Quit
		}
		if !m.editing {
			switch key.String() {
			case "q":
				return m, tea.Quit
			case "j", "down":
				if m.cursor+1 < len(m.items) {
					m.cursor++
				}
			case "k", "up":
				if m.cursor > 0 {
					m.cursor--
				}
			case "a":
				if m.allowCreate {
					m.result.Create = true
					return m, tea.Quit
				}
			}
			return m, nil
		}
	}
	if m.editing {
		var command tea.Cmd
		m.input, command = m.input.Update(message)
		return m, command
	}
	return m, nil
}

func (m model) View() tea.View {
	view := tea.NewView(m.content())
	view.AltScreen = true
	return view
}

func (m model) content() string {
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205")).Render(m.title)
	if m.editing {
		return title + "\n\n" + m.input.View() + "\n\nenter confirm · esc cancel\n"
	}
	var body strings.Builder
	body.WriteString(title + "\n\n")
	visible := m.height - 6
	if visible < 1 {
		visible = 12
	}
	start := 0
	if m.cursor >= visible {
		start = m.cursor - visible + 1
	}
	end := min(len(m.items), start+visible)
	for index := start; index < end; index++ {
		prefix := "  "
		if index == m.cursor {
			prefix = "> "
		}
		fmt.Fprintf(&body, "%s%s\n", prefix, m.items[index].Label)
	}
	if len(m.items) == 0 {
		body.WriteString("No items yet.\n")
	}
	body.WriteString("\nj/k navigate · enter select · esc cancel")
	if m.allowCreate {
		body.WriteString(" · a create")
	}
	body.WriteString("\n")
	return body.String()
}

func Pick(title string, items []Item, allowCreate bool) (Result, error) {
	result, err := tea.NewProgram(model{title: title, items: items, allowCreate: allowCreate}).Run()
	if err != nil {
		return Result{}, err
	}
	return result.(model).result, nil
}

func Name(title string) (string, error) {
	input := textinput.New()
	input.Focus()
	input.CharLimit = 128
	input.SetWidth(60)
	result, err := tea.NewProgram(model{title: title, editing: true, input: input}).Run()
	if err != nil {
		return "", err
	}
	return result.(model).name, nil
}
