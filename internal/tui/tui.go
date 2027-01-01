package tui

import (
	"fmt"
	"strings"
	"unicode"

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
	title                           string
	items                           []Item
	cursor, width, height           int
	allowCreate, editing, searching bool
	input                           textinput.Model
	result                          Result
	name, validation                string
}

var (
	accent = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	muted  = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	bold   = lipgloss.NewStyle().Bold(true)
)

func newModel(title string, items []Item, allowCreate bool) model {
	input := textinput.New()
	input.Prompt = "/ "
	input.Placeholder = "Filter by name or type"
	input.CharLimit = 128
	input.SetWidth(56)
	return model{title: title, items: items, allowCreate: allowCreate, input: input, width: 80, height: 24}
}

func (m model) Init() tea.Cmd {
	if m.editing || m.searching {
		return textinput.Blink
	}
	return nil
}

func (m model) matching() []int {
	query := ""
	if !m.editing {
		query = strings.ToLower(strings.TrimSpace(m.input.Value()))
	}
	matches := make([]int, 0, len(m.items))
	for i, item := range m.items {
		primary, detail := itemText(item)
		if strings.Contains(strings.ToLower(primary+" "+detail+" "+item.Label), query) {
			matches = append(matches, i)
		}
	}
	return matches
}

func (m model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := message.(tea.WindowSizeMsg); ok {
		m.width, m.height = size.Width, size.Height
		m.input.SetWidth(max(1, m.innerWidth()-3))
		m.input.SetCursor(m.input.Position())
		return m, nil
	}
	if key, ok := message.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "ctrl+c":
			m.name, m.result = "", Result{}
			return m, tea.Quit
		case "esc":
			if m.searching {
				m.searching, m.cursor = false, 0
				m.input.SetValue("")
				m.input.Blur()
				return m, nil
			}
			m.name, m.result = "", Result{}
			return m, tea.Quit
		case "enter":
			if m.editing {
				m.name = strings.TrimSpace(m.input.Value())
				if m.name == "" {
					m.validation = "Enter a name to continue."
					return m, nil
				}
				return m, tea.Quit
			}
			matches := m.matching()
			if len(matches) > 0 {
				selected := m.items[matches[min(m.cursor, len(matches)-1)]].Value
				m.result.Selected = &selected
				return m, tea.Quit
			}
			return m, nil
		}
		if !m.editing {
			matches := m.matching()
			switch key.String() {
			case "down", "ctrl+j":
				m.cursor = min(m.cursor+1, max(0, len(matches)-1))
				return m, nil
			case "up", "ctrl+k":
				m.cursor = max(0, m.cursor-1)
				return m, nil
			case "home":
				m.cursor = 0
				return m, nil
			case "end":
				m.cursor = max(0, len(matches)-1)
				return m, nil
			case "pgdown":
				m.cursor = min(m.cursor+m.visibleRows(), max(0, len(matches)-1))
				return m, nil
			case "pgup":
				m.cursor = max(0, m.cursor-m.visibleRows())
				return m, nil
			case "ctrl+n":
				if m.allowCreate {
					m.result.Create = true
					return m, tea.Quit
				}
			}
			if !m.searching {
				switch key.String() {
				case "q":
					return m, tea.Quit
				case "j":
					m.cursor = min(m.cursor+1, max(0, len(matches)-1))
				case "k":
					m.cursor = max(0, m.cursor-1)
				case "/":
					m.searching = true
					return m, m.input.Focus()
				case "a":
					if m.allowCreate {
						m.result.Create = true
						return m, tea.Quit
					}
				}
				return m, nil
			}
		}
	}
	if m.editing || m.searching {
		before := m.input.Value()
		var command tea.Cmd
		m.input, command = m.input.Update(message)
		if m.input.Value() != before {
			m.cursor, m.validation = 0, ""
		}
		return m, command
	}
	return m, nil
}

func (m model) View() tea.View {
	view := tea.NewView(m.content())
	view.AltScreen = true
	return view
}

func (m model) compact() bool { return m.width < 44 || m.height < 16 }

func (m model) innerWidth() int {
	if m.compact() {
		return max(1, m.width)
	}
	return min(76, m.width-2) - 6
}

func (m model) visibleRows() int {
	if m.compact() {
		return max(1, m.height-3)
	}
	return max(1, m.height-13)
}

