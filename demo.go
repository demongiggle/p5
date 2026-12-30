package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type sandbox struct {
	files, candidates, changes, log []entry
	patches                         map[string]string
	logFiles                        map[string][]string
}
type demo struct {
	current string
	spaces  map[string]*sandbox
	serial  int
	path    *pathScope
	label   string
}

func newDemo() *demo {
	d := &demo{current: "atlas-main", spaces: map[string]*sandbox{}, serial: 105}
	for _, name := range []string{"atlas-main", "atlas-release"} {
		s := &sandbox{patches: map[string]string{}, logFiles: map[string][]string{}}
		d.spaces[name] = s
		s.log = []entry{{"102", "Keep the last successful build", "CL 102", "2026-03-24", "mei", false}, {"101", "Document release checks", "CL 101", "2026-03-23", "sam", false}}
		s.patches["102"] = "@@ -8,2 +8,2 @@\n-keep = 1\n+keep = 3"
		s.patches["101"] = "Affected files\n  docs/release.md (add)\n\n+Run the smoke tests before tagging."
		s.logFiles["102"] = []string{"cmd/atlas/main.go", "config/release.toml"}
		s.logFiles["101"] = []string{"docs/release.md"}
		if name == "atlas-release" {
			continue
		}
		s.files = []entry{{"cmd/atlas/main.go", "cmd/atlas/main.go", "edit", "default", "text", false}, {"docs/build.md", "docs/build.md", "add", "default", "text", false}, {"config/release.toml", "config/release.toml", "edit", "103", "text", false}}
		s.candidates = []entry{{"scripts/check.sh", "scripts/check.sh", "add", "", "text", false}}
		s.changes = []entry{{"103", "Raise the release timeout", "CL 103", "", "you", false}}
		s.patches["cmd/atlas/main.go"] = "@@ -12,3 +12,4 @@ func main() {\n cfg := load()\n- start(cfg)\n+ app := newApp(cfg)\n+ app.Run()\n }"
		s.patches["docs/build.md"] = "+# Building Atlas\n+\n+Run go build ./cmd/atlas."
		s.patches["config/release.toml"] = "@@ -2 +2 @@\n-timeout = 10\n+timeout = 30"
		s.patches["scripts/check.sh"] = "+#!/bin/sh\n+go test ./..."
	}
	return d
}
func (d *demo) List(ctx context.Context, q query) ([]entry, error) {
	s := d.spaces[d.current]
	scope := d.pathScope()
	prefix := d.filterPrefix(scope)
	display := ""
	if prefix != "" {
		display = d.matchSuffix(scope.cwd)
	}
	d.label = d.labelFor(scope, display)
	switch q.Page {
	case opened:
		var rows []entry
		for _, v := range s.files {
			if q.Change != "" && q.Change != v.Group {
				continue
			}
			if !underPrefix(v.Label, prefix) {
				continue
			}
			rows = append(rows, trimEntry(v, display))
		}
		return rows, nil
	case local:
		var rows []entry
		for _, v := range s.candidates {
			if underPrefix(v.Label, prefix) {
				rows = append(rows, trimEntry(v, display))
			}
		}
		return rows, nil
	case pending:
		rows := []entry{}
		if anyUnder(groupFiles(s, "default"), prefix) {
			rows = append(rows, entry{ID: "default", Label: "Default changelist", Kind: "pending"})
		}
		for _, change := range s.changes {
			if anyUnder(groupFiles(s, change.ID), prefix) {
				rows = append(rows, change)
			}
		}
		return rows, nil
	case history:
		if q.Limit < 1 {
			return nil, nil
		}
		var rows []entry
		for _, change := range s.log {
			if !anyUnder(s.logFiles[change.ID], prefix) {
				continue
			}
			rows = append(rows, change)
			if len(rows) == q.Limit {
				break
			}
		}
		return rows, nil
	default:
		d.label = ""
		list, err := d.workspaces(ctx, "")
		return list.entries(), err
	}
}

func (d *demo) pathScope() pathScope {
	if d.path != nil {
		return *d.path
	}
	return defaultPathScope()
}

