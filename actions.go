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
	case "m", "x":
		if m.q.Page == opened && len(m.targets()) > 0 {
			if key == "m" {
				return m.ask("move", "")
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
	case "move":
		return fmt.Sprintf("Move %d file(s) · enter pending CL number or default", n)
	case "reconcile":
		return fmt.Sprintf("Open %d local change(s) in default? Type yes", n)
	case "revert":
		return fmt.Sprintf("Discard changes to %d file(s)? Type revert", n)
	case "switch":
		return "Use workspace " + m.focus.ID + " for this session? Type yes"
	case "description":
		return "Description for default changelist submission"
	case "submit":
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
	case "new", "description":
		if value == "" {
			m.notice = "Enter a description"
			return nil
		}
		if m.mode == "description" {
			m.description = value
			return m.ask("submit", "")
		}
		if m.q.Page == pending {
			a.Files = nil
		}
	case "move":
		if !validChange(value) {
			m.notice = "Enter default or a positive changelist number"
			return nil
		}
	case "reconcile", "switch", "revert", "submit":
		want := "yes"
		if m.mode == "revert" || m.mode == "submit" {
			want = m.mode
		}
		if value != want {
			m.notice = "Type " + want + " to confirm, or press Esc"
			return nil
		}
		switch m.mode {
		case "switch":
			a.Value = m.focus.ID
		case "submit":
			a.Value = m.q.Change
			a.Files = []string{m.description}
			m.description = ""
		}
	}
	m.busy = true
	m.mode = ""
	m.notice = ""
	return func() tea.Msg { out, e := m.b.Apply(m.ctx, a); return result{refresh: true, notice: out, err: e} }
}
