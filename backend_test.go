package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A P4DIFF-configured `p4 diff` runs the external program, which can be a
// graphical tool that waits forever for interaction the dashboard cannot
// provide. Detail must strip P4DIFF so previews use p4's built-in diff.
func TestDetailDiffIgnoresP4Diff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake p4 is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ -n \"$P4DIFF\" ]; then echo \"external diff: $P4DIFF\"; sleep 5; exit 0; fi\n" +
		"echo \"builtin line\"\n"
	if err := os.WriteFile(filepath.Join(dir, "p4"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("P4DIFF", "some-graphical-diff")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body, err := (&live{}).Detail(ctx, opened, entry{ID: "//depot/a.txt", Label: "a.txt", Kind: "edit"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "builtin line") || strings.Contains(body, "external") {
		t.Fatalf("preview = %q, want built-in diff without P4DIFF", body)
	}
}

// writeFakeP4 puts a scripted `p4` first on PATH for this test.
func writeFakeP4(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake p4 is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p4"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The Opened list flags files that are opened but identical to the depot
// (p4 diff -sr) so really-modified files stand out. The fake diff also
// (incorrectly) reports the added file: flagUnchanged must not flag adds.
func TestListOpenedFlagsUnchanged(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do\n" +
		"case \"$a\" in\n" +
		fmt.Sprintf("info) echo '{\"clientName\":\"testws\",\"userName\":\"tester\",\"clientRoot\":\"%s\"}'; exit 0;;\n", cwd) +
		"opened) echo '{\"depotFile\":\"//depot/same.txt\",\"clientFile\":\"//testws/same.txt\",\"action\":\"edit\",\"change\":\"default\",\"type\":\"text\"}';" +
		" echo '{\"depotFile\":\"//depot/changed.txt\",\"clientFile\":\"//testws/changed.txt\",\"action\":\"edit\",\"change\":\"default\",\"type\":\"text\"}';" +
		" echo '{\"depotFile\":\"//depot/new.txt\",\"clientFile\":\"//testws/new.txt\",\"action\":\"add\",\"change\":\"default\",\"type\":\"text\"}'; exit 0;;\n" +
		"diff) echo '{\"depotFile\":\"//depot/same.txt\"}'; echo '{\"depotFile\":\"//depot/new.txt\"}'; exit 0;;\n" +
		"esac\n" +
		"done\n"
	writeFakeP4(t, script)

	rows, err := (&live{}).List(context.Background(), query{Page: opened, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	byLabel := map[string]entry{}
	for _, r := range rows {
		byLabel[r.Label] = r
	}
	if len(rows) != 3 || !byLabel["same.txt"].unchanged {
		t.Fatalf("identical edit not flagged unchanged: %+v", rows)
	}
	if byLabel["changed.txt"].unchanged {
		t.Fatalf("modified edit flagged unchanged: %+v", rows)
	}
	if byLabel["new.txt"].unchanged {
		t.Fatalf("add flagged unchanged: %+v", rows)
	}
	if got := displayNote(byLabel["same.txt"]); got != "text · unchanged" {
		t.Fatalf("displayNote = %q", got)
	}
	if n := countUnchanged(rows); n != 1 {
		t.Fatalf("countUnchanged = %d, want 1", n)
	}
}

func TestFlagUnchangedOnlyEditAndIntegrate(t *testing.T) {
	rows := []entry{
		{ID: "//depot/edit.txt", Kind: "edit"},
		{ID: "//depot/integrate.txt", Kind: "integrate"},
		{ID: "//depot/add.txt", Kind: "add"},
		{ID: "//depot/delete.txt", Kind: "delete"},
		{ID: "//depot/other.txt", Kind: "edit"},
	}
	same := map[string]bool{
		"//depot/edit.txt": true, "//depot/integrate.txt": true,
		"//depot/add.txt": true, "//depot/delete.txt": true,
	}
	flagUnchanged(rows, same)
	want := []bool{true, true, false, false, false}
	for i, r := range rows {
		if r.unchanged != want[i] {
			t.Fatalf("row %d (%s %s) unchanged = %v, want %v", i, r.Kind, r.ID, r.unchanged, want[i])
		}
	}
}

func TestDetailEmptyDiffSaysNoChanges(t *testing.T) {
	writeFakeP4(t, "#!/bin/sh\nexit 0\n")
	f := entry{ID: "//depot/a.txt", Label: "a.txt", Kind: "edit"}
	ctx := context.Background()
	body, err := (&live{}).Detail(ctx, opened, f, false)
	if err != nil || !strings.Contains(body, "(no changes") {
		t.Fatalf("empty diff preview = %q, %v", body, err)
	}
	body, err = (&live{}).Detail(ctx, opened, f, true)
	if err != nil || !strings.Contains(body, "ignoring whitespace") {
		t.Fatalf("whitespace-only preview = %q, %v", body, err)
	}
}

func TestEnvWithoutP4Diff(t *testing.T) {
	got := envWithoutP4Diff([]string{"PATH=/bin", "P4DIFF=meld", "P4DIFFX=keep", "P4CLIENT=ws"})
	want := []string{"PATH=/bin", "P4DIFFX=keep", "P4CLIENT=ws"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("envWithoutP4Diff = %v, want %v", got, want)
	}
}
