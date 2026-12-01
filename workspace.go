package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type workspace struct{ name, root, host, access, description string }
type workspaceList struct {
	clients []workspace
	current string
}

func (l *live) workspaces(ctx context.Context, owner string) (workspaceList, error) {
	current := os.Getenv("P4CLIENT")
	user := os.Getenv("P4USER")
	if info, err := l.one(ctx, "info"); err == nil {
		current = info.str("clientName")
		user = info.str("userName")
	}
	if owner == "" {
		owner = user
	}
	args := []string{"clients"}
	if owner != "" {
		args = append(args, "-u", owner)
	}
	rs, err := l.records(ctx, args...)
	list := workspaceList{current: current}
	for _, r := range rs {
		name := r.str("client")
		if name == "" {
			continue
		}
		access := r.str("Access")
		if ts, e := strconv.ParseInt(access, 10, 64); e == nil {
			access = time.Unix(ts, 0).UTC().Format("2006-01-02")
		}
		list.clients = append(list.clients, workspace{name, r.str("Root"), r.str("Host"), access, line(r.str("Description"))})
	}
	list.sort()
	return list, err
}
func (d *demo) workspaces(_ context.Context, owner string) (workspaceList, error) {
	list := workspaceList{current: d.current}
	if owner == "" || owner == "you" {
		list.clients = []workspace{{"atlas-main", "~/work/atlas-main", "linux", "2026-03-25", "Main development workspace"}, {"atlas-release", "~/work/atlas-release", "linux", "2026-03-24", "Release builds"}}
	}
	list.sort()
	return list, nil
}
func (list workspaceList) sort() {
	sort.SliceStable(list.clients, func(i, j int) bool {
		a, b := list.clients[i].name, list.clients[j].name
		if a == list.current {
			return b != list.current
		}
		if b == list.current {
			return false
		}
		return strings.ToLower(a) < strings.ToLower(b)
	})
}
func (list workspaceList) entries() []entry {
	rows := make([]entry, 0, len(list.clients))
	for _, w := range list.clients {
		kind := "client"
		if w.name == list.current {
			kind = "active"
		}
		rows = append(rows, entry{ID: w.name, Label: w.name, Kind: kind, Group: w.host, Note: w.root})
	}
	return rows
}
func (list workspaceList) write(out io.Writer, plain bool) error {
	if plain {
		for _, f := range list.entries() {
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", f.Kind, line(f.Label), line(f.Group), line(f.Note)); err != nil {
				return err
			}
		}
		return nil
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, " \tWorkspace\tRoot\tHost\tLast access")
	for _, w := range list.clients {
		marker := " "
		if w.name == list.current {
			marker = "◆"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", marker, line(w.name), line(w.root), line(w.host), line(w.access))
	}
	if err := table.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "Current workspace:", line(list.current))
	return err
}

type workspaceResult struct {
	list workspaceList
	err  error
}
type workspaceSaved struct {
	notice string
	err    error
}

type selector struct {
	ctx    context.Context
	b      backend
	owner  string
	sample bool
	workspaceList
	width, height, pos            int
	busy, filtering, help, failed bool
	input                         textinput.Model
	notice, summary               string
}

