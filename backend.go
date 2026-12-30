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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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

// entry is one displayed row. unchanged marks an opened file whose
// workspace content is identical to its depot revision (see List): it is
// opened in Perforce but not really modified.
type entry struct {
	ID, Label, Kind, Group, Note string
	unchanged                    bool
}

// displayNote is the note column for a row: the file type, plus
// "unchanged" for opened-but-identical files.
func displayNote(f entry) string {
	if !f.unchanged {
		return f.Note
	}
	if f.Note == "" {
		return "unchanged"
	}
	return f.Note + " · unchanged"
}

func countUnchanged(rows []entry) int {
	n := 0
	for _, f := range rows {
		if f.unchanged {
			n++
		}
	}
	return n
}

// flagUnchanged marks rows that p4 diff -sr reported as identical to the
// depot. Only edit/integrate rows can be identical; add and delete actions
// are changes by definition, whatever the workspace file holds.
func flagUnchanged(rows []entry, same map[string]bool) {
	for i := range rows {
		if (rows[i].Kind == "edit" || rows[i].Kind == "integrate") && same[rows[i].ID] {
			rows[i].unchanged = true
		}
	}
}

type query struct {
	Page   section
	Change string
	Limit  int
}
type action struct {
	Verb, Value, Description string
	Files                    []string
}
type backend interface {
	workspaces(context.Context, string) (workspaceList, error)
	Workspace() string
	Filelog(context.Context, entry) (string, error)
	List(context.Context, query) ([]entry, error)
	Detail(context.Context, section, entry, bool) (string, error)
	Apply(context.Context, action) (string, error)
	PullScan(context.Context) ([]pullRow, error)
	PullApply(context.Context, []pullRow, []pullRow) (string, error)
}
type live struct {
	mu                    sync.Mutex
	client, active, label string
	path                  *pathScope
}

func (l *live) Workspace() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active
}
func (l *live) Scope() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.label
}

func (l *live) getClient() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client
}

func (l *live) setClient(v string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.client = v
}

func (l *live) setActiveLabel(active, label string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active = active
	l.label = label
}
func (l *live) Filelog(ctx context.Context, f entry) (string, error) {
	body, err := l.preview(ctx, "filelog", "-l", "-m", "100", f.ID)
	return replacePath(body, f), err
}

// replacePath keeps displayed diff and filelog headers relative to the scope.
// Only header lines are rewritten so file contents stay untouched.
func replacePath(body string, f entry) string {
	if f.ID == "" || f.Label == "" || f.ID == f.Label {
		return body
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, f.ID) ||
			strings.HasPrefix(line, "==== ") ||
			strings.HasPrefix(line, "--- ") ||
			strings.HasPrefix(line, "+++ ") ||
			strings.HasPrefix(line, "... "+f.ID) {
			lines[i] = strings.ReplaceAll(line, f.ID, f.Label)
		}
	}
	return strings.Join(lines, "\n")
}

const previewLimit = 512 << 10

