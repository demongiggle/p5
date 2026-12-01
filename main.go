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
  p5 ws [-u USER | --user USER] [--no-tui]   List and switch workspaces
  p5 change CL                      Review the files in a pending changelist
  p5 submit -c CL                   Open the submission review for CL
  p5 changes -m LIMIT               Browse recent submitted changes
  p5 diff [files...]                Print a unified working diff
  p5 filelog FILE                   Print revision history
  p5 add|edit|delete|revert FILE... Open or revert specific files
  p5 sync [-n] [path...]            Sync files, or preview with -n
  p5 update                         Install the latest stable p5 release
  p5 --version                      Print the installed version

With no command, open the workspace dashboard. Tab switches views and ? shows
the active keys. Use --demo (or --dummy-data) for an isolated sample session.
--color enables dashboard colors even when NO_COLOR is set.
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
	if cmd == "diff" {
		args = append([]string{"-du"}, args...)
	}
	if cmd == "filelog" {
		args = append([]string{"-l"}, args...)
	}
	if cmd == "sync" && (len(args) == 0 || slices.Equal(args, []string{"-n"})) {
		args = append(args, "...")
	}
	c := exec.CommandContext(ctx, "p4", append([]string{cmd}, args...)...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

func run(ctx context.Context, args []string, out io.Writer) error {
	var sample, plain, table, forceColor bool
	var owner string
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
	cmd := "status"
	if len(args) > 0 {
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
	case "local":
		q.Page = local
	case "change", "submit":
		q.Page = pending
		fs.StringVar(&q.Change, "c", "", "pending change")
	case "changes":
		q.Page = history
		fs.IntVar(&q.Limit, "m", 100, "history limit")
	case "ws":
		q.Page = workspaces
		fs.StringVar(&owner, "u", "", "workspace owner")
		fs.StringVar(&owner, "user", "", "workspace owner")
	case "diff", "filelog", "edit", "add", "delete", "revert", "sync":
		if sample {
			return errors.New("direct file commands require live mode; use p5 --demo to try file actions interactively")
		}
		return direct(ctx, cmd, args)
	default:
		return fmt.Errorf("unknown command %q; run p5 --help", cmd)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cmd == "change" && fs.NArg() == 1 && q.Change == "" {
		q.Change = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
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
	var b backend = &live{}
	if sample {
		b = newDemo()
	}
	if plain || table || !term.IsTerminal(os.Stdout.Fd()) || !term.IsTerminal(os.Stdin.Fd()) {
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
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", line(f.Kind), line(f.Label), line(f.Group), line(f.Note))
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
