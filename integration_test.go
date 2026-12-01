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
