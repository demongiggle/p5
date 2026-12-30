package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Opt-in: use fresh local p4d databases over pipes, with no network listener.
func TestPerforceWorkflow(t *testing.T) {
	if os.Getenv("P5_INTEGRATION") != "1" {
		t.Skip("set P5_INTEGRATION=1 with p4 and p4d on PATH")
	}
	root := t.TempDir()
	db := filepath.Join(root, "db")
	ws := filepath.Join(root, "ws")
	for _, dir := range []string{db, ws} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	server, err := exec.LookPath("p4d")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("P4PORT", "rsh:"+server+" -r "+db+" -i")
	t.Setenv("P4USER", "p5tester")
	t.Setenv("P4CLIENT", "p5test")
	t.Setenv("P4ENVIRO", filepath.Join(root, "enviro"))
	t.Setenv("P4CONFIG", ".testconfig")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("PWD", ws)
	ctx := context.Background()
	l := &live{}
	run := func(input string, args ...string) string {
		t.Helper()
		s, e := l.run(ctx, input, args...)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	list := func(p section, cl string) []entry {
		t.Helper()
		rs, e := l.List(ctx, query{p, cl, 10})
		if e != nil {
			t.Fatal(e)
		}
		return rs
	}
	apply := func(a action) {
		t.Helper()
		if _, e := l.Apply(ctx, a); e != nil {
			t.Fatal(e)
		}
	}
	run(run("", "client", "-o"), "client", "-i")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("a file.txt", "before\n")
	run("", "add", "a file.txt")
	run("", "submit", "-d", "Initial")
	run("", "edit", "a file.txt")
	write("a file.txt", "after\n")
	write("new.txt", "new\n")
	rs := list(opened, "")
	if len(rs) != 1 || rs[0].Label != "a file.txt" {
		t.Fatal(rs)
	}
	patch, err := l.Detail(ctx, opened, rs[0], true)
	if err != nil || !strings.Contains(patch, "+after") {
		t.Fatal(patch, err)
	}
	rs = list(local, "")
	if len(rs) != 1 || rs[0].Label != "new.txt" {
		t.Fatal(rs)
	}
	patch, err = l.Detail(ctx, local, rs[0], false)
	if err != nil || patch != "+new" {
		t.Fatal(patch, err)
	}
	apply(action{Verb: "reconcile", Files: []string{rs[0].ID}})
	apply(action{Verb: "new", Description: "Review new file", Files: []string{rs[0].ID}})
	changes := list(pending, "")
	if len(changes) != 2 {
		t.Fatal(changes)
	}
	cl := changes[1].ID
	if rs = list(opened, cl); len(rs) != 1 || rs[0].Label != "new.txt" {
		t.Fatal(rs)
	}
	apply(action{Verb: "edit-description", Value: cl, Description: "Add new file"})
	apply(action{Verb: "submit", Value: cl})
	rs = list(history, "")
	if len(rs) != 2 || rs[0].Label != "Add new file" {
		t.Fatal(rs)
	}
	rs = list(opened, "default")
	if len(rs) != 1 || rs[0].Label != "a file.txt" {
		t.Fatal(rs)
	}
	apply(action{Verb: "submit", Value: "default", Description: "Edit first file"})
	if rs = list(opened, ""); len(rs) != 0 {
		t.Fatal(rs)
	}
	if rs = list(local, ""); len(rs) != 0 {
		t.Fatal(rs)
	}
	rs = list(history, "")
	patch, err = l.Detail(ctx, history, rs[0], false)
	if err != nil || !strings.Contains(patch, "+after") {
		t.Fatal(patch, err)
	}
	run("", "edit", "a file.txt")
	write("a file.txt", "discard\n")
	apply(action{Verb: "revert", Files: []string{"//depot/a file.txt"}})
	saved, err := os.ReadFile("a file.txt")
	if err != nil || string(saved) != "after\n" {
		t.Fatal(string(saved), err)
	}
	rs = list(workspaces, "")
	if len(rs) != 1 || rs[0].Kind != "active" {
		t.Fatal(rs)
	}

	// p5 pull scenario. This runs before the second-workspace checks below
	// unset P4CLIENT, so a bare live backend still selects p5test.
	pullWrite := func(name, body string) {
		t.Helper()
		_ = os.Chmod(name, 0644)
		write(name, body)
	}
	submitNew := func(name, body, msg string) {
		t.Helper()
		write(name, body)
		run("", "add", name)
		run("", "submit", "-d", msg)
	}
	submitRev := func(name, body, msg string) {
		t.Helper()
		run("", "edit", name)
		write(name, body)
		run("", "submit", "-d", msg)
	}
	// twoRevFile submits v1 then v2 and syncs the workspace back to #1, so
	// have (#1) lags head (#2) for the file.
	twoRevFile := func(name string) {
		t.Helper()
		submitNew(name, "v1\n", "pull base "+name)
		submitRev(name, "v2\n", "pull head "+name)
		run("", "sync", name+"#1")
	}
	twoRevFile("pull-clean.txt")
	twoRevFile("pull-del.txt")
	if err := os.Remove("pull-del.txt"); err != nil {
		t.Fatal(err)
	}
	twoRevFile("pull-discard-edit.txt")
	pullWrite("pull-discard-edit.txt", "local\n")
	submitNew("pull-keep-edit.txt", "base\n", "pull keep edit base")
	pullWrite("pull-keep-edit.txt", "keepme\n")
	write("pull-new.txt", "new\n")
	submitNew("pull-keep-opened.txt", "base\n", "pull keep opened base")
	run("", "edit", "pull-keep-opened.txt")
	write("pull-keep-opened.txt", "keep-opened\n")
	submitNew("pull-discard-opened.txt", "base\n", "pull discard opened base")
	run("", "edit", "pull-discard-opened.txt")
	write("pull-discard-opened.txt", "discard-opened\n")

	pullLive := &live{}
	rows, err := pullLive.PullScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 {
		t.Fatalf("pull scan rows = %+v", rows)
	}
	byLabel := map[string]pullRow{}
	for _, r := range rows {
		byLabel[r.entry.Label] = r
	}
	for label, want := range map[string]struct {
		kind   string
		opened bool
	}{
		"pull-keep-edit.txt":      {"edit", false},
		"pull-discard-edit.txt":   {"edit", false},
		"pull-new.txt":            {"add", false},
		"pull-del.txt":            {"delete", false},
		"pull-keep-opened.txt":    {"edit", true},
		"pull-discard-opened.txt": {"edit", true},
	} {
		r, ok := byLabel[label]
		if !ok || r.entry.Kind != want.kind || r.opened != want.opened {
			t.Fatalf("pull scan %s = %+v (present=%v), want kind %s opened %v; rows=%+v", label, r, ok, want.kind, want.opened, rows)
		}
	}
	checked := map[string]bool{}
	for _, label := range []string{"pull-discard-edit.txt", "pull-new.txt", "pull-del.txt", "pull-discard-opened.txt"} {
		checked[byLabel[label].entry.ID] = true
	}
	discard, keep := partitionPull(rows, checked)
	if len(discard) != 4 || len(keep) != 2 {
		t.Fatalf("partition discard=%+v keep=%+v", discard, keep)
	}
	summary, err := pullLive.PullApply(ctx, discard, keep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Discarded 4", "reverted opened 1", "removed unopened 3", "kept 2", "already opened 1", "newly opened 1"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("pull summary %q missing %q", summary, want)
		}
	}
	readPull := func(name, want string) {
		t.Helper()
		got, e := os.ReadFile(name)
		if e != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, e, want)
		}
	}
	readPull("pull-keep-edit.txt", "keepme\n")
	readPull("pull-discard-opened.txt", "base\n")
	readPull("pull-discard-edit.txt", "v2\n")
	readPull("pull-del.txt", "v2\n")
	readPull("pull-clean.txt", "v2\n")
	readPull("pull-keep-opened.txt", "keep-opened\n")
	if _, e := os.Stat("pull-new.txt"); !os.IsNotExist(e) {
		t.Fatalf("pull-new.txt should be gone, stat err = %v", e)
	}
	foundKeptOpened := false
	for _, r := range list(opened, "") {
		if r.Label == "pull-keep-edit.txt" && r.Kind == "edit" {
			foundKeptOpened = true
		}
	}
	if !foundKeptOpened {
		t.Fatal("kept unopened edit was not opened for edit")
	}

	// Opened but untouched: List flags it unchanged, really-modified rows
	// stay unflagged, and its preview says so instead of showing nothing.
	run("", "edit", "pull-clean.txt")
	var cleanRow entry
	for _, r := range list(opened, "") {
		switch r.Label {
		case "pull-clean.txt":
			cleanRow = r
			if !r.unchanged {
				t.Fatalf("untouched opened file not flagged unchanged: %+v", r)
			}
		case "pull-keep-opened.txt":
			if r.unchanged {
				t.Fatalf("modified opened file flagged unchanged: %+v", r)
			}
		}
	}
	if cleanRow.ID == "" {
		t.Fatal("pull-clean.txt missing from opened list")
	}
	if patch, e := l.Detail(ctx, opened, cleanRow, false); e != nil || !strings.Contains(patch, "(no changes") {
		t.Fatalf("unchanged detail = %q, %v", patch, e)
	}
	run("", "revert", "pull-clean.txt")

	run(run("", "client", "-o", "second"), "client", "-i")
	others, err := l.workspaces(ctx, "another-owner")
	if err != nil || len(others.clients) != 0 {
		t.Fatalf("owner filter: %+v, %v", others, err)
	}
	out, err := l.Apply(ctx, action{Verb: "save-workspace", Value: "second"})
	if err != nil || !strings.Contains(out, "active workspace is p5test") {
		t.Fatalf("exported P4CLIENT override: %q, %v", out, err)
	}
	if err := os.Unsetenv("P4CLIENT"); err != nil {
		t.Fatal(err)
	}
	fresh := &live{}
	work, err := fresh.workspaces(ctx, "p5tester")
	if err != nil || len(work.clients) != 2 || work.current != "second" || work.clients[0].name != "second" {
		t.Fatalf("saved workspace: %+v, %v", work, err)
	}
	t.Setenv("P4ENVIRO", filepath.Join(root, "missing-dir", "enviro"))
	if _, err := fresh.Apply(ctx, action{Verb: "save-workspace", Value: "p5test"}); err == nil {
		t.Fatal("reported success for unwritable P4ENVIRO")
	}
}
