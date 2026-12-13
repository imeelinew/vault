package main

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	gridTop       = 3
	gridColumnGap = 3
	gridRowGap    = 1
)

type gridLayout struct {
	cols, rows, width, height int
	inset                     int
	viewHeight                int
	cellAspect                float64 // cell height / cell width in pixels
}

func layoutGrid(contentW, viewH int) gridLayout {
	if contentW < 20 || viewH < 7 {
		return gridLayout{}
	}
	cols := min(5, max(1, (contentW+gridColumnGap)/35))
	cardWidth := (contentW - (cols-1)*gridColumnGap) / cols
	// Target a ~16:9 thumbnail box above title, metadata, and borders.
	target := 4 + gridRowGap + (cardWidth-2)*9/32
	rows := max(1, (viewH+gridRowGap+target/2)/target)
	if viewH >= 2*8+gridRowGap {
		rows = max(2, rows)
	}
	cardHeight := (viewH - (rows-1)*gridRowGap) / rows
	if cardHeight < 6 {
		return gridLayout{}
	}
	usedW := cols*cardWidth + (cols-1)*gridColumnGap
	return gridLayout{
		cols:       cols,
		rows:       rows,
		width:      cardWidth,
		height:     cardHeight,
		inset:      (contentW - usedW) / 2,
		viewHeight: viewH,
		cellAspect: 2,
	}
}

func (g gridLayout) strideX() int  { return g.width + gridColumnGap }
func (g gridLayout) strideY() int  { return g.height + gridRowGap }
func (g gridLayout) active() bool  { return g.cols > 0 }
func (g gridLayout) bodyHeight() int { return g.rows*g.strideY() - gridRowGap }

func (g gridLayout) origin(index int) (int, int) {
	return outerPadX + g.inset + index%g.cols*g.strideX(), gridTop + index/g.cols*g.strideY()
}

func (g gridLayout) totalLines(count int) int {
	if count == 0 {
		return 0
	}
	totalRows := (count + g.cols - 1) / g.cols
	return totalRows*g.strideY() - gridRowGap
}

func (g gridLayout) maxOffset(count int) int {
	return max(0, (count+g.cols-1)/g.cols-g.rows) * g.strideY()
}

func (m *browser) gridWindow() (first, shift int) {
	g := m.grid
	row := (m.viewportOffset + gridRowGap) / g.strideY()
	return row * g.cols, m.viewportOffset - row*g.strideY()
}

func (m *browser) gridFilteredSlice() []int {
	g := m.grid
	if !g.active() {
		return nil
	}
	first, shift := m.gridWindow()
	rows := (g.bodyHeight() + shift + g.strideY() - 1) / g.strideY()
	return m.filtered[min(first, len(m.filtered)):min(len(m.filtered), first+rows*g.cols)]
}

func (m *browser) moveGrid(key string) bool {
	g, index, n := m.grid, m.cursor, len(m.filtered)
	if n == 0 {
		return false
	}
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
	m.cursor = max(0, min(n-1, index))
	return true
}

type cardLines struct {
	image    *gridImage
	selected bool
	playing  bool
	lines    []string
}

