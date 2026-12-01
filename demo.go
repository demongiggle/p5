package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type sandbox struct {
	files, candidates, changes, log []entry
	patches                         map[string]string
}
type demo struct {
	current string
	spaces  map[string]*sandbox
	serial  int
}

func newDemo() *demo {
	d := &demo{"atlas-main", map[string]*sandbox{}, 105}
	for _, name := range []string{"atlas-main", "atlas-release"} {
		s := &sandbox{patches: map[string]string{}}
		d.spaces[name] = s
		s.log = []entry{{"102", "Keep the last successful build", "CL 102", "2026-03-24", "mei"}, {"101", "Document release checks", "CL 101", "2026-03-23", "sam"}}
		s.patches["102"] = "@@ -8,2 +8,2 @@\n-keep = 1\n+keep = 3"
		s.patches["101"] = "Affected files\n  docs/release.md (add)\n\n+Run the smoke tests before tagging."
		if name == "atlas-release" {
			continue
		}
		s.files = []entry{{"cmd/atlas/main.go", "cmd/atlas/main.go", "edit", "default", "text"}, {"docs/build.md", "docs/build.md", "add", "default", "text"}, {"config/release.toml", "config/release.toml", "edit", "103", "text"}}
		s.candidates = []entry{{"scripts/check.sh", "scripts/check.sh", "add", "", "text"}}
		s.changes = []entry{{"103", "Raise the release timeout", "CL 103", "", "you"}}
		s.patches["cmd/atlas/main.go"] = "@@ -12,3 +12,4 @@ func main() {\n cfg := load()\n- start(cfg)\n+ app := newApp(cfg)\n+ app.Run()\n }"
		s.patches["docs/build.md"] = "+# Building Atlas\n+\n+Run go build ./cmd/atlas."
		s.patches["config/release.toml"] = "@@ -2 +2 @@\n-timeout = 10\n+timeout = 30"
		s.patches["scripts/check.sh"] = "+#!/bin/sh\n+go test ./..."
	}
	return d
}
func (d *demo) List(_ context.Context, q query) ([]entry, error) {
	s := d.spaces[d.current]
	switch q.Page {
	case opened:
		var rows []entry
		for _, v := range s.files {
			if q.Change == "" || q.Change == v.Group {
				rows = append(rows, v)
			}
		}
		return rows, nil
	case local:
		return slices.Clone(s.candidates), nil
	case pending:
		return append([]entry{{ID: "default", Label: "Default changelist", Kind: "pending"}}, s.changes...), nil
	case history:
		return slices.Clone(s.log[:min(q.Limit, len(s.log))]), nil
	default:
		var rows []entry
		for _, name := range []string{"atlas-main", "atlas-release"} {
			kind := "client"
			if name == d.current {
				kind = "active"
			}
			rows = append(rows, entry{name, name, kind, "linux", "~/work/" + name})
		}
		return rows, nil
	}
}
func (d *demo) Detail(_ context.Context, _ section, f entry, _ bool) (string, error) {
	return d.spaces[d.current].patches[f.ID], nil
}
func (d *demo) Apply(_ context.Context, a action) (string, error) {
	s := d.spaces[d.current]
	switch a.Verb {
	case "switch":
		if d.spaces[a.Value] == nil {
			return "", fmt.Errorf("unknown client %s", a.Value)
		}
		d.current = a.Value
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
			s.changes = append(s.changes, entry{id, a.Description, "CL " + id, "", "you"})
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
		var parts []string
		for _, f := range s.files {
			if f.Group == a.Value {
				parts = append(parts, f.Label+"\n"+s.patches[f.ID])
			}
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
		s.log = append([]entry{{id, title, "CL " + id, "today", "you"}}, s.log...)
		s.files = slices.DeleteFunc(s.files, func(f entry) bool { return f.Group == a.Value })
		s.changes = slices.DeleteFunc(s.changes, func(f entry) bool { return f.ID == id })
		return "Submitted CL " + id, nil
	default:
		return "", fmt.Errorf("unknown action %s", a.Verb)
	}
	return "Updated demo workspace", nil
}

func (d *demo) Workspace() string { return d.current }
func (d *demo) Filelog(_ context.Context, f entry) (string, error) {
	if f.Kind == "add" {
		return "This file has no submitted revisions.", nil
	}
	return f.Label + "\n  #1  ·  Initial import", nil
}
