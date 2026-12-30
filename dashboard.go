package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type result struct {
	rows                       []entry
	workspace, path            string
	body, notice               string
	detail, refresh, submitted bool
	err                        error
	q                          query
	loadID                     int
	opID                       int
}

type cached struct {
	rows            []entry
	workspace, path string
}

type tickMsg struct{ id int }

type model struct {
	ctx                                            context.Context
	b                                              backend
	q                                              query
	workspace, path                                string
	sample                                         bool
	width, height, pos, offset                     int
	rows                                           []entry
	filter, mode, notice, body, title, description string
	focus                                          entry
	rendered                                       []string
	failed, noticeError                            bool
	choices                                        []entry
	choice                                         int
	side                                           bool
	busy, ignore                                   bool
	loading                                        bool
	loadID                                         int
	loadStart                                      time.Time
	loadQuery                                      query
	loadCancel                                     context.CancelFunc
	opCancel                                       context.CancelFunc
	opID                                           int
	cache                                          map[query]cached
	input                                          textinput.Model
	marks                                          map[string]bool
}

func dashboard(ctx context.Context, b backend, q query, sample bool) error {
	m := &model{ctx: ctx, b: b, q: q, sample: sample, width: 80, height: 24, input: textinput.New(), marks: map[string]bool{}, cache: map[query]cached{}}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	return err
}
func (m *model) Init() tea.Cmd { return m.startLoad() }
func (m *model) load() tea.Cmd {
	if m.loadCancel != nil {
		m.loadCancel()
		m.loadCancel = nil
	}
	if m.cache == nil {
		m.cache = map[query]cached{}
	}
	m.loading = true
	m.failed = false
	m.marks = map[string]bool{}
	m.loadID++
	id := m.loadID
	q := m.q
	m.loadQuery = q
	m.loadStart = time.Now()
	ctx, cancel := context.WithCancel(m.ctx)
	m.loadCancel = cancel
	return func() tea.Msg {
		rows, e := m.b.List(ctx, q)
		if ctx.Err() != nil {
			return result{q: q, loadID: id, err: ctx.Err()}
		}
		return result{rows: rows, workspace: m.b.Workspace(), path: scopeLabel(m.b), err: e, q: q, loadID: id}
	}
}

func (m *model) startLoad() tea.Cmd {
	fetch := m.load()
	id := m.loadID
	return tea.Batch(fetch, m.tickCmd(id))
}

func (m *model) tickCmd(id int) tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{id} })
}

func (m *model) cancelLoad(notice string) {
	if m.loadCancel != nil {
		m.loadCancel()
		m.loadCancel = nil
	}
	m.loading = false
	if notice != "" {
		m.noticeError = false
		m.notice = notice
	}
}

func (m *model) progressLine() string {
	elapsed := int(time.Since(m.loadStart).Seconds())
	scope := m.path
	if scope == "" {
		scope = "current folder"
	}
	if m.loadQuery.Page == local {
		return fmt.Sprintf("Scanning for local changes under %s… (%ds) · Esc to cancel", line(scope), elapsed)
	}
	return fmt.Sprintf("Loading %s… (%ds) · Esc to cancel", sections[m.loadQuery.Page], elapsed)
}

// scopeLabel is optional so small test backends only need the core interface.
type scoped interface{ Scope() string }

func scopeLabel(b backend) string {
	if s, ok := b.(scoped); ok {
		return s.Scope()
	}
	return ""
}

// startOp begins a cancellable detail/filelog load. The context lets Esc
// abandon a slow or hung backend call instead of trapping the user on
// "Working…" (only q/Ctrl+C escaped before); opID tags the result so a late
// reply from a cancelled or superseded load is dropped rather than
// reopening the detail view.
func (m *model) startOp() (context.Context, int) {
	if m.opCancel != nil {
		m.opCancel()
	}
	parent := m.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m.opCancel = cancel
	m.opID++
	return ctx, m.opID
}

func (m *model) cancelOp(notice string) {
	if m.opCancel != nil {
		m.opCancel()
		m.opCancel = nil
	}
	m.opID++
	m.busy = false
	m.mode = ""
	if notice != "" {
		m.noticeError = false
		m.notice = notice
	}
}

func (m *model) finishOp(id int) {
	if id != 0 && id == m.opID && m.opCancel != nil {
		m.opCancel()
		m.opCancel = nil
	}
}