func (m *browser) renderGridBody() []string {
	g := m.grid
	bodyH := m.bodyHeight()
	contentW := m.contentWidth()
	lines := make([]strings.Builder, bodyH)
	widths := make([]int, bodyH)
	slice := m.gridFilteredSlice()
	first, shift := m.gridWindow()

	if m.cards == nil {
		m.cards = make(map[string]cardLines)
	}
	if len(m.cards) > max(gridCacheMinSize, g.cols*g.rows*3) {
		clear(m.cards)
	}

	insetSpaces := ""
	if g.inset > 0 {
		insetSpaces = strings.Repeat(" ", g.inset)
	}
	colGapSpaces := strings.Repeat(" ", gridColumnGap)

	for i, idx := range slice {
		item := m.items[idx]
		img := m.images.cache[item.path]
		selected := first+i == m.cursor
		playing := m.playingCount(item.path) > 0
		card, ok := m.cards[item.path]
		if !ok || card.image != img || card.selected != selected || card.playing != playing {
			card = cardLines{
				image:    img,
				selected: selected,
				playing:  playing,
				lines:    strings.Split(m.gridCell(item, selected, playing), "\n"),
			}
			m.cards[item.path] = card
		}
		row := i/g.cols*g.strideY() - shift
		col0 := i%g.cols == 0
		for line := max(0, -row); line < min(len(card.lines), g.bodyHeight()-row); line++ {
			y := row + line
			dst := &lines[y]
			if col0 {
				if g.inset > 0 {
					dst.WriteString(insetSpaces)
					widths[y] += g.inset
				}
			} else {
				dst.WriteString(colGapSpaces)
				widths[y] += gridColumnGap
			}
			dst.WriteString(card.lines[line])
			widths[y] += g.width
		}
	}

	if len(slice) == 0 && bodyH > 0 {
		msg := "No matching videos"
		if m.filterQuery() == "" {
			msg = "No videos found"
		}
		lines[bodyH/3].WriteString(lipgloss.PlaceHorizontal(contentW, lipgloss.Center, m.muted.Render(msg)))
		widths[bodyH/3] = contentW
	}

	out := make([]string, bodyH)
	for i := range lines {
		if pad := contentW - widths[i]; pad > 0 {
			lines[i].WriteString(strings.Repeat(" ", pad))
		}
		out[i] = lines[i].String()
	}
	return out
}

func (m *browser) gridCell(item videoItem, selected, playing bool) string {
	g := m.grid
	w, h := g.width-2, g.height-4

	border := m.cardBorder
	titleStyle := m.text
	metaStyle := m.muted
	if selected {
		border = m.cardBorderSelected
		titleStyle = m.cardSelectedTitle
		metaStyle = m.cardSelectedMeta
	}

	var picture string
	img := m.images.cache[item.path]
	switch {
	case img == nil:
		picture = m.subtle.Render("···")
	case img.status != "":
		picture = m.muted.Render(ansi.Truncate(img.status, w, "…"))
	case !m.images.native:
		picture = img.blocks
	}
	picture = lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, picture)

	var nameLine string
	if playing {
		titleText := ansi.Truncate(item.Title(), max(1, w-4), "…")
		glyphStyle := m.playingStyle
		if selected {
			glyphStyle = m.playingSelectedStyle
		}
		pad := max(0, w-3-ansi.StringWidth(titleText))
		nameLine = titleStyle.Render(" ") + glyphStyle.Render("▶") + titleStyle.Render(" "+titleText+strings.Repeat(" ", pad))
	} else {
		prefix := "   "
		if selected {
			prefix = " › "
		}
		titleText := ansi.Truncate(item.Title(), max(1, w-4), "…")
		nameLine = titleStyle.Width(w).Render(prefix + titleText)
	}

	metaParts := make([]string, 0, 4)
	if playing {
		metaParts = append(metaParts, "Playing")
	}
	if item.durationMs > 0 {
		metaParts = append(metaParts, formatDuration(item.durationMs))
	}
	metaParts = append(metaParts, videoSize(item.size))
	if item.dir != "." && item.dir != "" {
		metaParts = append(metaParts, displayText(item.dir))
	}
	if !item.locked {
		metaParts = append(metaParts, "plain")
	}
	metaStr := strings.Join(metaParts, " · ")
	var infoLine string
	if playing && !selected {
		infoLine = m.playingStyle.Width(w).Render("   " + ansi.Truncate(metaStr, max(1, w-4), "…"))
	} else {
		infoLine = metaStyle.Width(w).Render("   " + ansi.Truncate(metaStr, max(1, w-4), "…"))
	}

	return border.Width(g.width).Render(picture + "\n" + nameLine + "\n" + infoLine)
}
