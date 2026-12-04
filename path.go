package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// pathScope is the directory a command works in. Commands default to the
// process working directory; --all (or an explicit path) widens or moves it.
type pathScope struct {
	cwd      string // absolute working directory used for display paths
	root     string // absolute local directory or file, empty for depot/all
	spec     string // Perforce file specification passed to p4
	label    string // short path shown in the dashboard header
	all      bool
	explicit bool
}

// newPathScope resolves raw to a scope rooted at the current directory.
func newPathScope(raw string, all bool) (pathScope, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return pathScope{}, err
	}
	s := pathScope{cwd: cwd}
	if all {
		if strings.TrimSpace(raw) != "" {
			return s, fmt.Errorf("--all cannot be combined with a path")
		}
		s.all = true
		s.label = "all"
		return s, nil
	}

	raw = strings.TrimSpace(raw)
	if raw == "" || filepath.Clean(raw) == "." {
		// A bare command is scoped to the directory it was run in. p4 accepts
		// local paths as file specifications, so this stays correct even when
		// the workspace has several view mappings.
		s.root = cwd
		s.spec = filepath.Join(cwd, "...")
		return s, nil
	}

	if strings.HasPrefix(raw, "//") {
		s.spec = raw
		if !strings.ContainsAny(raw, "*@#") && !strings.HasSuffix(raw, "...") {
			s.spec = strings.TrimRight(raw, "/") + "/..."
		}
		s.label = raw
		s.explicit = true
		return s, nil
	}

	abs, err := filepath.Abs(raw)
	if err != nil {
		return s, err
	}
	abs = filepath.Clean(abs)
	root := strings.TrimSuffix(abs, string(filepath.Separator)+"...")

	info, statErr := os.Stat(root)
	directory := statErr != nil || info.IsDir()
	if directory {
		s.spec = filepath.Join(root, "...")
	} else {
		s.spec = root
	}
	s.root = root
	s.label = relativeLabel(cwd, root)
	if s.label == "." {
		s.label = ""
	}
	s.explicit = true
	return s, nil
}

// defaultPathScope is the scope used by backends constructed without one.
func defaultPathScope() pathScope {
	s, err := newPathScope("", false)
	if err != nil {
		return pathScope{all: true}
	}
	return s
}

func relativeLabel(cwd, root string) string {
	rel, err := filepath.Rel(cwd, root)
	if err != nil {
		return filepath.ToSlash(root)
	}
	if rel == "." {
		return "."
	}
	return filepath.ToSlash(rel)
}

func isOutside(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// canonical resolves symlinks so logical cwd paths and p4's physical client
// root compare correctly. If the leaf does not exist yet, resolve its parent
// and rebuild the path so a symlinked ancestor still maps.
func canonical(path string) string {
	if path == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	dir := filepath.Dir(path)
	if dir == path {
		return path
	}
	return filepath.Join(canonical(dir), filepath.Base(path))
}

// depotPrefix strips the depot/client root from a //... file specification.
func depotPrefix(spec string) string {
	spec = strings.TrimSuffix(spec, "/...")
	spec = strings.TrimPrefix(spec, "//")
	if i := strings.IndexByte(spec, '/'); i >= 0 {
		return spec[i+1:]
	}
	return spec
}

// underPrefix reports whether a workspace-relative path belongs to prefix.
func underPrefix(path, prefix string) bool {
	if prefix == "" {
		return true
	}
	path = strings.TrimPrefix(filepath.ToSlash(path), "./")
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func trimPathPrefix(path, prefix string) string {
	if prefix == "" {
		return path
	}
	path = filepath.ToSlash(path)
	if strings.HasPrefix(path, prefix+"/") {
		return strings.TrimPrefix(path, prefix+"/")
	}
	return path
}

func anyUnder(paths []string, prefix string) bool {
	if prefix == "" {
		return true
	}
	for _, p := range paths {
		if underPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// directArgs applies p5's path-aware defaults while leaving Perforce's own
// options untouched. Commands that need a file take the current directory when
// no file is supplied; commands that take file arguments never gain one.
func directArgs(cmd string, args []string) []string {
	switch cmd {
	case "diff":
		args = append([]string{"-du"}, args...)
		args = expandDirectories(cmd, args)
		if !hasPathOperand(cmd, args) {
			args = append(args, "...")
		}
	case "filelog":
		args = append([]string{"-l"}, args...)
	case "sync":
		args = expandDirectories(cmd, args)
		if !hasPathOperand(cmd, args) {
			args = append(args, "...")
		}
	}
	return args
}

func expandDirectories(cmd string, args []string) []string {
	out := make([]string, 0, len(args))
	expectValue, stop := false, false
	for _, arg := range args {
		switch {
		case stop:
			out = append(out, expandDirectory(arg))
		case expectValue:
			out = append(out, arg)
			expectValue = false
		case arg == "--":
			out = append(out, arg)
			stop = true
		case takesValue(cmd, arg):
			out = append(out, arg)
			expectValue = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			out = append(out, arg)
		default:
			out = append(out, expandDirectory(arg))
		}
	}
	return out
}

func expandDirectory(arg string) string {
	if strings.ContainsAny(arg, "#@*%") || strings.HasSuffix(arg, "/...") {
		return arg
	}
	if info, err := os.Stat(arg); err == nil && info.IsDir() {
		return filepath.ToSlash(filepath.Join(filepath.Clean(arg), "..."))
	}
	return arg
}

// hasPathOperand reports whether args contain a file argument rather than only
// options and their values.
func hasPathOperand(cmd string, args []string) bool {
	expectValue, stop := false, false
	for _, arg := range args {
		switch {
		case stop:
			return true
		case expectValue:
			expectValue = false
		case arg == "--":
			stop = true
		case takesValue(cmd, arg):
			expectValue = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			// option
		default:
			return true
		}
	}
	return false
}

func takesValue(cmd, arg string) bool {
	if cmd != "sync" {
		return false
	}
	switch arg {
	case "-m", "-j", "-b":
		return true
	}
	return false
}
