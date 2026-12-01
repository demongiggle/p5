package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

func TestFilterAndMoveOnlyMarked(t *testing.T) {
	d := newDemo()
	m := &model{ctx: context.Background(), b: d, q: query{Page: opened, Limit: 100}, input: textinput.New(), width: 80, height: 24}
	m.Update(m.load()())
	key := func(k tea.KeyMsg) {
		_, cmd := m.Update(k)
		if cmd != nil {
			if msg := cmd(); msg != nil {
				_, next := m.Update(msg)
				if next != nil {
					m.Update(next())
				}
			}
		}
	}
	typeKey := func(s string) { key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
	key(tea.KeyMsg{Type: tea.KeySpace})
	typeKey("/")
	typeKey("docs")
	key(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.visible()) != 1 {
		t.Fatal(m.visible())
	}
	typeKey("m")
	typeKey("j")
	key(tea.KeyMsg{Type: tea.KeyEnter})
	rows, _ := d.List(m.ctx, query{Page: opened, Change: "103"})
	if len(rows) != 2 || rows[0].Label != "cmd/atlas/main.go" {
		t.Fatal(rows)
	}
}
func TestRevertRequiresExactConfirmation(t *testing.T) {
	m := &model{ctx: context.Background(), b: newDemo(), q: query{Page: opened}, input: textinput.New()}
	m.Update(m.load()())
	m.actionKey("x", m.rows[0])
	m.input.SetValue("yes")
	if cmd := m.promptKey(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || m.mode != "revert" {
		t.Fatal("incorrect confirmation accepted")
	}
	m.promptKey(tea.KeyMsg{Type: tea.KeyEsc})
	if len(m.rows) != 3 || m.mode != "" {
		t.Fatal("cancel failed")
	}
}
func TestPlainEntryPoints(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{{[]string{"--demo", "--plain", "change", "103"}, "config/release.toml"}, {[]string{"changes", "--demo", "--plain", "-m", "1"}, "CL 102"}, {[]string{"ws", "--no-tui", "--dummy-data"}, "atlas-main"}} {
		var out bytes.Buffer
		if e := run(context.Background(), tc.args, &out); e != nil || !strings.Contains(out.String(), tc.want) {
			t.Fatal(tc.args, out.String(), e)
		}
	}
}
func TestSplitDiffKeepsUnpairedLines(t *testing.T) {
	lines := splitDiff("@@ hunk\n-old\n+first\n+second\n end", 60)
	if len(lines) != 4 || !strings.Contains(lines[1], "-old") || !strings.Contains(lines[1], "+first") || !strings.Contains(lines[2], "+second") {
		t.Fatal(lines)
	}
}
