package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var accent = lipgloss.NewStyle().Foreground(lipgloss.Color("80")).Bold(true)
var muted = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
var green = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
var red = lipgloss.NewStyle().Foreground(lipgloss.Color("210"))
var highlight = lipgloss.NewStyle().Reverse(true)

type result struct {
	rows            []entry
	body, notice    string
	detail, refresh bool
	err             error
}
type model struct {
	ctx                                            context.Context
	b                                              backend
	q                                              query
	sample                                         bool
	width, height, pos, offset                     int
	rows                                           []entry
	filter, mode, notice, body, title, description string
	focus                                          entry
	busy, ignore                                   bool
	input                                          textinput.Model
	marks                                          map[string]bool
}

func dashboard(ctx context.Context, b backend, q query, sample bool) error {
	m := &model{ctx: ctx, b: b, q: q, sample: sample, width: 80, height: 24, input: textinput.New(), marks: map[string]bool{}}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	return err
}
func (m *model) Init() tea.Cmd { return m.load() }
func (m *model) load() tea.Cmd {
	m.busy = true
	m.marks = map[string]bool{}
	m.rows = nil
	q := m.q
	return func() tea.Msg { rows, e := m.b.List(m.ctx, q); return result{rows: rows, err: e} }
}
func (m *model) inspect(f entry) tea.Cmd {
	m.busy = true
	m.mode = "detail"
	m.title = f.Label
	m.focus = f
	m.offset = 0
	m.body = ""
	page, ignore := m.q.Page, m.ignore
	return func() tea.Msg {
		body, e := m.b.Detail(m.ctx, page, f, ignore)
		return result{detail: true, body: body, err: e}
	}
}
func (m *model) visible() []entry {
	if m.filter == "" {
		return m.rows
	}
	var out []entry
	needle := strings.ToLower(m.filter)
	for _, f := range m.rows {
		if strings.Contains(strings.ToLower(strings.Join([]string{f.ID, f.Kind, f.Label, f.Group, f.Note}, " ")), needle) {
			out = append(out, f)
		}
	}
	return out
}
func (m *model) ask(mode, value string) tea.Cmd {
	m.mode = mode
	m.input.SetValue(value)
	m.input.CursorEnd()
	m.input.Width = max(5, m.width-6)
	m.input.Prompt = "› "
	return m.input.Focus()
}
func (m *model) page(q query) tea.Cmd {
	m.q = q
	m.pos = 0
	m.filter = ""
	m.mode = ""
	m.notice = ""
	return m.load()
}
func (m *model) step(key string) int {
	switch key {
	case "j", "down", "n":
		return 1
	case "k", "up", "p":
		return -1
	case "ctrl+f", "pgdown":
		return m.room()
	case "ctrl+b", "pgup":
		return -m.room()
	}
	return 0
}
func (m *model) room() int { return max(1, m.height-8) }
func (m *model) detailLines() []string {
	text := strings.ReplaceAll(safe(m.body), "\t", "    ")
	if text == "" {
		text = "No differences."
	}
	return strings.Split(ansi.Hardwrap(strings.TrimRight(text, "\n"), max(1, m.width-4), true), "\n")
}
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		return m, nil
	case result:
		m.busy = false
		if v.err != nil {
			m.notice = line(v.err.Error())
			if v.detail {
				m.mode = ""
			}
			return m, nil
		}
		if v.detail {
			m.body = v.body
			return m, nil
		}
		if v.refresh {
			m.notice = line(v.notice)
			return m, m.load()
		}
		m.rows = v.rows
		m.pos = min(m.pos, max(0, len(m.visible())-1))
		return m, nil
	case tea.KeyMsg:
		key := v.String()
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.busy {
			if key == "q" {
				return m, tea.Quit
			}
			return m, nil
		}
		switch m.mode {
		case "detail", "help":
			if key == "esc" || key == "q" || key == "?" && m.mode == "help" {
				m.mode = ""
				return m, nil
			}
			if m.mode == "detail" {
				if key == "w" {
					m.ignore = !m.ignore
					return m, m.inspect(m.focus)
				}
				m.offset = max(0, min(max(0, len(m.detailLines())-m.room()), m.offset+m.step(key)))
			}
			return m, nil
		case "filter":
			if key == "esc" || key == "enter" {
				m.mode = ""
				if key == "esc" {
					m.filter = ""
				}
				return m, nil
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.filter = m.input.Value()
			m.pos = 0
			return m, cmd
		}
		if m.mode != "" {
			return m, m.promptKey(v)
		}
		rows := m.visible()
		var f entry
		if m.pos < len(rows) {
			f = rows[m.pos]
		}
		if delta := m.step(key); delta != 0 {
			m.pos = max(0, min(len(rows)-1, m.pos+delta))
			return m, nil
		}
		switch key {
		case "q":
			return m, tea.Quit
		case "esc":
			if m.filter != "" {
				m.filter = ""
				m.pos = 0
			} else if m.q.Change != "" {
				return m, m.page(query{Page: pending, Limit: m.q.Limit})
			}
		case "tab", "shift+tab", "1", "2", "3", "4", "5":
			page := int(m.q.Page)
			switch key {
			case "tab":
				page++
			case "shift+tab":
				page--
			default:
				page = int(key[0] - '1')
			}
			return m, m.page(query{Page: section((page + 5) % 5), Limit: m.q.Limit})
		case "/":
			return m, m.ask("filter", m.filter)
		case "?":
			m.mode = "help"
		case "r":
			m.notice = ""
			return m, m.load()
		case "enter":
			if f.ID == "" {
				return m, nil
			}
			switch m.q.Page {
			case pending:
				return m, m.page(query{Page: opened, Change: f.ID, Limit: m.q.Limit})
			case workspaces:
				m.focus = f
				return m, m.ask("switch", "")
			default:
				return m, m.inspect(f)
			}
		default:
			return m, m.actionKey(key, f)
		}
	}
	return m, nil
}
func (m *model) hints() string {
	switch m.mode {
	case "detail":
		return "↑↓ scroll  •  PgUp/PgDn page  •  w whitespace  •  Esc back"
	case "help":
		return "Esc back"
	case "filter":
		return "Type to filter  •  Enter keep  •  Esc clear"
	}
	if m.mode != "" {
		return "Enter accept  •  Esc cancel"
	}
	switch m.q.Page {
	case opened:
		return "Enter diff  •  Space mark  •  c new  •  m move  •  x revert  •  ? keys"
	case local:
		return "Enter preview  •  Space mark  •  o reconcile  •  ? keys"
	case pending:
		return "Enter review  •  c new  •  ? keys"
	case history:
		return "Enter inspect  •  / filter  •  ? keys"
	default:
		return "Enter switch client  •  / filter  •  ? keys"
	}
}
func (m *model) View() string {
	width := max(1, m.width-2)
	clip := func(s string) string { return ansi.Truncate(s, width, "…") }
	mode := "LIVE"
	if m.sample {
		mode = "DEMO"
	}
	lines := []string{clip(accent.Render("p5") + "  /  Perforce     " + muted.Render(mode))}
	var tabs []string
	for i, name := range sections {
		label := fmt.Sprintf("%d %s", i+1, name)
		if section(i) == m.q.Page {
			label = accent.Render(label)
		}
		tabs = append(tabs, label)
	}
	lines = append(lines, clip(strings.Join(tabs, "   ")))
	rows := m.visible()
	head := sections[m.q.Page]
	if m.q.Change != "" {
		head = "Pending / CL " + m.q.Change + "   ·   s submit"
	}
	if m.filter != "" {
		head += "   /" + line(m.filter)
	}
	head += fmt.Sprintf("   ·   %d", len(rows))
	if len(m.marks) > 0 {
		head += fmt.Sprintf("   ·   %d marked", len(m.marks))
	}
	var content []string
	switch {
	case m.busy:
		content = []string{"Working…"}
	case m.mode == "help":
		head = "Keyboard shortcuts"
		content = strings.Split("Tab / Shift+Tab   Next / previous view\n1–5               Jump to a view\nj/k or arrows     Move or scroll\nPgDn / PgUp       Move one page\n/                 Filter this list\nr                 Refresh\nSpace / a         Mark one / all visible files\nEnter             Inspect or open highlighted item\nc / m / x         New changelist / move / revert\no                 Open local changes in Perforce\ns                 Submit entire reviewed changelist\nw                 Toggle whitespace in a diff\nEsc / q           Back / quit", "\n")
	case m.mode == "detail":
		head = line(m.title)
		if m.ignore {
			head += "   ·   ignoring whitespace"
		}
		all := m.detailLines()
		start := min(m.offset, max(0, len(all)-m.room()))
		for _, s := range all[start:min(len(all), start+m.room())] {
			switch {
			case strings.HasPrefix(s, "+"):
				s = green.Render(s)
			case strings.HasPrefix(s, "-"):
				s = red.Render(s)
			case strings.HasPrefix(s, "@@"):
				s = accent.Render(s)
			}
			content = append(content, s)
		}
	case m.mode != "" && m.mode != "filter":
		head = m.question()
		content = []string{m.input.View()}
	default:
		start := max(0, m.pos-m.room()+1)
		for i := start; i < min(len(rows), start+m.room()); i++ {
			f := rows[i]
			marker := " "
			if m.marks[f.ID] {
				marker = "✓"
			}
			s := fmt.Sprintf("%s %-9s  %s", marker, line(f.Kind), line(f.Label))
			if f.Group != "" {
				s += "   " + line(f.Group)
			}
			if f.Note != "" {
				s += "   " + line(f.Note)
			}
			s = clip(s)
			if i == m.pos {
				s = highlight.Render(s)
			}
			content = append(content, s)
		}
		if len(rows) == 0 {
			content = []string{"No items in this view."}
		}
	}
	lines = append(lines, "", clip(head))
	for _, s := range content {
		lines = append(lines, clip(s))
	}
	for len(lines) < m.height-3 {
		lines = append(lines, "")
	}
	if m.mode == "filter" {
		lines = append(lines, clip(m.input.View()))
	} else {
		lines = append(lines, clip(m.notice))
	}
	lines = append(lines, clip(muted.Render(m.hints())))
	return strings.Join(lines[:min(len(lines), max(1, m.height))], "\n")
}
