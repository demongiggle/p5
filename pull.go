package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// pullRow is one scanned local change for `p5 pull`. opened records whether
// the file was already opened in Perforce at scan time (checked rows are
// discarded; unchecked rows are kept, opening unopened ones first).
type pullRow struct {
	entry
	opened bool
}

// pullDisplayGroup is the group shown for a pull row: the changelist for
// opened files, "unopened" for local-only changes.
func pullDisplayGroup(r pullRow) string {
	if r.opened {
		return r.entry.Group
	}
	return "unopened"
}

func (r pullRow) displayEntry() entry {
	e := r.entry
	e.Group = pullDisplayGroup(r)
	return e
}

func isDeleteKind(kind string) bool { return strings.Contains(kind, "delete") }

// mergePullRows tags opened and local rows and dedupes by depot ID, with the
// opened row winning. The result is sorted by label, then ID.
func mergePullRows(openedRows, localRows []entry) []pullRow {
	byID := map[string]pullRow{}
	for _, e := range localRows {
		byID[e.ID] = pullRow{entry: e}
	}
	for _, e := range openedRows {
		byID[e.ID] = pullRow{entry: e, opened: true}
	}
	rows := make([]pullRow, 0, len(byID))
	for _, r := range byID {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Label != rows[j].Label {
			return rows[i].Label < rows[j].Label
		}
		return rows[i].ID < rows[j].ID
	})
	return rows
}

// partitionPull splits rows into checked (discard) and unchecked (keep) sets,
// preserving the order of the input rows.
func partitionPull(rows []pullRow, checked map[string]bool) (discard, keep []pullRow) {
	for _, r := range rows {
		if checked[r.entry.ID] {
			discard = append(discard, r)
		} else {
			keep = append(keep, r)
		}
	}
	return discard, keep
}

// pullApplySummary is the shared success summary for live and demo applies.
func pullApplySummary(discard, keep []pullRow) string {
	var reverted, removed, alreadyOpened, newlyOpened int
	for _, r := range discard {
		if r.opened {
			reverted++
		} else {
			removed++
		}
	}
	for _, r := range keep {
		if r.opened {
			alreadyOpened++
		} else {
			newlyOpened++
		}
	}
	s := fmt.Sprintf("Discarded %d (reverted opened %d, removed unopened %d), kept %d (already opened %d, newly opened %d); synced this folder to latest",
		len(discard), reverted, removed, len(keep), alreadyOpened, newlyOpened)
	if alreadyOpened > 0 {
		s += "; kept opened files were skipped by sync and may need p4 resolve if head moved"
	}
	return s
}

// pullIDBatches splits file IDs into groups of at most 200 arguments.
func pullIDBatches(ids []string) [][]string {
	const size = 200
	var batches [][]string
	for i := 0; i < len(ids); i += size {
		batches = append(batches, ids[i:min(i+size, len(ids))])
	}
	return batches
}

type pullScanMsg struct {
	rows            []pullRow
	workspace, path string
	err             error
	loadID          int
}

type pullApplyMsg struct {
	summary string
	err     error
	opID    int
}

type pullModel struct {
	ctx       context.Context
	b         backend
	sample    bool
	workspace string
	path      string

	width, height, pos int
	rows               []pullRow
	filter             string
	mode               string // "", "filter", "confirm"
	notice             string
	noticeError        bool
	loading            bool
	busy               bool
	failed             bool
	checked            map[string]bool
	final              string

	loadID     int
	loadStart  time.Time
	loadCancel context.CancelFunc
	opID       int
	opCancel   context.CancelFunc

	input textinput.Model
}

func (m *pullModel) Init() tea.Cmd { return m.startLoad() }

func (m *pullModel) load() tea.Cmd {
	if m.loadCancel != nil {
		m.loadCancel()
		m.loadCancel = nil
	}
	m.loading = true
	m.failed = false
	m.loadID++
	id := m.loadID
	m.loadStart = time.Now()
	parent := m.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m.loadCancel = cancel
	b := m.b
	return func() tea.Msg {
		rows, e := b.PullScan(ctx)
		if ctx.Err() != nil {
			return pullScanMsg{err: ctx.Err(), loadID: id}
		}
		return pullScanMsg{rows: rows, workspace: b.Workspace(), path: scopeLabel(b), err: e, loadID: id}
	}
}

func (m *pullModel) startLoad() tea.Cmd {
	return tea.Batch(m.load(), m.tickCmd(m.loadID))
}

func (m *pullModel) tickCmd(id int) tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{id} })
}

