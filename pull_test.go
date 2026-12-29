package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

func TestMergePullRowsOpenedWinsAndSorts(t *testing.T) {
	openedRows := []entry{
		{ID: "//depot/b.txt", Label: "b.txt", Kind: "edit", Group: "default"},
		{ID: "//depot/a.txt", Label: "a.txt", Kind: "edit", Group: "7"},
	}
	localRows := []entry{
		{ID: "//depot/b.txt", Label: "b.txt", Kind: "edit"},
		{ID: "//depot/c.txt", Label: "c.txt", Kind: "add"},
	}
	rows := mergePullRows(openedRows, localRows)
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	wantLabels := []string{"a.txt", "b.txt", "c.txt"}
	wantOpened := []bool{true, true, false}
	for i, r := range rows {
		if r.entry.Label != wantLabels[i] || r.opened != wantOpened[i] {
			t.Fatalf("rows[%d] = %+v, want label %s opened %v", i, r, wantLabels[i], wantOpened[i])
		}
	}
	if rows[1].entry.Group != "default" {
		t.Fatalf("opened row must win over duplicate local row: %+v", rows[1])
	}
	if rows[2].entry.Group != "" || pullDisplayGroup(rows[2]) != "unopened" {
		t.Fatalf("local row group = %q display %q", rows[2].entry.Group, pullDisplayGroup(rows[2]))
	}
	if got := mergePullRows(nil, nil); len(got) != 0 {
		t.Fatalf("empty merge = %+v", got)
	}
}

func TestPartitionPullCounts(t *testing.T) {
	rows := []pullRow{
		{entry: entry{ID: "a", Label: "a.txt"}, opened: true},
		{entry: entry{ID: "b", Label: "b.txt"}},
		{entry: entry{ID: "c", Label: "c.txt"}},
	}
	discard, keep := partitionPull(rows, map[string]bool{"a": true, "b": true})
	if len(discard) != 2 || len(keep) != 1 || keep[0].entry.ID != "c" {
		t.Fatalf("discard=%+v keep=%+v", discard, keep)
	}
	discard, keep = partitionPull(rows, nil)
	if len(discard) != 0 || len(keep) != 3 {
		t.Fatalf("nil checked: discard=%+v keep=%+v", discard, keep)
	}
}

func newPullTestModel(d *demo) *pullModel {
	m := &pullModel{ctx: context.Background(), b: d, sample: true, width: 80, height: 24, input: textinput.New(), checked: map[string]bool{}}
	m.Update(m.load()())
	return m
}

func pullSend(m *pullModel, k tea.KeyMsg) {
	_, cmd := m.Update(k)
	if cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
}