// Keep draining p4 output after the preview fills so the subprocess can exit.
type previewBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *previewBuffer) String() string { return b.buf.String() }
func (b *previewBuffer) Write(p []byte) (int, error) {
	n := min(previewLimit-b.buf.Len(), len(p))
	if n < len(p) {
		b.truncated = true
	}
	_, err := b.buf.Write(p[:n])
	return len(p), err
}
func (l *live) preview(ctx context.Context, args ...string) (string, error) {
	var out previewBuffer
	err := l.execute(ctx, "", &out, args...)
	body := out.String()
	if out.truncated {
		body += "\n… preview truncated at 512 KiB"
	}
	return body, err
}
func (l *live) run(ctx context.Context, input string, args ...string) (string, error) {
	var out bytes.Buffer
	err := l.execute(ctx, input, &out, args...)
	return out.String(), err
}
func (l *live) execute(ctx context.Context, input string, out interface {
	io.Writer
	String() string
}, args ...string) error {
	// `p4 diff` honors P4DIFF by running an external diff program instead of
	// the built-in one. Inside the dashboard that program's stdout is captured
	// and its stdin is a pipe, so a graphical or otherwise interactive diff
	// tool (meld, vimdiff, ...) opens hidden behind the alt-screen and waits
	// forever — the preview looks stuck on "Working…". Drop P4DIFF so previews
	// always use p4's built-in diff; `p5 diff` at a terminal still honors it.
	// records() prepends -ztag/-Mj, so diff is not necessarily args[0].
	// Stripping P4DIFF for a non-diff command that merely mentions a file
	// named "diff" is harmless: only diff consults it.
	builtinDiff := slices.Contains(args, "diff")
	if c := l.getClient(); c != "" {
		args = append([]string{"-c", c}, args...)
	}
	cmd := exec.CommandContext(ctx, "p4", args...)
	if builtinDiff {
		cmd.Env = envWithoutP4Diff(os.Environ())
	}
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	err := cmd.Run()
	// Some p4 commands, including set on Linux, report a client error but exit zero.
	if err != nil || strings.HasPrefix(stderr.String(), "Perforce client error:") {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg == "" {
			return err
		}
		return errors.New(msg)
	}
	return nil
}

