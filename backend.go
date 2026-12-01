package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type section int

const (
	opened section = iota
	local
	pending
	history
	workspaces
)

var sections = []string{"Opened", "Local", "Pending", "History", "Workspaces"}

type entry struct{ ID, Label, Kind, Group, Note string }
type query struct {
	Page   section
	Change string
	Limit  int
}
type action struct {
	Verb, Value string
	Files       []string
}
type backend interface {
	List(context.Context, query) ([]entry, error)
	Detail(context.Context, section, entry, bool) (string, error)
	Apply(context.Context, action) (string, error)
}
type live struct{ client string }

func (l *live) run(ctx context.Context, input string, args ...string) (string, error) {
	if l.client != "" {
		args = append([]string{"-c", l.client}, args...)
	}
	cmd := exec.CommandContext(ctx, "p4", args...)
	cmd.Stdin = strings.NewReader(input)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg == "" {
			return "", err
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

type record map[string]any

func (r record) str(key string) string {
	if v := r[key]; v != nil {
		return fmt.Sprint(v)
	}
	return ""
}
func (l *live) records(ctx context.Context, args ...string) ([]record, error) {
	raw, cmdErr := l.run(ctx, "", append([]string{"-ztag", "-Mj"}, args...)...)
	d := json.NewDecoder(strings.NewReader(raw))
	var rows []record
	empty := false
	for {
		var r record
		err := d.Decode(&r)
		if err == io.EOF {
			break
		}
		if err != nil {
			if cmdErr != nil {
				return nil, cmdErr
			}
			return nil, err
		}
		if r.str("severity") != "" {
			if r.str("generic") == "17" && r.str("severity") == "2" {
				empty = true
				continue
			}
			return nil, errors.New(strings.TrimSpace(r.str("data")))
		}
		rows = append(rows, r)
	}
	if empty && cmdErr != nil && strings.TrimSpace(raw) == cmdErr.Error() {
		cmdErr = nil
	}
	return rows, cmdErr
}
func (l *live) one(ctx context.Context, args ...string) (record, error) {
	rs, e := l.records(ctx, args...)
	if e != nil {
		return nil, e
	}
	if len(rs) == 0 {
		return nil, fmt.Errorf("p4 %s returned no records", args[0])
	}
	return rs[len(rs)-1], nil
}
func (l *live) List(ctx context.Context, q query) ([]entry, error) {
	info, e := l.one(ctx, "info")
	if e != nil {
		return nil, e
	}
	client, user := info.str("clientName"), info.str("userName")
	scope := "//" + client + "/..."
	var args []string
	switch q.Page {
	case opened:
		args = []string{"opened"}
		if q.Change != "" {
			args = append(args, "-c", q.Change)
		}
	case local:
		args = []string{"reconcile", "-n", scope}
	case pending:
		args = []string{"changes", "-s", "pending", "-u", user, "-c", client, "-l"}
	case history:
		args = []string{"changes", "-s", "submitted", "-l", "-m", strconv.Itoa(q.Limit), scope}
	case workspaces:
		args = []string{"clients", "-u", user}
	}
	rs, e := l.records(ctx, args...)
	if e != nil {
		return nil, e
	}
	var rows []entry
	if q.Page == pending {
		rows = append(rows, entry{ID: "default", Label: "Default changelist", Kind: "pending"})
	}
	for _, r := range rs {
		var item entry
		switch q.Page {
		case opened, local:
			id := r.str("depotFile")
			if id == "" {
				continue
			}
			path := r.str("clientFile")
			if strings.HasPrefix(path, "//"+client+"/") {
				path = strings.TrimPrefix(path, "//"+client+"/")
			} else if filepath.IsAbs(path) && !strings.HasPrefix(path, "//") {
				if rel, err := filepath.Rel(info.str("clientRoot"), path); err == nil {
					path = rel
				}
			}
			if path == "" {
				path = id
			}
			item = entry{id, path, r.str("action"), r.str("change"), r.str("type")}
		case pending, history:
			id := r.str("change")
			if id == "" {
				continue
			}
			ts, _ := strconv.ParseInt(r.str("time"), 10, 64)
			item = entry{id, strings.TrimSpace(r.str("desc")), "CL " + id, time.Unix(ts, 0).Format("2006-01-02"), r.str("user")}
		case workspaces:
			id := r.str("client")
			if id == "" {
				continue
			}
			kind := "client"
			if id == client {
				kind = "active"
			}
			item = entry{id, id, kind, r.str("Host"), r.str("Root")}
		}
		rows = append(rows, item)
	}
	if q.Page == opened || q.Page == local {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Group != rows[j].Group {
				return rows[i].Group < rows[j].Group
			}
			return rows[i].Label < rows[j].Label
		})
	}
	return rows, nil
}
func (l *live) Detail(ctx context.Context, page section, f entry, ignore bool) (string, error) {
	diff := "-du"
	if ignore {
		diff = "-duw"
	}
	if page == history {
		return l.run(ctx, "", "describe", diff, f.ID)
	}
	switch f.Kind {
	case "add", "move/add", "delete", "move/delete":
		var body string
		var err error
		prefix := "+"
		if strings.Contains(f.Kind, "delete") {
			prefix = "-"
			body, err = l.run(ctx, "", "print", "-q", f.ID+"#have")
		} else {
			var m record
			m, err = l.one(ctx, "where", f.ID)
			if err == nil {
				path := m.str("path")
				var st os.FileInfo
				st, err = os.Lstat(path)
				if err == nil {
					switch {
					case st.Mode()&os.ModeSymlink != 0:
						body, err = os.Readlink(path)
					case !st.Mode().IsRegular():
						return "", errors.New("Preview requires a regular file")
					case st.Size() > 2<<20:
						return "File exceeds the 2 MiB preview limit.", nil
					default:
						var b []byte
						b, err = os.ReadFile(path)
						body = string(b)
					}
				}
			}
		}
		if err != nil {
			return "", err
		}
		if strings.ContainsRune(body, 0) {
			return "Binary file", nil
		}
		if body == "" {
			return "(empty file)", nil
		}
		return prefix + strings.ReplaceAll(strings.TrimSuffix(body, "\n"), "\n", "\n"+prefix), nil
	default:
		return l.run(ctx, "", "diff", "-f", diff, f.ID)
	}
}
func (l *live) Apply(ctx context.Context, a action) (string, error) {
	switch a.Verb {
	case "switch":
		l.client = a.Value
		return "Active for this session: " + a.Value, nil
	case "new":
		desc := strings.ReplaceAll(strings.TrimSpace(a.Value), "\n", "\n\t")
		if desc == "" {
			return "", errors.New("description required")
		}
		form := "Change: new\nDescription:\n\t" + desc + "\n"
		out, e := l.run(ctx, form, "change", "-i")
		if e != nil || len(a.Files) == 0 {
			return out, e
		}
		fields := strings.Fields(out)
		if len(fields) < 2 {
			return "", fmt.Errorf("unexpected change response: %s", out)
		}
		if _, e := strconv.Atoi(fields[1]); e != nil {
			return "", fmt.Errorf("unexpected change response: %s", out)
		}
		_, e = l.Apply(ctx, action{"move", fields[1], a.Files})
		if e != nil {
			return "", fmt.Errorf("%s; moving files: %w", strings.TrimSpace(out), e)
		}
		return out, nil
	case "move":
		return l.run(ctx, "", append([]string{"reopen", "-c", a.Value}, a.Files...)...)
	case "submit":
		if a.Value == "default" {
			return l.run(ctx, "", "submit", "-d", a.Files[0])
		}
		return l.run(ctx, "", "submit", "-c", a.Value)
	case "reconcile", "revert":
		return l.run(ctx, "", append([]string{a.Verb}, a.Files...)...)
	}
	return "", fmt.Errorf("unknown action %q", a.Verb)
}
