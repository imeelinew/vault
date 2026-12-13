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
const (
	gridTop       = 3
	gridColumnGap = 3
	gridRowGap    = 1
)

type gridLayout struct {
	cols, rows, width, height int
	inset                     int
	cellAspect                float64 // cell height divided by cell width in pixels
}

func layoutGrid(width, height int) gridLayout {
	w, h := width-4, height-gridTop-3
	if w < 20 || h < 7 {
		return gridLayout{}
	}
	cols := min(5, max(1, (w+gridColumnGap)/35))
	cardWidth := (w - (cols-1)*gridColumnGap) / cols
	// Aim for a 16:9 image above the title, metadata and borders. Leave
	// room for a second row in a standard 80x24 terminal.
	target := 4 + gridRowGap + (cardWidth-2)*9/32
	rows := max(1, (h+gridRowGap+target/2)/target)
	if h >= 2*8+gridRowGap {
		rows = max(2, rows)
	}
	return gridLayout{
		cols: cols, rows: rows, width: cardWidth,
		height:     (h - (rows-1)*gridRowGap) / rows,
		inset:      (w + gridColumnGap) % cols / 2,
		cellAspect: 2,
	}
}

func (g gridLayout) strideX() int { return g.width + gridColumnGap }
func (g gridLayout) strideY() int { return g.height + gridRowGap }

func (g gridLayout) origin(index int) (int, int) {
	return 2 + g.inset + index%g.cols*g.strideX(), gridTop + index/g.cols*g.strideY()
}

func (g gridLayout) active() bool { return g.cols > 0 }

func (g gridLayout) bodyHeight() int { return g.rows*g.strideY() - gridRowGap }

func (g gridLayout) maxOffset(count int) int {
	return max(0, (count+g.cols-1)/g.cols-g.rows) * g.strideY()
}

// Grid offsets count terminal lines. The first visible card can start above
// the viewport, or one line below it when the first line is a gutter.
func (m *browser) gridWindow() (first, shift int) {
	g := m.grid
	row := (m.viewportOffset + gridRowGap) / g.strideY()
	return row * g.cols, m.viewportOffset - row*g.strideY()
}

func (m *browser) gridItems() []list.Item {
	g := m.grid
	if !g.active() {
		return nil
	}
	items := m.list.VisibleItems()
	first, shift := m.gridWindow()
	rows := (g.bodyHeight() + shift + g.strideY() - 1) / g.strideY()
	return items[min(first, len(items)):min(len(items), first+rows*g.cols)]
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
	first, shift := m.gridWindow()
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

	// Reuse the formatted card lines while the viewport slides over them.
	// Only entering cards and changes to selection or thumbnail need layout.
	lines := make([]strings.Builder, m.height-gridTop-3)
	visible := make(map[string]cardLines, len(items))
	for i, raw := range items {
		item := raw.(videoItem)
		img := m.images.cache[item.path]
		selected := first+i == m.list.Index()
		card := m.cards[item.path]
		if card.lines == nil || card.image != img || card.selected != selected {
			card = cardLines{img, selected, strings.Split(m.gridCell(item, selected), "\n")}
		}
		visible[item.path] = card
		row := i/g.cols*g.strideY() - shift
		for line := max(0, -row); line < min(len(card.lines), g.bodyHeight()-row); line++ {
			dst := &lines[row+line]
			if i%g.cols == 0 {
				dst.WriteString(strings.Repeat(" ", g.inset))
			} else {
				dst.WriteString(strings.Repeat(" ", gridColumnGap))
			}
			dst.WriteString(card.lines[line])
		}
	}
	m.cards = visible
	if len(items) == 0 {
		lines[0].WriteString(m.muted.Render("No matching videos"))
	}
	var body strings.Builder
	for i := range lines {
		body.WriteString(lines[i].String())
		body.WriteByte('\n')
	}
	return header + "\n\n" + body.String() + "\n" + m.muted.Render(ansi.Truncate(help, w, "…"))
}

type cardLines struct {
	image    *gridImage
	selected bool
	lines    []string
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
