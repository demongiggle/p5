package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Align consecutive removed and added lines. Keep file and hunk headers full width.
func splitDiff(body string, width int) []string {
	col := (width - 3) / 2
	if col < 8 {
		return strings.Split(ansi.Hardwrap(body, max(1, width), true), "\n")
	}
	var out, left, right []string
	pair := func(old, new string) {
		a := strings.Split(ansi.Hardwrap(old, col, true), "\n")
		b := strings.Split(ansi.Hardwrap(new, col, true), "\n")
		for i := 0; i < max(len(a), len(b)); i++ {
			var x, y string
			if i < len(a) {
				x = a[i]
			}
			if i < len(b) {
				y = b[i]
			}
			out = append(out, x+strings.Repeat(" ", max(0, col-ansi.StringWidth(x)))+" │ "+y)
		}
	}
	flush := func() {
		for i := 0; i < max(len(left), len(right)); i++ {
			var x, y string
			if i < len(left) {
				x = red.Render(left[i])
			}
			if i < len(right) {
				y = green.Render(right[i])
			}
			pair(x, y)
		}
		left, right = nil, nil
	}
	for _, s := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		switch {
		case strings.HasPrefix(s, "--- ") || strings.HasPrefix(s, "+++ "):
			flush()
			out = append(out, s)
		case strings.HasPrefix(s, "-"):
			if len(right) > 0 {
				flush()
			}
			left = append(left, s)
		case strings.HasPrefix(s, "+"):
			right = append(right, s)
		case strings.HasPrefix(s, " "):
			flush()
			pair(s, s)
		default:
			flush()
			out = append(out, strings.Split(ansi.Hardwrap(s, width, true), "\n")...)
		}
	}
	flush()
	return out
}
