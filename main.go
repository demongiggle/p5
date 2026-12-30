package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/termenv"
)

const usage = `p5  ·  Perforce workbench

  p5 [--demo] [--color] [--plain] [status | local | change | submit | changes | ws]
  p5 [status|local] [-a] [PATH]       Files under PATH (default: current folder)
  p5 ws [-u USER | --user USER] [--no-tui]   List and switch workspaces
  p5 change [-a] [PATH]              Browse pending changelists
  p5 change CL [-a] [PATH]          Review files in a pending changelist
  p5 submit -c CL [-a] [PATH]       Open the submission review for CL
  p5 changes -m LIMIT [-a] [PATH]   Browse submitted changes that touch PATH
  p5 diff [files...]                Print a unified working diff
  p5 filelog FILE                   Print revision history
  p5 add|edit|delete|revert FILE... Open or revert specific files
  p5 sync [-n] [path...]            Sync files, or preview with -n
  p5 pull                           Sync this folder to latest; choose changes to keep
  p5 update                         Install the latest stable p5 release
  p5 --version                      Print the installed version

With no command, open the workspace dashboard. Tab switches views and ? shows
the active keys. File views follow the current folder; pass PATH to narrow them
or -a/--all to cover the whole workspace. -p/--path is the flag form of PATH.
Use --demo (or --dummy-data) for an isolated sample session. --color enables
dashboard colors even when NO_COLOR is set.
--plain (or --no-tui) prints the initial list. Piped output also uses plain mode.
Direct file commands use the live p4 CLI and accept its native options.
Delete and revert ask for confirmation. Pass -y to run them unattended.
`

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
func line(s string) string { return strings.Join(strings.Fields(safe(s)), " ") }

func direct(ctx context.Context, cmd string, args []string) error {
	if cmd == "delete" || cmd == "revert" {
		yes := slices.Contains(args, "-y")
		args = slices.DeleteFunc(args, func(s string) bool { return s == "-y" })
		if !yes {
			fmt.Fprintf(os.Stderr, "Run p4 %s %s? [y/N] ", cmd, line(strings.Join(args, " ")))
			reply, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if !strings.EqualFold(strings.TrimSpace(reply), "y") {
				return errors.New("cancelled")
			}
		}
	}
	args = directArgs(cmd, args)
	c := exec.CommandContext(ctx, "p4", append([]string{cmd}, args...)...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

func scopeFlags(fs *flag.FlagSet, path *string, all *bool) {
	fs.StringVar(path, "p", "", "path scope")
	fs.StringVar(path, "path", "", "path scope")
	fs.BoolVar(all, "a", false, "whole workspace")
	fs.BoolVar(all, "all", false, "whole workspace")
}

// optionsFirst lets dashboard flags appear before or after positional paths,
// which the standard flag package would otherwise stop parsing at.
func optionsFirst(cmd string, args []string) []string {
	takesValue := map[string]bool{}
	switch cmd {
	case "status", "opened", "local":
		takesValue["-p"], takesValue["--path"] = true, true
	case "change", "submit":
		takesValue["-c"], takesValue["-p"], takesValue["--path"] = true, true, true
	case "changes":
		takesValue["-m"], takesValue["-p"], takesValue["--path"] = true, true, true
	case "ws":
		takesValue["-u"], takesValue["--user"] = true, true
	default:
		return args
	}
	var flags, rest []string
	stop := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case stop:
			rest = append(rest, arg)
		case arg == "--":
			flags = append(flags, arg)
			stop = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			flags = append(flags, arg)
			if takesValue[arg] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		default:
			rest = append(rest, arg)
		}
	}
	return append(flags, rest...)
}