func (m *pullModel) cancelLoad(notice string) {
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

func (m *pullModel) progressLine() string {
	elapsed := int(time.Since(m.loadStart).Seconds())
	scope := m.path
	if scope == "" {
		scope = "current folder"
	}
	return fmt.Sprintf("Scanning for local changes under %s… (%ds) · Esc to cancel", line(scope), elapsed)
}

func (m *pullModel) startOp() (context.Context, int) {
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

func (m *pullModel) cancelOp(notice string) {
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

func (m *pullModel) finishOp(id int) {
	if id != 0 && id == m.opID && m.opCancel != nil {
		m.opCancel()
		m.opCancel = nil
	}
}

func (m *pullModel) setError(message string) {
	m.notice = line(message)
	m.noticeError = true
}

func (m *pullModel) visible() []pullRow {
	if m.filter == "" {
		return m.rows
	}
	var out []pullRow
	needle := strings.ToLower(m.filter)
	for _, r := range m.rows {
		e := r.entry
		haystack := strings.Join([]string{e.ID, e.Kind, e.Label, pullDisplayGroup(r), displayNote(e)}, " ")
		if strings.Contains(strings.ToLower(haystack), needle) {
			out = append(out, r)
		}
	}
	return out
}

func (m *pullModel) step(key string) int {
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

func (m *pullModel) room() int { return max(1, m.height-8) }

func (m *pullModel) counts() (checked, kept int) {
	for _, r := range m.rows {
		if m.checked[r.entry.ID] {
			checked++
		} else {
			kept++
		}
	}
	return checked, kept
}

func (m *pullModel) ask(mode, value string) tea.Cmd {
	m.mode = mode
	m.input.SetValue(value)
	m.input.CursorEnd()
	m.input.Width = max(5, m.width-6)
	m.input.Prompt = "› "
	m.input.PromptStyle = accent
	return m.input.Focus()
}

func (m *pullModel) question() string {
	checked, kept := m.counts()
	if len(m.rows) == 0 {
		return "No local changes. Sync this folder to latest? Type sync"
	}
	return fmt.Sprintf("Discard %d checked, keep %d unchecked, then sync this folder to latest? Type sync", checked, kept)
}

func (m *pullModel) promptKey(key tea.KeyMsg) tea.Cmd {
	if key.String() == "esc" {
		m.mode = ""
		m.input.Blur()
		m.notice = ""
		m.noticeError = false
		return nil
	}
	if key.String() != "enter" {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		return cmd
	}
	value := strings.TrimSpace(m.input.Value())
	if value != "sync" {
		m.setError("Type sync to confirm, or press Esc")
		return nil
	}
	return m.applyPull()
}

func (m *pullModel) applyPull() tea.Cmd {
	m.cancelLoad("")
	discard, keep := partitionPull(m.rows, m.checked)
	ctx, id := m.startOp()
	m.busy = true
	m.mode = ""
	m.input.Blur()
	m.notice = ""
	m.noticeError = false
	b := m.b
	return func() tea.Msg {
		summary, e := b.PullApply(ctx, discard, keep)
		return pullApplyMsg{summary: summary, err: e, opID: id}
	}
}

func (m *pullModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		return m, nil
	case tickMsg:
		if m.loading && v.id == m.loadID {
			return m, m.tickCmd(v.id)
		}
		return m, nil
	case pullScanMsg:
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
		m.checked = map[string]bool{}
		for _, r := range m.rows {
			m.checked[r.entry.ID] = true
		}
		m.pos = min(m.pos, max(0, len(m.visible())-1))
		if m.pos < 0 {
			m.pos = 0
		}
		return m, nil
	case pullApplyMsg:
		if v.opID != 0 && v.opID != m.opID {
			// Cancelled or superseded apply: drop the stale reply.
			return m, nil
		}
		m.finishOp(v.opID)
		m.busy = false
		if v.err != nil {
			text := v.summary
			if text == "" {
				text = v.err.Error()
			} else if !strings.Contains(text, v.err.Error()) {
				text += ": " + v.err.Error()
			}
			m.setError(text)
			return m, nil
		}
		m.final = line(v.summary)
		return m, tea.Quit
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
				m.cancelOp("Sync cancelled – press Enter to retry")
				return m, nil
			}
			return m, nil
		}
		switch m.mode {
		case "filter":
			if key == "esc" || key == "enter" {
				m.mode = ""
				m.input.Blur()
				if key == "esc" {
					m.filter = ""
					m.pos = 0
				}
				return m, nil
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(v)
			m.filter = m.input.Value()
			m.pos = 0
			return m, cmd
		case "confirm":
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
		if delta := m.step(key); delta != 0 {
			m.pos = max(0, min(max(0, len(rows)-1), m.pos+delta))
			return m, nil
		}
		switch key {
		case "q":
			return m, tea.Quit
		case "esc":
			if m.filter != "" {
				m.filter = ""
				m.pos = 0
			}
		case "/":
			if !m.loading {
				return m, m.ask("filter", m.filter)
			}
		case "r":
			m.notice = ""
			m.noticeError = false
			return m, m.startLoad()
		case " ":
			if !m.loading && m.pos >= 0 && m.pos < len(rows) {
				id := rows[m.pos].entry.ID
				if m.checked == nil {
					m.checked = map[string]bool{}
				}
				m.checked[id] = !m.checked[id]
			}
		case "a":
			if !m.loading {
				if m.checked == nil {
					m.checked = map[string]bool{}
				}
				all := len(rows) > 0
				for _, r := range rows {
					if !m.checked[r.entry.ID] {
						all = false
						break
					}
				}
				for _, r := range rows {
					m.checked[r.entry.ID] = !all
				}
			}
		case "enter":
			if !m.loading {
				return m, m.ask("confirm", "")
			}
		}
		return m, nil
	}
	return m, nil
}

func (m *pullModel) hints() string {
	if m.busy && m.opCancel != nil {
		return "Working…  •  Esc cancel  •  q quit"
	}
	switch m.mode {
	case "filter":
		return "Type to filter  •  Enter keep  •  Esc clear"
	case "confirm":
		return "Type sync  •  Enter confirm  •  Esc cancel"
	}
	if m.busy {
		return "Working…"
	}
	return "Space toggle discard  •  a toggle all  •  / filter  •  r rescan  •  Enter sync  •  q quit"
}

func (m *pullModel) View() string {
	width := max(1, m.width-2)
	clip := func(s string) string { return ansi.Truncate(s, width, "…") }
	mode := green.Bold(true).Render("LIVE")
	if m.sample {
		mode = violet.Bold(true).Render("DEMO")
	}
	head := highlight.Render(" p5 ") + "  pull    " + accent.Render(line(m.workspace)) + "  " + mode
	if m.path != "" {
		head += "  ·  " + accent.Render(line(m.path))
	}
	lines := []string{clip(head)}

	checked, kept := m.counts()
	heading := fmt.Sprintf("Changes   ·   %d total   ·   %d checked   ·   %d kept", len(m.rows), checked, kept)
	if m.filter != "" && m.mode != "filter" {
		heading += "   /" + line(m.filter)
	}
	if m.loading {
		heading += "   ·   scanning…"
	}
	headingStyle := accent.Bold(true)
	var content []string

	switch {
	case m.mode == "confirm":
		heading = m.question()
		headingStyle = amber.Bold(true)
		content = []string{m.input.View()}
		keptOpened := 0
		for _, r := range m.rows {
			if r.opened && !m.checked[r.entry.ID] {
				keptOpened++
			}
		}
		if keptOpened > 0 {
			content = append(content, muted.Render("Kept opened files are skipped by sync and may need p4 resolve if head moved."))
		}
		content = append(content, muted.Render("✓ checked = revert to latest · unchecked = keep (unopened kept files will be opened)"))
	case m.busy:
		content = []string{amber.Render("Working…  ·  Esc to cancel")}
	case m.failed && m.mode == "":
		headingStyle = red.Bold(true)
		heading = "Could not scan local changes"
		if m.notice != "" {
			content = strings.Split(ansi.Hardwrap(m.notice, width, true), "\n")
			content = content[:min(m.room(), len(content))]
		}
	default:
		rows := m.visible()
		start := max(0, m.pos-m.room()+1)
		for i := start; i < min(len(rows), start+m.room()); i++ {
			r := rows[i]
			content = append(content, renderEntry(r.displayEntry(), i == m.pos, m.checked[r.entry.ID]))
		}
		if len(rows) == 0 {
			empty := "No local changes. This folder will sync to latest."
			if m.filter != "" || m.mode == "filter" {
				empty = "No matches. Press Esc to clear the filter."
			} else if m.loading {
				empty = amber.Render(m.progressLine())
			}
			content = []string{empty}
		}
	}

	lines = append(lines, "", clip(headingStyle.Render(heading)))
	if m.mode != "confirm" {
		lines = append(lines, clip(muted.Render("✓ checked = revert to latest · unchecked = keep (unopened kept files will be opened)")))
	}
	for _, s := range content {
		lines = append(lines, clip(s))
	}
	for len(lines) < max(0, m.height-3) {
		lines = append(lines, "")
	}
	if m.mode == "filter" {
		lines = append(lines, clip(m.input.View()))
	} else if m.loading {
		lines = append(lines, clip(amber.Render(m.progressLine())))
	} else if m.failed && m.mode == "" {
		lines = append(lines, "r retry   ·   q quit")
	} else {
		style := green
		if m.noticeError {
			style = red
		}
		lines = append(lines, clip(style.Render(m.notice)))
	}
	lines = append(lines, clip(renderHints(m.hints())))
	return strings.Join(lines[:min(len(lines), max(1, m.height))], "\n")
}
