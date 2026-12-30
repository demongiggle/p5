package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func ink(light, dark string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: light, Dark: dark})
}

var (
	accent        = ink("30", "80").Bold(true)
	blue          = ink("25", "75")
	violet        = ink("91", "183")
	amber         = ink("130", "221")
	green         = ink("28", "114")
	red           = ink("124", "210")
	muted         = ink("240", "248")
	highlight     = accent.Reverse(true)
	sectionStyles = []lipgloss.Style{blue, amber, violet, accent, green}
)

func kindStyle(kind string) lipgloss.Style {
	switch kind {
	case "add", "move/add", "branch", "active":
		return green
	case "delete", "move/delete":
		return red
	case "edit", "integrate":
		return amber
	case "pending":
		return violet
	default:
		return blue
	}
}

func renderEntry(f entry, selected, marked bool) string {
	cursor, mark := " ", " "
	label := line(f.Label)
	if selected {
		cursor = accent.Render("▸")
		label = highlight.Render(" " + label + " ")
	} else {
		label = " " + label
	}
	if marked {
		mark = green.Bold(true).Render("✓")
	}
	kindStyleFor := kindStyle(f.Kind)
	if f.unchanged {
		kindStyleFor = muted
	}
	kind := kindStyleFor.Bold(true).Render(fmt.Sprintf("%-9s", line(f.Kind)))
	s := cursor + mark + " " + kind + " " + label
	if f.Group != "" {
		s += "   " + violet.Render(line(f.Group))
	}
	if note := displayNote(f); note != "" {
		s += "   " + muted.Render(line(note))
	}
	return s
}

func renderHints(hints string) string {
	items := strings.Split(hints, "  •  ")
	for i, item := range items {
		key, action, _ := strings.Cut(item, " ")
		items[i] = accent.Render(key) + " " + action
	}
	return strings.Join(items, muted.Render("  •  "))
}