// filterPrefix maps a scope onto the sample tree. The demo has no real
// workspace root, so it matches the longest trailing folder path that names a
// sample directory (for example .../cmd/atlas) and joins an explicit path below
// the current folder onto that location.
func (d *demo) filterPrefix(scope pathScope) string {
	if scope.all {
		return ""
	}
	cwdPrefix := d.matchSuffix(scope.cwd)
	if !scope.explicit {
		return cwdPrefix
	}
	if strings.HasPrefix(scope.spec, "//") {
		return d.depotPrefix(scope.spec)
	}
	if rel, err := filepath.Rel(scope.cwd, scope.root); err == nil && !isOutside(rel) {
		if rel == "." {
			return cwdPrefix
		}
		return strings.Trim(cwdPrefix+"/"+filepath.ToSlash(rel), "/")
	}
	return d.matchSuffix(scope.root)
}

func (d *demo) labelFor(scope pathScope, display string) string {
	switch {
	case scope.all:
		return "all"
	case scope.explicit && strings.HasPrefix(scope.spec, "//"):
		return scope.spec
	case scope.explicit && scope.label != "":
		return scope.label
	}
	return display
}

// matchSuffix finds the longest trailing folder path that names a sample
// directory. It lets the demo follow either the process folder or an explicit
// absolute path that sits outside it.
func (d *demo) matchSuffix(dir string) string {
	parts := strings.Split(filepath.ToSlash(dir), "/")
	for n := len(parts); n > 0; n-- {
		candidate := strings.Trim(strings.Join(parts[len(parts)-n:], "/"), "/")
		if candidate == "" {
			continue
		}
		if d.hasPath(candidate) {
			return candidate
		}
	}
	return ""
}

func (d *demo) depotPrefix(spec string) string {
	spec = strings.TrimSuffix(spec, "/...")
	if spec == "//..." || spec == "//"+d.current || strings.Count(spec, "/") == 2 {
		return ""
	}
	client := "//" + d.current + "/"
	if strings.HasPrefix(spec, client) {
		return strings.TrimPrefix(spec, client)
	}
	return depotPrefix(spec)
}

func (d *demo) hasPath(prefix string) bool {
	for _, s := range d.spaces {
		for _, group := range [][]entry{s.files, s.candidates} {
			for _, f := range group {
				if underPrefix(f.Label, prefix) {
					return true
				}
			}
		}
		for _, files := range s.logFiles {
			if anyUnder(files, prefix) {
				return true
			}
		}
	}
	return false
}

func groupFiles(s *sandbox, group string) []string {
	var paths []string
	for _, f := range s.files {
		if f.Group == group {
			paths = append(paths, f.Label)
		}
	}
	return paths
}

func trimEntry(f entry, prefix string) entry {
	f.Label = trimPathPrefix(f.Label, prefix)
	return f
}