func (m *model) inspect(f entry) tea.Cmd {
	m.cancelLoad("")
	ctx, id := m.startOp()
	m.busy = true
	m.mode = "detail"
	m.title = f.Label
	m.focus = f
	m.offset = 0
	m.body = ""
	page, ignore := m.q.Page, m.ignore
	return func() tea.Msg {
		body, e := m.b.Detail(ctx, page, f, ignore)
		return result{detail: true, body: body, err: e, opID: id}
	}
}
func (m *model) visible() []entry {
	if m.filter == "" {
		return m.rows
	}
	var out []entry
	needle := strings.ToLower(m.filter)
	for _, f := range m.rows {
		if strings.Contains(strings.ToLower(strings.Join([]string{f.ID, f.Kind, f.Label, f.Group, displayNote(f)}, " ")), needle) {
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
	m.input.PromptStyle = accent
	return m.input.Focus()
}
func (m *model) page(q query) tea.Cmd {
	m.q = q
	m.pos = 0
	m.filter = ""
	m.mode = ""
	m.notice = ""
	m.noticeError = false
	if c, ok := m.cache[q]; ok {
		m.rows = c.rows
		m.workspace = c.workspace
		m.path = c.path
		m.pos = min(m.pos, max(0, len(m.visible())-1))
	} else {
		m.rows = nil
	}
	return m.startLoad()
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
func (m *model) formatDetail() []string {
	text := strings.ReplaceAll(safe(m.body), "\t", "    ")
	if text == "" {
		text = "No differences."
	}
	if m.side && m.mode == "detail" {
		return splitDiff(text, max(1, m.width-3))
	}
	return strings.Split(ansi.Hardwrap(strings.TrimRight(text, "\n"), max(1, m.width-4), true), "\n")
}
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		if m.mode == "detail" || m.mode == "filelog" {
			m.rendered = m.formatDetail()
		}
		return m, nil
	case destinations:
		m.busy = false
		if v.err != nil {
			m.setError(v.err.Error())
			return m, nil
		}
		m.choices = v.rows
		m.choice = 0
		m.mode = "picker"
		return m, nil
	case tickMsg:
		if m.loading && v.id == m.loadID {
			return m, m.tickCmd(v.id)
		}
		return m, nil
	case result:
		if v.detail && v.opID != 0 && v.opID != m.opID {
			// Cancelled or superseded load: drop it without touching
			// the current view (a newer load may still be running).
			return m, nil
		}
		m.finishOp(v.opID)
		if v.detail || v.refresh {
			m.busy = false
			if v.err != nil {
				m.setError(v.err.Error())
				m.failed = !v.detail && !v.refresh
				if v.refresh {
					return m, m.startLoad()
				}
				if v.detail {
					m.mode = ""
				}
				return m, nil
			}
			if v.detail {
				m.body = v.body
				m.rendered = m.formatDetail()
				return m, nil
			}
			if v.refresh {
				if v.submitted {
					m.q.Page = pending
					m.q.Change = ""
					m.pos = 0
					m.filter = ""
					m.rows = nil
				}
				m.noticeError = false
				m.notice = line(v.notice)
				m.cache = map[query]cached{}
				return m, m.startLoad()
			}
		}
		if !m.loading || v.loadID != m.loadID {
			return m, nil
		}
		if v.err != nil {
			if errors.Is(v.err, context.Canceled) || errors.Is(v.err, context.DeadlineExceeded) {
				return m, nil
			}
			m.loading = false
			m.loadCancel = nil
			m.setError(v.err.Error())
			m.failed = len(m.rows) == 0
			return m, nil
		}
		m.loading = false
		m.loadCancel = nil
		m.workspace = v.workspace
		m.path = v.path
		m.rows = v.rows
		m.pos = min(m.pos, max(0, len(m.visible())-1))
		if m.cache == nil {
			m.cache = map[query]cached{}
		}
		m.cache[v.q] = cached{rows: v.rows, workspace: v.workspace, path: v.path}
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
			if key == "esc" && m.opCancel != nil {
				notice := "Preview cancelled – press Enter to retry"
				if m.mode == "filelog" {
					notice = "History cancelled – press l to retry"
				}
				m.cancelOp(notice)
				return m, nil
			}
			return m, nil
		}
		switch m.mode {
		case "picker":
			switch key {
			case "esc", "q":
				m.mode = ""
			case "enter":
				if len(m.choices) > 0 {
					return m, m.apply(action{Verb: "move", Value: m.choices[m.choice].ID, Files: m.targets()})
				}
			default:
				m.choice = max(0, min(len(m.choices)-1, m.choice+m.step(key)))
			}
			return m, nil
		case "detail", "filelog", "help":
			if key == "esc" || key == "q" || key == "?" && m.mode == "help" {
				m.mode = ""
				return m, nil
			}
			if m.mode != "help" {
				if key == "b" && m.mode == "detail" {
					m.side = !m.side
					m.rendered = m.formatDetail()
					m.offset = 0
					return m, nil
				}
				if key == "w" && m.mode == "detail" {
					m.ignore = !m.ignore
					return m, m.inspect(m.focus)
				}
				m.offset = max(0, min(max(0, len(m.rendered)-m.room()), m.offset+m.step(key)))
			} else {
				m.offset = max(0, min(max(0, len(helpLines)-m.room()), m.offset+m.step(key)))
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
		if m.loading && key == "esc" {
			wasEmpty := len(m.rows) == 0
			m.cancelLoad("Scan cancelled – press r to retry")
			if wasEmpty {
				m.failed = true
			}
			return m, nil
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
			m.offset = 0
		case "r":
			m.notice = ""
			m.noticeError = false
			return m, m.startLoad()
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
	if m.input.Focused() && m.mode != "" && !m.busy && (m.mode == "filter" || m.question() != "") {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		if m.mode == "filter" {
			m.filter = m.input.Value()
			m.pos = 0
		}
		return m, cmd
	}
	return m, nil
}
func (m *model) hints() string {
	if m.busy && m.opCancel != nil {
		return "Loading…  •  Esc cancel  •  q quit"
	}
	switch m.mode {
	case "filelog":
		return "↑↓ scroll  •  PgUp/PgDn page  •  Esc back"
	case "picker":
		return "↑↓ choose changelist  •  Enter move  •  Esc cancel"
	case "detail":
		return "↑↓ scroll  •  PgUp/PgDn page  •  w whitespace  •  b layout  •  Esc back"
	case "help":
		return "Esc back"
	case "filter":
		return "Type to filter  •  Enter keep  •  Esc clear"
	}
	if m.mode != "" {
		return "Enter accept  •  Esc cancel"
	}
	if m.q.Change != "" {
		return "Enter diff  •  Space mark  •  m move  •  x revert  •  s submit  •  ? keys"
	}
	switch m.q.Page {
	case opened:
		return "Enter diff  •  Space mark  •  c new  •  m move  •  x revert  •  ? keys"
	case local:
		return "Enter preview  •  Space mark  •  o reconcile  •  ? keys"
	case pending:
		return "Enter review, then s submit  •  c new  •  e description  •  ? keys"
	case history:
		return "Enter inspect  •  / filter  •  ? keys"
	default:
		return "Enter switch client  •  / filter  •  ? keys"
	}
}
func (m *model) View() string {
	width := max(1, m.width-2)
	clip := func(s string) string { return ansi.Truncate(s, width, "…") }
	mode := green.Bold(true).Render("LIVE")
	if m.sample {
		mode = violet.Bold(true).Render("DEMO")
	}
	lines := []string{clip(highlight.Render(" p5 ") + "  Perforce    " + accent.Render(line(m.workspace)) + "  " + mode)}
	if m.path != "" {
		lines[0] = clip(highlight.Render(" p5 ") + "  Perforce    " + accent.Render(line(m.workspace)) + "  " + mode + "  ·  " + accent.Render(line(m.path)))
	}
	var tabs []string
	for i, name := range sections {
		label := fmt.Sprintf(" %d %s ", i+1, name)
		style := sectionStyles[i]
		if section(i) == m.q.Page {
			style = style.Bold(true).Reverse(true)
		}
		tabs = append(tabs, style.Render(label))
	}
	lines = append(lines, clip(strings.Join(tabs, " ")))
	rows := m.visible()
	headingStyle := sectionStyles[m.q.Page].Bold(true)
	head := sections[m.q.Page]
	if m.q.Change != "" {
		head = "Pending / CL " + m.q.Change + "   ·   s submit"
	}
	if m.filter != "" {
		head += "   /" + line(m.filter)
	}
	head += fmt.Sprintf("   ·   %d", len(rows))
	if m.q.Page == opened {
		if n := countUnchanged(rows); n > 0 {
			head += fmt.Sprintf("   ·   %d unchanged", n)
		}
	}
	if len(m.marks) > 0 {
		head += fmt.Sprintf("   ·   %d marked", len(m.marks))
	}
	if m.loading {
		head += "   ·   refreshing…"
	}
	var content []string
	switch {
	case m.busy:
		if m.opCancel != nil {
			content = []string{amber.Render("Working…  ·  Esc to cancel")}
		} else {
			content = []string{amber.Render("Working…")}
		}
	case m.mode == "picker":
		head = fmt.Sprintf("Move %d file(s) to changelist", len(m.targets()))
		start := max(0, m.choice-m.room()+1)
		for i := start; i < min(len(m.choices), start+m.room()); i++ {
			label := line(m.choices[i].Label)
			if i == m.choice {
				label = highlight.Render(" " + label + " ")
			}
			content = append(content, violet.Render(m.choices[i].ID)+"    "+label)
		}
	case m.failed && m.mode == "":
		headingStyle = red.Bold(true)
		head = "Could not load " + sections[m.q.Page]
		content = strings.Split(ansi.Hardwrap(m.notice, width, true), "\n")
		content = content[:min(m.room(), len(content))]
	case m.mode == "help":
		head = "Keyboard shortcuts"
		start := min(m.offset, max(0, len(helpLines)-m.room()))
		for _, item := range helpLines[start:min(len(helpLines), start+m.room())] {
			key, desc, _ := strings.Cut(item, "  ")
			content = append(content, accent.Render(key)+"  "+desc)
		}
	case m.mode == "detail" || m.mode == "filelog":
		head = line(m.title)
		if m.ignore && m.mode == "detail" {
			head += "   ·   ignoring whitespace"
		}
		all := m.rendered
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
		headingStyle = amber.Bold(true)
		if m.mode == "revert" {
			headingStyle = red.Bold(true)
		}
		content = []string{m.input.View()}
		switch m.mode {
		case "revert", "reconcile", "new", "submit":
			ids := m.targets()
			if m.mode == "submit" {
				ids = nil
				for _, f := range m.rows {
					ids = append(ids, f.ID)
				}
			}
			if m.q.Page == opened || m.q.Page == local {
				limit := max(0, m.room()-2)
				for _, id := range ids[:min(limit, len(ids))] {
					content = append(content, "  "+line(id))
				}
				if len(ids) > limit {
					content = append(content, fmt.Sprintf("  … and %d more", len(ids)-limit))
				}
			}
		}
	default:
		if m.loading && len(rows) == 0 && m.filter == "" {
			content = []string{amber.Render(m.progressLine()), "Gathering results… tabs still work."}
			break
		}
		start := max(0, m.pos-m.room()+1)
		for i := start; i < min(len(rows), start+m.room()); i++ {
			f := rows[i]
			content = append(content, renderEntry(f, i == m.pos, m.marks[f.ID]))
		}
		if len(rows) == 0 {
			empty := "No items in this view."
			if m.filter != "" {
				empty = "No matches. Press Esc to clear the filter."
			} else if m.q.Page == opened {
				empty = "No opened files. Press 2 to check for local changes."
			} else if m.q.Page == local {
				empty = "No unopened changes to reconcile."
			}
			content = []string{empty}
		}
	}
	lines = append(lines, "", clip(headingStyle.Render(head)))
	for _, s := range content {
		lines = append(lines, clip(s))
	}
	for len(lines) < m.height-3 {
		lines = append(lines, "")
	}
	if m.mode == "filter" {
		lines = append(lines, clip(m.input.View()))
	} else {
		if m.loading {
			lines = append(lines, clip(amber.Render(m.progressLine())))
		} else if m.failed && m.mode == "" {
			lines = append(lines, "r retry   ·   5 workspaces   ·   q quit")
		} else {
			style := green
			if m.noticeError {
				style = red
			}
			lines = append(lines, clip(style.Render(m.notice)))
		}
	}
	lines = append(lines, clip(renderHints(m.hints())))
	return strings.Join(lines[:min(len(lines), max(1, m.height))], "\n")
}

var helpLines = strings.Split("Tab / Shift+Tab   Next / previous view\n1–5               Jump to a view\nj/k or arrows     Move or scroll\nPgDn / PgUp       Move one page\n/                 Filter this list\nr                 Refresh\nSpace / a         Mark one / all visible files\nEnter / l         Inspect item / file history\nc / m / x         New changelist / move / revert\no                 Open local changes in Perforce\ns                 Submit entire reviewed changelist\nb / w             Split layout / ignore whitespace\nEsc / q           Back / quit", "\n")

func (m *model) setError(message string) {
	m.notice = line(message)
	m.noticeError = true
}