func pullType(m *pullModel, s string) {
	pullSend(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func pullEnter(m *pullModel) { pullSend(m, tea.KeyMsg{Type: tea.KeyEnter}) }

func TestPullModelAllCheckedByDefaultAndToggleAll(t *testing.T) {
	d := newDemo()
	m := newPullTestModel(d)
	if len(m.rows) != 4 {
		t.Fatalf("rows = %+v", m.rows)
	}
	for _, r := range m.rows {
		if !m.checked[r.entry.ID] {
			t.Fatalf("row %s not checked by default", r.entry.Label)
		}
	}
	if checked, kept := m.counts(); checked != 4 || kept != 0 {
		t.Fatalf("counts = %d/%d, want 4/0", checked, kept)
	}

	// Space unchecks the cursor row (first after sorting).
	first := m.rows[0].entry
	pullSend(m, tea.KeyMsg{Type: tea.KeySpace})
	if m.checked[first.ID] {
		t.Fatalf("Space did not uncheck %s", first.Label)
	}

	// `a` checks all visible when not all are checked, then unchecks all.
	pullType(m, "a")
	if checked, kept := m.counts(); checked != 4 || kept != 0 {
		t.Fatalf("after a (check all): counts = %d/%d", checked, kept)
	}
	pullType(m, "a")
	if checked, kept := m.counts(); checked != 0 || kept != 4 {
		t.Fatalf("after a (uncheck all): counts = %d/%d", checked, kept)
	}
}

func TestPullModelWrongConfirmationRejectedAndEscKeepsState(t *testing.T) {
	d := newDemo()
	m := newPullTestModel(d)
	pullEnter(m)
	if m.mode != "confirm" {
		t.Fatalf("Enter did not open confirm mode: %q", m.mode)
	}
	pullType(m, "yes")
	pullEnter(m)
	if m.mode != "confirm" || !m.noticeError || !strings.Contains(m.notice, "sync") {
		t.Fatalf("wrong word accepted or mode lost: mode=%q notice=%q error=%v", m.mode, m.notice, m.noticeError)
	}
	pullSend(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != "" || m.final != "" {
		t.Fatalf("Esc did not cancel confirm: mode=%q final=%q", m.mode, m.final)
	}
	s := d.spaces[d.current]
	if len(s.files) != 3 || len(s.candidates) != 1 {
		t.Fatalf("demo state changed after Esc: files=%+v candidates=%+v", s.files, s.candidates)
	}
}

func pullApplyScenario(t *testing.T, uncheckLabel string) (*demo, *pullModel) {
	t.Helper()
	d := newDemo()
	m := newPullTestModel(d)
	idx := -1
	for i, r := range m.rows {
		if r.entry.Label == uncheckLabel {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("label %s not in rows %+v", uncheckLabel, m.rows)
	}
	for range idx {
		pullType(m, "j")
	}
	pullSend(m, tea.KeyMsg{Type: tea.KeySpace})
	pullEnter(m)
	if m.mode != "confirm" {
		t.Fatalf("mode = %q, want confirm", m.mode)
	}
	pullType(m, "sync")
	pullEnter(m)
	if m.busy {
		t.Fatal("still busy after apply")
	}
	if m.final == "" {
		t.Fatalf("no final summary, notice=%q error=%v", m.notice, m.noticeError)
	}
	return d, m
}

func TestPullApplyKeepsOpenedAndDiscardsRest(t *testing.T) {
	d, m := pullApplyScenario(t, "cmd/atlas/main.go")
	s := d.spaces[d.current]
	if len(s.files) != 1 || s.files[0].Label != "cmd/atlas/main.go" {
		t.Fatalf("kept opened file should remain, files=%+v", s.files)
	}
	if len(s.candidates) != 0 {
		t.Fatalf("checked unopened candidate should be discarded, candidates=%+v", s.candidates)
	}
	if !strings.Contains(m.final, "Discarded 3") || !strings.Contains(m.final, "kept 1") || !strings.Contains(m.final, "already opened 1") {
		t.Fatalf("summary = %q", m.final)
	}
}

func TestPullApplyOpensKeptUnopened(t *testing.T) {
	d, m := pullApplyScenario(t, "scripts/check.sh")
	s := d.spaces[d.current]
	if len(s.candidates) != 0 {
		t.Fatalf("kept unopened candidate should move to files, candidates=%+v", s.candidates)
	}
	if len(s.files) != 1 || s.files[0].Label != "scripts/check.sh" || s.files[0].Group != "default" {
		t.Fatalf("kept unopened file should be opened in default, files=%+v", s.files)
	}
	if !strings.Contains(m.final, "Discarded 3") || !strings.Contains(m.final, "kept 1") || !strings.Contains(m.final, "newly opened 1") {
		t.Fatalf("summary = %q", m.final)
	}
}

func TestPullEmptyScanPromptIsSyncOnly(t *testing.T) {
	m := &pullModel{checked: map[string]bool{}}
	if !strings.Contains(m.question(), "Sync this folder to latest") {
		t.Fatalf("empty question = %q", m.question())
	}
}

func TestPullPlainPrintsScanWithoutChanges(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"--demo", "--plain", "pull"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"edit\tcmd/atlas/main.go\tdefault\ttext",
		"add\tscripts/check.sh\tunopened\ttext",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("plain output missing %q:\n%s", want, text)
		}
	}
}

func TestPullRejectsPathArgument(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"pull", "some/path"}, &out)
	if err == nil || !strings.Contains(err.Error(), "usage: p5 pull") {
		t.Fatalf("err = %v, want usage error; out=%q", err, out.String())
	}
}