func (d *demo) Scope() string { return d.label }
func (d *demo) Detail(_ context.Context, _ section, f entry, _ bool) (string, error) {
	return d.spaces[d.current].patches[f.ID], nil
}
func (d *demo) Apply(_ context.Context, a action) (string, error) {
	s := d.spaces[d.current]
	switch a.Verb {
	case "switch", "save-workspace":
		if d.spaces[a.Value] == nil {
			return "", fmt.Errorf("unknown client %s", a.Value)
		}
		d.current = a.Value
		return "Switched to " + a.Value + " (demo)", nil
	case "edit-description":
		for i, f := range s.changes {
			if f.ID == a.Value {
				s.changes[i].Label = a.Description
				return "Description updated", nil
			}
		}
		return "", fmt.Errorf("unknown changelist %s", a.Value)
	case "new", "move":
		id := a.Value
		if a.Verb == "new" {
			id = strconv.Itoa(d.serial)
			d.serial++
			s.changes = append(s.changes, entry{id, a.Description, "CL " + id, "", "you", false})
		} else if id != "default" && !slices.ContainsFunc(s.changes, func(f entry) bool { return f.ID == id }) {
			return "", fmt.Errorf("unknown pending change %s", id)
		}
		for i, f := range s.files {
			if slices.Contains(a.Files, f.ID) {
				s.files[i].Group = id
			}
		}
		return "Updated changelist " + id, nil
	case "revert":
		s.files = slices.DeleteFunc(s.files, func(f entry) bool { return slices.Contains(a.Files, f.ID) })
	case "reconcile":
		s.candidates = slices.DeleteFunc(s.candidates, func(f entry) bool {
			if !slices.Contains(a.Files, f.ID) {
				return false
			}
			f.Group = "default"
			s.files = append(s.files, f)
			return true
		})
	case "submit":
		var parts, paths, submitted []string
		all := a.Value != "default" || len(a.Files) == 0
		for _, f := range s.files {
			if f.Group != a.Value {
				continue
			}
			if !all && !slices.Contains(a.Files, f.ID) {
				continue
			}
			parts = append(parts, f.Label+"\n"+s.patches[f.ID])
			paths = append(paths, f.Label)
			submitted = append(submitted, f.ID)
		}
		if len(parts) == 0 {
			return "", fmt.Errorf("changelist is empty")
		}
		id, title := a.Value, ""
		if id == "default" {
			id = strconv.Itoa(d.serial)
			d.serial++
			title = a.Description
		} else {
			for _, f := range s.changes {
				if f.ID == id {
					title = f.Label
				}
			}
		}
		s.patches[id] = strings.Join(parts, "\n\n")
		s.logFiles[id] = paths
		s.log = append([]entry{{id, title, "CL " + id, "today", "you", false}}, s.log...)
		s.files = slices.DeleteFunc(s.files, func(f entry) bool { return slices.Contains(submitted, f.ID) })
		if a.Value != "default" {
			s.changes = slices.DeleteFunc(s.changes, func(f entry) bool { return f.ID == a.Value })
		}
		return "Submitted CL " + id, nil
	default:
		return "", fmt.Errorf("unknown action %s", a.Verb)
	}
	return "Updated demo workspace", nil
}

// PullScan merges the demo's opened files and unopened candidates under the
// current scope, mirroring List(opened) and List(local).
func (d *demo) PullScan(_ context.Context) ([]pullRow, error) {
	s := d.spaces[d.current]
	scope := d.pathScope()
	prefix := d.filterPrefix(scope)
	display := ""
	if prefix != "" {
		display = d.matchSuffix(scope.cwd)
	}
	d.label = d.labelFor(scope, display)
	var openedRows, localRows []entry
	for _, v := range s.files {
		if underPrefix(v.Label, prefix) {
			openedRows = append(openedRows, trimEntry(v, display))
		}
	}
	for _, v := range s.candidates {
		if underPrefix(v.Label, prefix) {
			localRows = append(localRows, trimEntry(v, display))
		}
	}
	return mergePullRows(openedRows, localRows), nil
}

// PullApply mirrors the live sequence on the in-memory sandbox: kept
// unopened files move to opened (default changelist), discarded opened
// files are reverted away, discarded unopened files disappear, and the
// sync step is a no-op.
func (d *demo) PullApply(_ context.Context, discard, keep []pullRow) (string, error) {
	s := d.spaces[d.current]
	for _, r := range keep {
		if r.opened {
			continue
		}
		for i, f := range s.candidates {
			if f.ID != r.entry.ID {
				continue
			}
			f.Group = "default"
			s.files = append(s.files, f)
			s.candidates = slices.Delete(s.candidates, i, i+1)
			break
		}
	}
	for _, r := range discard {
		if r.opened {
			s.files = slices.DeleteFunc(s.files, func(f entry) bool { return f.ID == r.entry.ID })
		} else {
			s.candidates = slices.DeleteFunc(s.candidates, func(f entry) bool { return f.ID == r.entry.ID })
		}
	}
	return pullApplySummary(discard, keep), nil
}

func (d *demo) Workspace() string { return d.current }
func (d *demo) Filelog(_ context.Context, f entry) (string, error) {
	if f.Kind == "add" {
		return "This file has no submitted revisions.", nil
	}
	return f.Label + "\n  #1  ·  Initial import", nil
}
