package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Marked files survive filtering. Without marks, an action targets the cursor.
func (m *model) targets() []string {
	var ids []string
	for _, f := range m.rows {
		if m.marks[f.ID] {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 && m.focus.ID != "" {
		ids = append(ids, m.focus.ID)
	}
	return ids
}
func (m *model) actionKey(key string, f entry) tea.Cmd {
	m.focus = f
	files := m.q.Page == opened || m.q.Page == local
	switch key {
	case " ":
		if files && f.ID != "" {
			if m.marks[f.ID] {
				delete(m.marks, f.ID)
			} else {
				m.marks[f.ID] = true
			}
		}
	case "a":
		if files {
			rows := m.visible()
			all := true
			for _, v := range rows {
				if !m.marks[v.ID] {
					all = false
					break
				}
			}
			for _, v := range rows {
				if all {
					delete(m.marks, v.ID)
				} else {
					m.marks[v.ID] = true
				}
			}
		}
	case "c":
		if m.q.Page == opened || m.q.Page == pending {
			return m.ask("new", "")
		}
	case "l":
		if files && f.ID != "" {
			m.cancelLoad("")
			ctx, id := m.startOp()
			m.mode = "filelog"
			m.busy = true
			m.title = "File history / " + f.Label
			m.offset = 0
			return func() tea.Msg {
				body, err := m.b.Filelog(ctx, f)
				return result{detail: true, body: body, err: err, opID: id}
			}
		}
	case "e":
		if m.q.Page == pending && f.ID != "" && f.ID != "default" {
			return m.ask("edit-description", line(f.Label))
		}
	case "m", "x":
		if m.q.Page == opened && len(m.targets()) > 0 {
			if key == "m" {
				m.cancelLoad("")
				m.busy = true
				return func() tea.Msg { rows, e := m.b.List(m.ctx, query{Page: pending}); return destinations{rows, e} }
			}
			return m.ask("revert", "")
		}
	case "o":
		if m.q.Page == local && len(m.targets()) > 0 {
			return m.ask("reconcile", "")
		}
	case "s":
		if m.q.Change != "" && len(m.rows) > 0 {
			if m.q.Change == "default" {
				return m.ask("description", "")
			}
			return m.ask("submit", "")
		}
	}
	return nil
}
func (m *model) question() string {
	n := len(m.targets())
	switch m.mode {
	case "new":
		if m.q.Page == pending {
			return "Description for new empty changelist"
		}
		return fmt.Sprintf("New changelist for %d file(s) · enter description", n)
	case "edit-description":
		return "Replace description for CL " + m.focus.ID
	case "reconcile":
		return fmt.Sprintf("Open %d local change(s) in default? Type yes", n)
	case "revert":
		return fmt.Sprintf("Discard changes to %d file(s)? Type revert", n)
	case "switch":
		return "Use workspace " + m.focus.ID + " for this session? Type yes"
	case "description":
		return "Description for default changelist submission"
	case "submit":
		scoped := m.path != "" && m.path != "all"
		if scoped && m.q.Change != "default" {
			return "Submit the entire CL " + m.q.Change + "? This view is scoped to " + m.path + ". Type submit"
		}
		if scoped && m.q.Change == "default" {
			return fmt.Sprintf("Submit the %d file(s) under %s? Type submit", len(m.rows), m.path)
		}
		return fmt.Sprintf("Submit all %d file(s) in CL %s? Type submit", len(m.rows), m.q.Change)
	}
	return ""
}
func (m *model) promptKey(key tea.KeyMsg) tea.Cmd {
	if key.String() == "esc" {
		m.mode = ""
		m.notice = ""
		return nil
	}
	if key.String() != "enter" {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		return cmd
	}
	value := strings.TrimSpace(m.input.Value())
	a := action{Verb: m.mode, Value: value, Files: m.targets()}
	switch m.mode {
	case "new", "description", "edit-description":
		a.Description = value
		a.Value = m.focus.ID
		if value == "" {
			m.setError("Enter a description")
			return nil
		}
		if m.mode == "description" {
			m.description = value
			return m.ask("submit", "")
		}
		if m.q.Page == pending {
			a.Files = nil
		}
	case "reconcile", "switch", "revert", "submit":
		want := "yes"
		if m.mode == "revert" || m.mode == "submit" {
			want = m.mode
		}
		if value != want {
			m.setError("Type " + want + " to confirm, or press Esc")
			return nil
		}
		switch m.mode {
		case "switch":
			a.Value = m.focus.ID
		case "submit":
			a.Value = m.q.Change
			a.Description = m.description
			m.description = ""
			a.Files = nil
			if a.Value == "default" && m.path != "" && m.path != "all" {
				for _, f := range m.rows {
					a.Files = append(a.Files, f.ID)
				}
			}
		}
	}
	return m.apply(a)
}

func (m *model) apply(a action) tea.Cmd {
	m.cancelLoad("")
	m.busy = true
	m.mode = ""
	m.notice = ""
	return func() tea.Msg {
		out, e := m.b.Apply(m.ctx, a)
		return result{refresh: true, submitted: a.Verb == "submit" && e == nil, notice: out, err: e}
	}
}

type destinations struct {
	rows []entry
	err  error
}