func run(ctx context.Context, args []string, out io.Writer) error {
	var sample, plain, table, forceColor, all bool
	var owner, pathArg string
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool {
		switch s {
		case "--demo", "--dummy-data":
			sample = true
		case "--color":
			forceColor = true
		case "--no-tui":
			table = true
		case "--plain":
			plain = true
		default:
			return false
		}
		return true
	})
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") || slices.Equal(args, []string{"help"}) {
		fmt.Fprint(out, usage)
		return nil
	}
	// A leading -a/--all widens the default command, like `p5 status -a`.
	leadingAll := false
	if len(args) > 0 && (args[0] == "-a" || args[0] == "--all") {
		leadingAll = true
		args = args[1:]
	}
	cmd := "status"
	if len(args) > 0 && args[0] != "-p" && args[0] != "--path" && !strings.HasPrefix(args[0], "--path=") {
		cmd, args = args[0], args[1:]
	}
	q := query{Limit: 100}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch cmd {
	case "--version":
		if len(args) != 0 {
			return errors.New("p5 --version takes no arguments")
		}
		fmt.Fprintln(out, "p5", installedVersion())
		return nil
	case "update":
		if len(args) != 0 {
			return errors.New("usage: p5 update")
		}
		if sample {
			return errors.New("run p5 update outside demo mode to update the executable")
		}
		return selfUpdate(ctx, out)
	case "status", "opened":
		q.Page = opened
		scopeFlags(fs, &pathArg, &all)
	case "local":
		q.Page = local
		scopeFlags(fs, &pathArg, &all)
	case "change", "submit":
		q.Page = pending
		fs.StringVar(&q.Change, "c", "", "pending change")
		scopeFlags(fs, &pathArg, &all)
	case "changes":
		q.Page = history
		fs.IntVar(&q.Limit, "m", 100, "history limit")
		scopeFlags(fs, &pathArg, &all)
	case "ws":
		q.Page = workspaces
		fs.StringVar(&owner, "u", "", "workspace owner")
		fs.StringVar(&owner, "user", "", "workspace owner")
	case "pull":
		if len(args) != 0 {
			return errors.New("usage: p5 pull")
		}
		q.Page = opened
	case "diff", "filelog", "edit", "add", "delete", "revert", "sync":
		if sample {
			return errors.New("direct file commands require live mode; use p5 --demo to try file actions interactively")
		}
		return direct(ctx, cmd, args)
	default:
		return fmt.Errorf("unknown command %q; run p5 --help", cmd)
	}
	if err := fs.Parse(optionsFirst(cmd, args)); err != nil {
		return err
	}
	all = all || leadingAll
	rest := fs.Args()
	if cmd == "ws" {
		if len(rest) != 0 {
			return fmt.Errorf("unexpected arguments: %v", rest)
		}
	} else if cmd == "change" && q.Change == "" && len(rest) > 0 {
		q.Change, rest = rest[0], rest[1:]
	}
	if len(rest) > 1 {
		return fmt.Errorf("expected at most one path, got %v", rest)
	}
	if len(rest) == 1 {
		if pathArg != "" {
			return errors.New("path specified twice")
		}
		pathArg = rest[0]
	}
	if q.Change != "" {
		if !validChange(q.Change) {
			return errors.New("expected a changelist number or default")
		}
		q.Page = opened
	}
	if q.Limit < 1 {
		return errors.New("history limit must be positive")
	}
	scope, err := newPathScope(pathArg, all)
	if err != nil {
		return err
	}
	var b backend = &live{path: &scope}
	if sample {
		d := newDemo()
		d.path = &scope
		b = d
	}
	if cmd == "pull" {
		// pull always covers the current folder recursively; a leading -a
		// consumed above is ignored rather than widening the scope.
		s, err := newPathScope("", false)
		if err != nil {
			return err
		}
		scope = s
		if sample {
			d := newDemo()
			d.path = &scope
			b = d
		} else {
			b = &live{path: &scope}
		}
	}
	if plain || table || !term.IsTerminal(os.Stdout.Fd()) || !term.IsTerminal(os.Stdin.Fd()) {
		if cmd == "pull" {
			rows, err := b.PullScan(ctx)
			if err != nil {
				return err
			}
			for _, r := range rows {
				fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", line(r.entry.Kind), line(r.entry.Label), line(pullDisplayGroup(r)), line(displayNote(r.entry)))
			}
			return nil
		}
		if cmd == "ws" {
			list, err := b.workspaces(ctx, owner)
			if err != nil {
				return err
			}
			return list.write(out, !table)
		}
		rows, err := b.List(ctx, q)
		if err != nil {
			return err
		}
		for _, f := range rows {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", line(f.Kind), line(f.Label), line(f.Group), line(displayNote(f)))
		}
		return nil
	}
	if forceColor {
		profile := termenv.ColorProfile()
		if profile == termenv.Ascii {
			profile = termenv.ANSI
		}
		lipgloss.SetColorProfile(profile)
	}
	if cmd == "pull" {
		pm := &pullModel{ctx: ctx, b: b, sample: sample, width: 80, height: 24, input: textinput.New(), checked: map[string]bool{}}
		_, err := tea.NewProgram(pm, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
		if err == nil && pm.final != "" {
			_, err = fmt.Fprintln(out, pm.final)
		}
		return err
	}
	if cmd == "ws" {
		s := &selector{ctx: ctx, b: b, owner: owner, sample: sample, width: 80, height: 24, input: textinput.New()}
		s.input.Prompt = "Filter: "
		_, err := tea.NewProgram(s, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
		if err == nil && s.summary != "" {
			_, err = fmt.Fprintln(out, s.summary)
		}
		return err
	}
	return dashboard(ctx, b, q, sample)
}
func validChange(s string) bool {
	return s == "default" || (s != "" && strings.Trim(s, "0123456789") == "" && s[0] != '0')
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "p5:", safe(err.Error()))
		os.Exit(1)
	}
}
