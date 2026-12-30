package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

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

// blockingBackend hangs in Detail until its context is cancelled, standing
// in for a slow or stuck `p4 diff` behind Enter in the Opened view.
type blockingBackend struct{ rows []entry }

func (b *blockingBackend) workspaces(context.Context, string) (workspaceList, error) {
	return workspaceList{}, nil
}
func (b *blockingBackend) Workspace() string { return "test" }
func (b *blockingBackend) Filelog(context.Context, entry) (string, error) {
	return "", nil
}
func (b *blockingBackend) List(context.Context, query) ([]entry, error) { return b.rows, nil }
func (b *blockingBackend) Detail(ctx context.Context, _ section, _ entry, _ bool) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}
func (b *blockingBackend) Apply(context.Context, action) (string, error) { return "", nil }
func (b *blockingBackend) PullScan(context.Context) ([]pullRow, error)   { return nil, nil }
func (b *blockingBackend) PullApply(context.Context, []pullRow, []pullRow) (string, error) {
	return "", nil
}

func openedModel(b backend) *model {
	return &model{ctx: context.Background(), b: b, q: query{Page: opened, Limit: 100}, input: textinput.New(), width: 80, height: 24, marks: map[string]bool{}}
}

func TestEnterOpenedShowsDiffAndEscReturns(t *testing.T) {
	m := openedModel(newDemo())
	m.Update(m.load()())
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.busy || m.mode != "detail" {
		t.Fatalf("Enter opened no detail load: cmd=%v busy=%v mode=%q", cmd != nil, m.busy, m.mode)
	}
	m.Update(cmd())
	if m.busy || m.mode != "detail" || !strings.Contains(m.body, "+ app.Run()") {
		t.Fatalf("detail did not load: busy=%v mode=%q body=%q", m.busy, m.mode, m.body)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != "" {
		t.Fatalf("Esc did not leave detail: mode=%q", m.mode)
	}
}

func TestEnterOpenedDiffCanBeCancelled(t *testing.T) {
	b := &blockingBackend{rows: []entry{{ID: "//depot/a.txt", Label: "a.txt", Kind: "edit"}}}
	m := openedModel(b)
	m.Update(m.load()())
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.busy || m.mode != "detail" {
		t.Fatalf("Enter opened no detail load: cmd=%v busy=%v mode=%q", cmd != nil, m.busy, m.mode)
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.busy || m.mode != "" {
		t.Fatalf("Esc did not cancel hung detail: busy=%v mode=%q", m.busy, m.mode)
	}
	if m.noticeError || !strings.Contains(m.notice, "cancelled") {
		t.Fatalf("cancel notice = %q (error=%v)", m.notice, m.noticeError)
	}
	select {
	case msg := <-done:
		m.Update(msg)
	case <-time.After(2 * time.Second):
		t.Fatal("Detail did not stop after Esc cancelled it")
	}
	if m.busy || m.mode != "" || m.noticeError {
		t.Fatalf("stale result reopened detail: busy=%v mode=%q notice=%q error=%v", m.busy, m.mode, m.notice, m.noticeError)
	}
}

func TestOpenedUnchangedHeadingFilterAndRow(t *testing.T) {
	b := &blockingBackend{rows: []entry{
		{ID: "//depot/a.txt", Label: "a.txt", Kind: "edit", Group: "default", Note: "text", unchanged: true},
		{ID: "//depot/b.txt", Label: "b.txt", Kind: "edit", Group: "default", Note: "text"},
	}}
	m := openedModel(b)
	m.Update(m.load()())
	if view := m.View(); !strings.Contains(view, "1 unchanged") {
		t.Fatalf("heading misses unchanged count:\n%s", view)
	}
	if row := renderEntry(m.rows[0], false, false); !strings.Contains(row, "unchanged") {
		t.Fatalf("row does not show unchanged: %q", row)
	}
	m.filter = "unchanged"
	if vis := m.visible(); len(vis) != 1 || vis[0].Label != "a.txt" {
		t.Fatalf("filter unchanged = %+v", vis)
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
