package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	})
}

func TestPathScopeDefaultsToCurrentFolder(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.Mkdir(docs, 0755); err != nil {
		t.Fatal(err)
	}
	chdir(t, docs)

	scope, err := newPathScope("", false)
	if err != nil {
		t.Fatal(err)
	}
	if scope.root != docs || scope.spec != filepath.Join(docs, "...") || scope.explicit {
		t.Fatalf("unexpected default scope: %+v", scope)
	}
	if scope.label != "" {
		t.Fatalf("unexpected default label: %q", scope.label)
	}

	parent, err := newPathScope("..", false)
	if err != nil {
		t.Fatal(err)
	}
	if parent.spec != filepath.Join(root, "...") {
		t.Fatalf("unexpected parent scope: %+v", parent)
	}
}

func TestDemoListsFollowCurrentFolder(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	config := filepath.Join(root, "config")
	for _, dir := range []string{docs, config} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}

	chdir(t, docs)
	d := newDemo()
	historyRows, err := d.List(context.Background(), query{Page: history, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(historyRows) != 1 || historyRows[0].ID != "101" {
		t.Fatalf("history under docs: %+v", historyRows)
	}
	openedRows, err := d.List(context.Background(), query{Page: opened, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(openedRows) != 1 || openedRows[0].Label != "build.md" {
		t.Fatalf("opened under docs: %+v", openedRows)
	}
	pendingRows, err := d.List(context.Background(), query{Page: pending, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingRows) != 1 || pendingRows[0].ID != "default" {
		t.Fatalf("pending under docs: %+v", pendingRows)
	}

	chdir(t, config)
	d = newDemo()
	openedRows, err = d.List(context.Background(), query{Page: opened, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(openedRows) != 1 || openedRows[0].Label != "release.toml" {
		t.Fatalf("opened under config: %+v", openedRows)
	}
	pendingRows, err = d.List(context.Background(), query{Page: pending, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingRows) != 1 || pendingRows[0].ID != "103" {
		t.Fatalf("pending under config: %+v", pendingRows)
	}
}

func TestDemoExplicitAndAllPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "docs"), 0755); err != nil {
		t.Fatal(err)
	}
	chdir(t, root)

	scope, err := newPathScope("cmd/atlas", false)
	if err != nil {
		t.Fatal(err)
	}
	d := newDemo()
	d.path = &scope
	historyRows, err := d.List(context.Background(), query{Page: history, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(historyRows) != 1 || historyRows[0].ID != "102" {
		t.Fatalf("history under cmd/atlas: %+v", historyRows)
	}

	all, err := newPathScope("", true)
	if err != nil {
		t.Fatal(err)
	}
	d.path = &all
	historyRows, err = d.List(context.Background(), query{Page: history, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(historyRows) != 2 {
		t.Fatalf("history with --all: %+v", historyRows)
	}
}

func TestPlainChangesAreScoped(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "docs"), 0755); err != nil {
		t.Fatal(err)
	}
	chdir(t, filepath.Join(root, "docs"))

	var out bytes.Buffer
	if err := run(context.Background(), []string{"--demo", "--plain", "changes"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CL 101") || strings.Contains(out.String(), "CL 102") {
		t.Fatalf("scoped changes output: %q", out.String())
	}

	out.Reset()
	if err := run(context.Background(), []string{"--demo", "--plain", "changes", "-a"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CL 101") || !strings.Contains(out.String(), "CL 102") {
		t.Fatalf("--all changes output: %q", out.String())
	}
}

func TestOptionsFirst(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		args []string
		want []string
	}{
		{"changes", []string{"docs", "-m", "1"}, []string{"-m", "1", "docs"}},
		{"change", []string{"103", "-a"}, []string{"-a", "103"}},
		{"status", []string{"docs", "-p", "src"}, []string{"-p", "src", "docs"}},
		{"changes", []string{"--path=src", "docs", "-a"}, []string{"--path=src", "-a", "docs"}},
		{"diff", []string{"docs", "-m", "1"}, []string{"docs", "-m", "1"}},
	} {
		got := optionsFirst(tc.cmd, tc.args)
		if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
			t.Fatalf("optionsFirst(%q, %v) = %v, want %v", tc.cmd, tc.args, got, tc.want)
		}
	}
}

func TestDirectPathDefaults(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "src")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	chdir(t, root)

	for _, tc := range []struct {
		name string
		cmd  string
		args []string
		want []string
	}{
		{"diff default", "diff", nil, []string{"-du", "..."}},
		{"diff flags only", "diff", []string{"-dw"}, []string{"-du", "-dw", "..."}},
		{"diff file", "diff", []string{"main.go"}, []string{"-du", "main.go"}},
		{"diff directory", "diff", []string{"src"}, []string{"-du", "src/..."}},
		{"sync default", "sync", nil, []string{"..."}},
		{"sync flags only", "sync", []string{"-n"}, []string{"-n", "..."}},
		{"sync option value", "sync", []string{"-m", "5"}, []string{"-m", "5", "..."}},
		{"sync directory", "sync", []string{"src"}, []string{"src/..."}},
		{"filelog", "filelog", []string{"main.go"}, []string{"-l", "main.go"}},
		{"add", "add", []string{"main.go"}, []string{"main.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := directArgs(tc.cmd, tc.args)
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("directArgs(%q, %v) = %v, want %v", tc.cmd, tc.args, got, tc.want)
			}
		})
	}
}

func TestLiveScopePaths(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	docs := filepath.Join(ws, "docs")
	if err := os.MkdirAll(docs, 0755); err != nil {
		t.Fatal(err)
	}
	chdir(t, docs)

	info := record{"clientName": "client", "clientRoot": ws}
	scope, err := newPathScope("", false)
	if err != nil {
		t.Fatal(err)
	}
	l := &live{path: &scope}
	got, err := l.scopeFor(info)
	if err != nil {
		t.Fatal(err)
	}
	if spec := l.pathSpec("client", got, history); spec != filepath.Join(docs, "...") {
		t.Fatalf("history spec: %q", spec)
	}
	if label := l.scopeLabel(info, got); label != "docs" {
		t.Fatalf("scope label: %q", label)
	}

	all, err := newPathScope("", true)
	if err != nil {
		t.Fatal(err)
	}
	if spec := l.pathSpec("client", all, local); spec != "//client/..." {
		t.Fatalf("all local spec: %q", spec)
	}
	if spec := l.pathSpec("client", all, opened); spec != "" {
		t.Fatalf("all opened spec: %q", spec)
	}

	outside := filepath.Join(root, "elsewhere")
	if err := os.Mkdir(outside, 0755); err != nil {
		t.Fatal(err)
	}
	chdir(t, outside)
	scope, err = newPathScope("", false)
	if err != nil {
		t.Fatal(err)
	}
	l = &live{path: &scope}
	if _, err := l.scopeFor(info); err == nil || !strings.Contains(err.Error(), "not inside workspace") {
		t.Fatalf("outside workspace error: %v", err)
	}

	rec := record{"clientFile": "//client/docs/a.go", "depotFile": "//depot/docs/a.go"}
	if path := localPath(ws, "client", got, rec, rec.str("depotFile")); path != "a.go" {
		t.Fatalf("scoped path: %q", path)
	}
	if path := localPath(ws, "client", all, rec, rec.str("depotFile")); path != "docs/a.go" {
		t.Fatalf("workspace path: %q", path)
	}
}