func (s *selector) Init() tea.Cmd {
	s.busy = true
	return func() tea.Msg {
		list, e := s.b.workspaces(s.ctx, s.owner)

		return workspaceResult{list, e}
	}
}
func (s *selector) visible() []workspace {
	needle := strings.ToLower(s.input.Value())
	if needle == "" {
		return s.clients
	}
	var rows []workspace
	for _, w := range s.clients {
		if strings.Contains(strings.ToLower(strings.Join([]string{w.name, w.root, w.host, w.description}, " ")), needle) {
			rows = append(rows, w)
		}
	}
	return rows
}
func (s *selector) room() int { return max(1, (s.height-6)/3) }
func (s *selector) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = v.Width, v.Height
		s.input.Width = max(1, v.Width-10)
	case workspaceResult:
		s.busy = false
		s.failed = v.err != nil
		if v.err != nil {
			s.clients = nil
			s.notice = line(v.err.Error())
			return s, nil
		}
		s.workspaceList = v.list
		s.pos = min(s.pos, max(0, len(s.visible())-1))
	case workspaceSaved:
		s.busy = false
		s.failed = v.err != nil
		if v.err != nil {
			s.notice = line(v.err.Error())
			return s, nil
		}
		s.summary = line(v.notice)
		s.notice = s.summary
		s.pos = 0
		return s, s.Init()
	case tea.KeyMsg:
		key := v.String()
		if key == "ctrl+c" {
			return s, tea.Quit
		}
		if s.filtering {
			if key == "enter" || key == "esc" {
				s.filtering = false
				s.input.Blur()
				if key == "esc" {
					s.input.Reset()
				}
				return s, nil
			}
			break
		}
		if key == "q" || key == "esc" {
			if s.help {
				s.help = false
				return s, nil
			}
			return s, tea.Quit
		}
		if s.busy {
			return s, nil
		}
		if key == "?" {
			s.help = !s.help
			return s, nil
		}
		if s.help {
			return s, nil
		}
		rows := s.visible()
		switch key {
		case "j", "n", "down":
			s.pos++
		case "k", "p", "up":
			s.pos--
		case "pgdown", "ctrl+f":
			s.pos += s.room()
		case "pgup", "ctrl+b":
			s.pos -= s.room()
		case "r":
			s.notice = ""
			return s, s.Init()
		case "/":
			s.filtering = true
			return s, s.input.Focus()
		case "enter", " ":
			if len(rows) == 0 {
				return s, nil
			}
			name := rows[s.pos].name
			if name == s.current {
				s.notice = line(name) + " is already active"
				s.failed = false
				return s, nil
			}
			s.busy = true
			return s, func() tea.Msg {
				out, err := s.b.Apply(s.ctx, action{Verb: "save-workspace", Value: name})
				return workspaceSaved{out, err}
			}
		}
		s.pos = max(0, min(len(rows)-1, s.pos))
	}
	if s.filtering {
		var cmd tea.Cmd
		old := s.input.Value()
		s.input, cmd = s.input.Update(msg)
		if old != s.input.Value() {
			s.pos = 0
		}
		return s, cmd
	}
	return s, nil
}
func (s *selector) View() string {
	rows := s.visible()
	title := highlight.Render(" p5 ws ") + "  Workspace selector"
	if s.sample {
		title += "  " + violet.Render("DEMO")
	}
	lines := []string{title, fmt.Sprintf("%d/%d workspaces   Current: %s", len(rows), len(s.clients), line(s.current))}
	if s.filtering {
		lines = append(lines, s.input.View())
	} else {
		lines = append(lines, muted.Render(s.input.Value()))
	}
	switch {
	case s.busy:
		lines = append(lines, "Working…")
	case s.help:
		lines = append(lines, "j/k, n/p, ↑/↓    Move", "Enter or Space   Save selected workspace", "/                Filter by name, root, host or description", "r                Reload", "Esc or q         Close")
	case len(rows) == 0:
		lines = append(lines, "No matching workspaces.")
	default:
		start := max(0, s.pos-s.room()+1)
		for i := start; i < min(len(rows), start+s.room()); i++ {
			w := rows[i]
			label := line(w.name)
			if w.name == s.current {
				label += "  ◆ current"
			}
			if i == s.pos {
				label = highlight.Render("▸ " + label)
			} else {
				label = blue.Render("  " + label)
			}
			lines = append(lines, label, "  "+muted.Render(line(w.root)), "  "+violet.Render(line(w.access))+"  "+amber.Render(line(w.host))+"  "+line(w.description))
		}
	}
	for len(lines) < s.height-2 {
		lines = append(lines, "")
	}
	style := green
	if s.failed {
		style = red
	}
	hints := "Enter/Space switch  •  / filter  •  r reload  •  ? help  •  q quit"
	if s.filtering {
		hints = "Enter keep filter  •  Esc clear"
	}
	lines = append(lines, style.Render(s.notice), renderHints(hints))
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, max(1, s.width), "…")
	}
	return strings.Join(lines[:min(len(lines), max(1, s.height))], "\n")
}