func (m model) content() string {
	width := m.innerWidth()
	title, context := pickerTitle(m.title)
	var lines []string
	if m.editing {
		lines = append(lines, bold.Render(truncate(title, width)))
		if !m.compact() {
			lines = append(lines, muted.Render(truncate("Choose a name. You can rename it later.", width)), "")
		}
		lines = append(lines, m.input.View())
		if m.validation != "" {
			lines = append(lines, accent.Render(truncate(m.validation, width)))
		}
		if !m.compact() {
			lines = append(lines, "")
		}
		lines = append(lines, muted.Render(truncate("enter confirm · esc cancel", width)))
	} else {
		matches := m.matching()
		count := fmt.Sprintf("%d", len(matches))
		if m.input.Value() != "" {
			count = fmt.Sprintf("%d / %d", len(matches), len(m.items))
		}
		if len(matches) > m.visibleRows() {
			count = fmt.Sprintf("%d of %d", m.cursor+1, len(matches))
		}
		lines = append(lines, header(title, count, width))
		if !m.compact() {
			if context == "" {
				context = "Choose a " + singular(title) + " to open."
			}
			lines = append(lines, muted.Render(truncate(context, width)), "")
		}
		if m.searching {
			lines = append(lines, m.input.View())
		} else {
			lines = append(lines, muted.Render(truncate("/  Filter by name or type", width)))
		}
		if !m.compact() {
			lines = append(lines, "")
		}
		start := max(0, m.cursor-m.visibleRows()+1)
		end := min(len(matches), start+m.visibleRows())
		for i := start; i < end; i++ {
			primary, detail := itemText(m.items[matches[i]])
			lines = append(lines, itemRow(primary, detail, i == m.cursor, width))
		}
		if len(matches) == 0 {
			empty := "No " + singular(title) + "s yet."
			if m.input.Value() != "" {
				empty = "No matches. Try another search."
			}
			lines = append(lines, muted.Render(truncate(empty, width)))
		}
		if !m.compact() {
			lines = append(lines, "", muted.Render(truncate("↑↓ / j k move · enter open · / filter", width)))
			actions := "esc close"
			if m.searching {
				actions = "esc clear filter · ctrl+c close"
			}
			if m.allowCreate {
				actions = "a / ctrl+n new " + singular(title) + " · " + actions
				if m.searching {
					actions = "ctrl+n new " + singular(title) + " · " + "esc clear · ctrl+c close"
				}
			}
			lines = append(lines, muted.Render(truncate(actions, width)))
		} else {
			help := "↑↓ move · enter open · esc close"
			if m.allowCreate {
				help = "↑↓ · enter open · ctrl+n new · esc"
			}
			lines = append(lines, muted.Render(truncate(help, width)))
		}
	}
	body := strings.Join(lines, "\n")
	if m.compact() {
		return fitHeight(body, m.height)
	}
	frame := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(1, 2)
	panel := frame.Width(width + frame.GetHorizontalFrameSize()).Render(body)
	return "\n" + lipgloss.PlaceHorizontal(m.width, lipgloss.Center, panel)
}

func itemText(item Item) (string, string) {
	selection := item.Value
	if selection.Feature != nil {
		name := selection.Feature.Name
		if name == "" {
			name = item.Label
		}
		return name, selection.Type.Name
	}
	if selection.Workstream != nil {
		name := selection.Workstream.Name
		if name == "" {
			name = item.Label
		}
		return name, selection.Type.Name
	}
	if selection.Type.Name != "" {
		return selection.Type.Name, ""
	}
	return item.Label, ""
}

func itemRow(primary, detail string, selected bool, width int) string {
	prefix := "  "
	if selected {
		prefix = accent.Bold(true).Render("› ")
	}
	available := max(0, width-2)
	detail = truncate(detail, max(0, available/3))
	gap := 0
	if detail != "" && available >= 20 {
		gap = 3
	} else {
		detail = ""
	}
	primary = truncate(primary, available-lipgloss.Width(detail)-gap)
	if selected {
		primary = bold.Render(primary)
	}
	padding := max(0, available-lipgloss.Width(primary)-lipgloss.Width(detail))
	return prefix + primary + strings.Repeat(" ", padding) + muted.Render(detail)
}

func header(title, count string, width int) string {
	if width < 12 {
		return bold.Render(truncate(title, width))
	}
	title = truncate(title, max(1, width-lipgloss.Width(count)-2))
	return bold.Render(title) + strings.Repeat(" ", max(1, width-lipgloss.Width(title)-lipgloss.Width(count))) + muted.Render(count)
}

func pickerTitle(title string) (string, string) {
	if context, ok := strings.CutSuffix(title, " / Features"); ok {
		return "Features", context
	}
	return title, ""
}

func singular(title string) string {
	switch title {
	case "Features":
		return "feature"
	case "Choose type":
		return "type"
	default:
		return "workstream"
	}
}

func truncate(text string, width int) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(text) <= width {
		return text
	}
	var out strings.Builder
	for _, r := range text {
		if lipgloss.Width(out.String()+string(r)) > width-1 {
			break
		}
		out.WriteRune(r)
	}
	return out.String() + "…"
}

func fitHeight(content string, height int) string {
	lines := strings.Split(content, "\n")
	return strings.Join(lines[:min(len(lines), max(0, height))], "\n")
}

func Pick(title string, items []Item, allowCreate bool) (Result, error) {
	result, err := tea.NewProgram(newModel(title, items, allowCreate)).Run()
	if err != nil {
		return Result{}, err
	}
	return result.(model).result, nil
}

func Name(title string) (string, error) {
	m := newModel(title, nil, false)
	m.editing = true
	m.input.Prompt = "› "
	m.input.Placeholder = "Name"
	m.input.Focus()
	result, err := tea.NewProgram(m).Run()
	if err != nil {
		return "", err
	}
	return result.(model).name, nil
}
