package main

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/list"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Outer margin, header and gap. Mouse events use zero-based coordinates,
// while Kitty positions its cursor in one-based terminal cells.
const gridTop = 3

type gridLayout struct {
	cols, rows, width, height int
}

func layoutGrid(width, height int) gridLayout {
	w, h := width-4, height-gridTop-3
	if w < 20 || h < 7 {
		return gridLayout{}
	}
	cols := max(1, w/25)
	rows := max(1, h/9)
	return gridLayout{cols, rows, min(40, w/cols), min(14, h/rows)}
}

func (g gridLayout) active() bool { return g.cols > 0 }

func (m *browser) gridItems() []list.Item {
	if !m.grid.active() {
		return nil
	}
	items := m.list.VisibleItems()
	start := min(len(items), m.viewportOffset*m.grid.cols)
	return items[start:min(len(items), start+m.grid.rows*m.grid.cols)]
}

func (m *browser) moveGrid(key string) bool {
	g, index, n := m.grid, m.list.Index(), len(m.list.VisibleItems())
	switch key {
	case "left", "h":
		index--
	case "right", "l":
		index++
	case "up", "k":
		if index >= g.cols {
			index -= g.cols
		}
	case "down", "j":
		if (index/g.cols+1)*g.cols < n {
			index += g.cols
		}
	case "pgup", "b", "u":
		index -= g.cols * g.rows
	case "pgdown", "f", "d":
		index += g.cols * g.rows
	case "home", "g":
		index = 0
	case "end", "G":
		index = n - 1
	default:
		return false
	}
	m.list.Select(max(0, min(n-1, index)))
	return true
}

func (m *browser) gridView() string {
	g := m.grid
	items := m.gridItems()
	first := m.viewportOffset * g.cols
	title := lipgloss.NewStyle().Foreground(m.accent).Bold(true).Render("VAULT")
	location := displayText(m.root)
	if m.list.FilterState() == list.FilterApplied {
		location = "“" + m.list.FilterValue() + "”"
	} else if item, ok := m.list.SelectedItem().(videoItem); ok {
		location = item.FilterValue()
	}
	count := fmt.Sprintf("%d–%d / %d", first+1, first+len(items), len(m.list.VisibleItems()))
	if len(items) == 0 {
		count = "0 videos"
	}
	w := m.list.Width()
	if ansi.StringWidth(count) > w-12 {
		count = fmt.Sprint(len(m.list.VisibleItems()))
	}
	header := title + "  " + m.muted.Render(ansi.Truncate(location, w-9-ansi.StringWidth(count), "…"))
	header += strings.Repeat(" ", max(1, w-ansi.StringWidth(header)-ansi.StringWidth(count))) + m.muted.Render(count)
	help := "←↑↓→ move   enter play   / search   p tree   q quit   ? more"
	if m.list.Help.ShowAll {
		help = "pgup/pgdn page   g/G first/last   esc clear filter   ? back"
	}
	if m.list.SettingFilter() {
		header = ansi.Truncate(m.list.FilterInput.View(), w, "")
		help = "enter apply   esc cancel"
	}

	var rows []string
	for row := 0; row < len(items); row += g.cols {
		var cells []string
		for i := row; i < min(len(items), row+g.cols); i++ {
			cells = append(cells, m.gridCell(items[i].(videoItem), first+i == m.list.Index()))
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, cells...))
	}
	if len(items) == 0 {
		rows = append(rows, m.muted.Render("No matching videos"))
	}
	body := lipgloss.NewStyle().Height(m.height - gridTop - 3).Render(strings.Join(rows, "\n"))
	return header + "\n\n" + body + "\n\n" + m.muted.Render(ansi.Truncate(help, w, "…"))
}

func (m *browser) gridCell(item videoItem, selected bool) string {
	g := m.grid
	w, h := g.width-2, g.height-4
	border, title := m.panel, m.text
	prefix := " "
	if selected {
		prefix = "›"
		border = border.BorderForeground(m.accent)
		title = m.selection.Foreground(m.accent).Bold(true)
	}
	var picture string
	img := m.images.cache[item.path]
	switch {
	case img == nil:
		picture = m.muted.Render("Loading…")
	case img.status != "":
		picture = m.muted.Render(ansi.Truncate(img.status, w, "…"))
	case !m.images.native:
		picture = img.blocks
	}
	picture = lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, picture)
	name := title.Width(w).Render(prefix + ansi.Truncate(item.Title(), w-2, "…"))
	detail := item.Description()
	if item.dir != "." {
		detail = displayText(item.dir) + "  ·  " + detail
	}
	info := m.muted.Render(" " + ansi.Truncate(detail, w-2, "…"))
	return border.Width(g.width).Render(picture + "\n" + name + "\n" + info)
}