// envWithoutP4Diff removes P4DIFF from an environment slice.
func envWithoutP4Diff(env []string) []string {
	out := make([]string, 0, len(env))
	for _, v := range env {
		if !strings.HasPrefix(v, "P4DIFF=") {
			out = append(out, v)
		}
	}
	return out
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
	if q.Page == workspaces {
		list, err := l.workspaces(ctx, "")
		l.setActiveLabel(list.current, "")
		return list.entries(), err
	}
	info, e := l.one(ctx, "info")
	if e != nil {
		return nil, e
	}
	client, user := info.str("clientName"), info.str("userName")
	scope, e := l.scopeFor(info)
	if e != nil {
		return nil, e
	}
	l.setActiveLabel(client, l.scopeLabel(info, scope))
	root := info.str("clientRoot")
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	var args []string
	switch q.Page {
	case opened:
		args = []string{"opened"}
		if q.Change != "" {
			args = append(args, "-c", q.Change)
		}
	case local:
		args = []string{"reconcile", "-n"}
	case pending:
		args = []string{"changes", "-s", "pending", "-u", user, "-c", client, "-l"}
	case history:
		args = []string{"changes", "-s", "submitted", "-l", "-m", strconv.Itoa(q.Limit)}
	}
	spec := l.pathSpec(client, scope, q.Page)
	if spec != "" {
		args = append(args, spec)
	}
	rs, e := l.records(ctx, args...)
	if e != nil {
		return nil, e
	}
	var rows []entry
	if q.Page == pending && l.hasDefault(ctx, scope) {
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
			path := localPath(root, client, scope, r, id)
			item = entry{id, path, r.str("action"), r.str("change"), r.str("type"), false}
		case pending, history:
			id := r.str("change")
			if id == "" {
				continue
			}
			ts, _ := strconv.ParseInt(r.str("time"), 10, 64)
			item = entry{id, strings.TrimSpace(r.str("desc")), "CL " + id, time.Unix(ts, 0).Format("2006-01-02"), r.str("user"), false}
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
	if q.Page == opened && len(rows) > 0 {
		l.markUnchanged(ctx, rows, spec)
	}
	return rows, nil
}

// markUnchanged flags opened rows identical to their depot revision, as
// reported by `p4 diff -sr`, so the Opened view shows which opened files
// are really modified. The spec matches the opened query ("" means the
// whole client); a changelist-filtered list intersects by file ID. If the
// check fails, rows stay unflagged rather than losing the opened list.
func (l *live) markUnchanged(ctx context.Context, rows []entry, spec string) {
	args := []string{"diff", "-sr"}
	if spec != "" {
		args = append(args, spec)
	}
	rs, err := l.records(ctx, args...)
	if err != nil {
		return
	}
	same := map[string]bool{}
	for _, r := range rs {
		if id := r.str("depotFile"); id != "" {
			same[id] = true
		}
	}
	flagUnchanged(rows, same)
}

func (l *live) scopeFor(info record) (pathScope, error) {
	scope := defaultPathScope()
	if l.path != nil {
		scope = *l.path
	}
	if scope.all || strings.HasPrefix(scope.spec, "//") {
		return scope, nil
	}
	root := info.str("clientRoot")
	if root == "" {
		return scope, nil
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if rel, err := filepath.Rel(canonical(root), canonical(scope.root)); err != nil || isOutside(rel) {
		label := scope.label
		if label == "" || label == "." {
			label = scope.cwd
		}
		return scope, fmt.Errorf("current path %s is not inside workspace %s (%s); use --all to ignore the workspace", label, info.str("clientName"), root)
	}
	return scope, nil
}

// pathSpec returns the Perforce file argument for the current view. The whole
// workspace keeps the old client-scoped behavior; every other view is anchored
// at the path the command was run from.
func (l *live) pathSpec(client string, scope pathScope, page section) string {
	if !scope.all {
		return scope.spec
	}
	if page == local || page == history {
		return "//" + client + "/..."
	}
	return ""
}

func (l *live) hasDefault(ctx context.Context, scope pathScope) bool {
	if scope.all {
		return true
	}
	rs, err := l.records(ctx, "opened", "-c", "default", scope.spec)
	return err == nil && len(rs) > 0
}

func (l *live) scopeLabel(info record, scope pathScope) string {
	switch {
	case scope.all:
		return "all"
	case scope.explicit && scope.label != "":
		return scope.label
	}
	root := info.str("clientRoot")
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		if rel, err := filepath.Rel(canonical(root), canonical(scope.cwd)); err == nil && !isOutside(rel) && rel != "." {
			return filepath.ToSlash(rel)
		}
	}
	return ""
}

// localPath renders a client record relative to the command's scope. A scoped
// command shows paths from the directory it was run in; --all shows paths from
// the workspace root, matching the previous behavior.
func localPath(root, client string, scope pathScope, r record, depot string) string {
	path := r.str("clientFile")
	abs := ""
	if strings.HasPrefix(path, "//"+client+"/") {
		rel := strings.TrimPrefix(path, "//"+client+"/")
		if root != "" {
			abs = filepath.Join(root, rel)
		} else {
			path = rel
		}
	} else if filepath.IsAbs(path) && !strings.HasPrefix(path, "//") {
		abs = path
	} else if strings.HasPrefix(depot, "//"+client+"/") && root != "" {
		abs = filepath.Join(root, strings.TrimPrefix(depot, "//"+client+"/"))
	}
	if abs != "" {
		base := canonical(scope.cwd)
		if scope.all && root != "" {
			base = canonical(root)
		}
		if rel, err := filepath.Rel(base, canonical(abs)); err == nil {
			path = rel
		}
	}
	if path == "" {
		path = depot
	}
	return filepath.ToSlash(path)
}

func (l *live) Detail(ctx context.Context, page section, f entry, ignore bool) (string, error) {
	diff := "-du"
	if ignore {
		diff = "-duw"
	}
	if page == history {
		// A changelist has no single local path, so keep its full description.
		return l.preview(ctx, "describe", diff, f.ID)
	}
	switch f.Kind {
	case "add", "move/add", "delete", "move/delete":
		var body string
		var err error
		prefix := "+"
		if strings.Contains(f.Kind, "delete") {
			prefix = "-"
			body, err = l.preview(ctx, "print", "-q", f.ID+"#have")
		} else {
			mapping, e := l.one(ctx, "where", f.ID)
			if e != nil {
				return "", e
			}
			body, err = localPreview(mapping.str("path"))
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
		body, err := l.preview(ctx, "diff", "-f", diff, f.ID)
		if err == nil && strings.TrimSpace(body) == "" {
			if ignore {
				return "(no changes ignoring whitespace)", nil
			}
			return "(no changes — identical to the depot revision)", nil
		}
		return replacePath(body, f), err
	}
}
func (l *live) Apply(ctx context.Context, a action) (string, error) {
	switch a.Verb {
	case "save-workspace":
		if _, err := l.run(ctx, "", "set", "P4CLIENT="+a.Value); err != nil {
			return "", err
		}
		info, err := l.one(ctx, "info")
		if err != nil {
			return "Saved P4CLIENT=" + a.Value + "; could not check active workspace: " + err.Error(), nil
		}
		if current := info.str("clientName"); current != a.Value {
			return "Saved P4CLIENT=" + a.Value + "; active workspace is " + current + " (check P4CONFIG or your environment)", nil
		}
		return "Switched to " + a.Value, nil
	case "switch":
		l.setClient(a.Value)
		return "Active for this session: " + a.Value, nil
	case "new":
		desc := strings.ReplaceAll(strings.TrimSpace(a.Description), "\n", "\n\t")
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
		_, e = l.Apply(ctx, action{Verb: "move", Value: fields[1], Files: a.Files})
		if e != nil {
			return "", fmt.Errorf("%s; moving files: %w", strings.TrimSpace(out), e)
		}
		return out, nil
	case "edit-description":
		spec, err := l.run(ctx, "", "change", "-o", a.Value)
		if err != nil {
			return "", err
		}
		lines := strings.Split(spec, "\n")
		for i, v := range lines {
			if v == "Description:" {
				end := i + 1
				for end < len(lines) && (strings.HasPrefix(lines[end], "\t") || strings.HasPrefix(lines[end], " ")) {
					end++
				}
				lines[i] = "Description:\n\t" + strings.ReplaceAll(a.Description, "\n", "\n\t")
				return l.run(ctx, strings.Join(append(lines[:i+1], lines[end:]...), "\n"), "change", "-i")
			}
		}
		return "", errors.New("change form has no Description field")
	case "move":
		return l.run(ctx, "", append([]string{"reopen", "-c", a.Value}, a.Files...)...)
	case "submit":
		if a.Value == "default" {
			args := []string{"submit", "-d", a.Description}
			if len(a.Files) > 0 {
				args = append(args, a.Files...)
			}
			return l.run(ctx, "", args...)
		}
		return l.run(ctx, "", "submit", "-c", a.Value)
	case "reconcile", "revert":
		return l.run(ctx, "", append([]string{a.Verb}, a.Files...)...)
	}
	return "", fmt.Errorf("unknown action %q", a.Verb)
}

// PullScan merges opened files with unopened local changes under the scope
// this backend was constructed with (for `p5 pull`, always the cwd).
func (l *live) PullScan(ctx context.Context) ([]pullRow, error) {
	openedRows, err := l.List(ctx, query{Page: opened, Limit: 100})
	if err != nil {
		return nil, err
	}
	localRows, err := l.List(ctx, query{Page: local, Limit: 100})
	if err != nil {
		return nil, err
	}
	return mergePullRows(openedRows, localRows), nil
}

// PullApply carries out a `p5 pull` decision as a strict sequence, stopping
// at the first failure with a summary of the steps already completed:
//
//  1. Open kept unopened files so they survive as opened changes.
//  2. Revert discarded opened files.
//  3. Remove discarded unopened local files (sync then restores depot
//     revisions, including files deleted locally).
//  4. Sync the whole scope to the depot head. Kept opened files are skipped
//     by sync, per Perforce semantics; they are never auto-resolved.
func (l *live) PullApply(ctx context.Context, discard, keep []pullRow) (string, error) {
	info, err := l.one(ctx, "info")
	if err != nil {
		return "", err
	}
	scope, err := l.scopeFor(info)
	if err != nil {
		return "", err
	}

	var done []string

	// 1. Keep-open first, while the content is still on disk.
	var keepIDs []string
	for _, r := range keep {
		if !r.opened {
			keepIDs = append(keepIDs, r.entry.ID)
		}
	}
	for _, batch := range pullIDBatches(keepIDs) {
		if _, e := l.run(ctx, "", append([]string{"reconcile"}, batch...)...); e != nil {
			return strings.Join(done, "; "), fmt.Errorf("open kept files failed: %w", e)
		}
	}
	if len(keepIDs) > 0 {
		done = append(done, fmt.Sprintf("Opened %d kept file(s)", len(keepIDs)))
	}

	// 2. Revert discarded opened files.
	var discardOpened []pullRow
	var revertIDs []string
	for _, r := range discard {
		if r.opened {
			discardOpened = append(discardOpened, r)
			revertIDs = append(revertIDs, r.entry.ID)
		}
	}
	for _, batch := range pullIDBatches(revertIDs) {
		if _, e := l.run(ctx, "", append([]string{"revert"}, batch...)...); e != nil {
			return strings.Join(done, "; "), fmt.Errorf("revert failed: %w", e)
		}
	}
	// Reverting an add can leave the local file behind; remove any leftover
	// so the discard is complete and sync does not see a stray local add.
	for _, r := range discardOpened {
		if r.entry.Kind == "add" || r.entry.Kind == "move/add" || r.entry.Kind == "branch" {
			if e := l.removePullFile(ctx, scope, r.entry.ID); e != nil {
				return strings.Join(done, "; "), fmt.Errorf("remove reverted add %s failed: %w", r.entry.Label, e)
			}
		}
	}
	if len(revertIDs) > 0 {
		done = append(done, fmt.Sprintf("Reverted %d opened file(s)", len(revertIDs)))
	}

	// 3. Remove discarded unopened local files. Delete-kind rows are already
	// gone from disk; sync below restores them at head.
	removed := 0
	for _, r := range discard {
		if r.opened || isDeleteKind(r.entry.Kind) {
			continue
		}
		if e := l.removePullFile(ctx, scope, r.entry.ID); e != nil {
			return strings.Join(done, "; "), fmt.Errorf("remove discarded file %s failed: %w", r.entry.Label, e)
		}
		removed++
	}
	if removed > 0 {
		done = append(done, fmt.Sprintf("Removed %d unopened file(s)", removed))
	}

	// 4. Sync the scope to latest.
	spec := scope.spec
	if spec == "" {
		spec = defaultPathScope().spec
	}
	if _, e := l.run(ctx, "", "sync", spec); e != nil {
		return strings.Join(done, "; "), fmt.Errorf("sync failed: %w", e)
	}
	return pullApplySummary(discard, keep), nil
}

// removePullFile deletes the local file mapped to id, refusing any path that
// resolves outside the pull scope root.
func (l *live) removePullFile(ctx context.Context, scope pathScope, id string) error {
	mapping, err := l.one(ctx, "where", id)
	if err != nil {
		return err
	}
	root := scope.root
	if root == "" {
		root = scope.cwd
	}
	path, err := pullRemovablePath(root, mapping.str("path"))
	if err != nil {
		return err
	}
	if e := os.Remove(path); e != nil && !os.IsNotExist(e) {
		return e
	}
	return nil
}

// pullRemovablePath verifies local is inside root and returns the path to
// remove. The parent directory is canonicalized but the leaf name is kept,
// so a symlinked file is unlinked itself rather than its target.
func pullRemovablePath(root, local string) (string, error) {
	if local == "" {
		return "", errors.New("p4 where returned no local path")
	}
	abs := local
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	candidate := filepath.Join(canonical(filepath.Dir(abs)), filepath.Base(abs))
	rel, err := filepath.Rel(canonical(root), candidate)
	if err != nil || isOutside(rel) || rel == "." {
		return "", fmt.Errorf("refusing to remove %s outside %s", local, root)
	}
	return candidate, nil
}

func localPreview(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return os.Readlink(path)
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("preview requires a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	contents, err := io.ReadAll(io.LimitReader(f, previewLimit+1))
	if len(contents) > previewLimit {
		return string(contents[:previewLimit]) + "\n… preview truncated at 512 KiB", err
	}
	return string(contents), err
}
