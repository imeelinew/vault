package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type directoryTree struct {
	name        string
	directories map[string]*directoryTree
	files       []int // indices into m.filtered
}

func buildDirectoryTree(items []videoItem, indices []int) *directoryTree {
	root := &directoryTree{}
	for filteredPos, itemIdx := range indices {
		video := items[itemIdx]
		node := root
		if video.dir != "." && video.dir != "" {
			for _, name := range strings.Split(video.dir, string(filepath.Separator)) {
				if node.directories == nil {
					node.directories = make(map[string]*directoryTree)
				}
				if node.directories[name] == nil {
					node.directories[name] = &directoryTree{name: name}
				}
				node = node.directories[name]
			}
		}
		node.files = append(node.files, filteredPos)
	}
	return root
}

func (node *directoryTree) children() []*directoryTree {
	children := make([]*directoryTree, 0, len(node.directories))
	for _, child := range node.directories {
		children = append(children, child)
	}
	sort.Slice(children, func(i, j int) bool {
		a, b := strings.ToLower(displayText(children[i].name)), strings.ToLower(displayText(children[j].name))
		if a == b {
			return children[i].name < children[j].name
		}
		return a < b
	})
	return children
}

// Keep base order matching the directory tree: folders first, then files
// alphabetically within each directory.
func orderTreeItems(items []videoItem) []videoItem {
	all := make([]int, len(items))
	for i := range all {
		all[i] = i
	}
	var ordered []videoItem
	var walk func(*directoryTree)
	walk = func(node *directoryTree) {
		for _, child := range node.children() {
			walk(child)
		}
		sort.SliceStable(node.files, func(i, j int) bool {
			a := strings.ToLower(items[node.files[i]].Title())
			b := strings.ToLower(items[node.files[j]].Title())
			return a < b
		})
		for _, idx := range node.files {
			ordered = append(ordered, items[idx])
		}
	}
	walk(buildDirectoryTree(items, all))
	return ordered
}

type treeLine struct {
	prefix    string
	directory string
	item      int // index into m.filtered, or -1 for directory heading
}

func (m *browser) ensureTreeRows() []treeLine {
	if !m.treeDirty {
		return m.treeRows
	}
	m.treeDirty = false
	if m.sortBy != sortTree {
		rows := make([]treeLine, len(m.filtered))
		for i := range m.filtered {
			rows[i] = treeLine{item: i}
		}
		m.treeRows = rows
		return m.treeRows
	}
	var rows []treeLine
	var walk func(*directoryTree, string)
	walk = func(node *directoryTree, prefix string) {
		children := node.children()
		for i, child := range children {
			last := i == len(children)-1 && len(node.files) == 0
			branch, continuation := "├─ ", "│  "
			if last {
				branch, continuation = "└─ ", "   "
			}
			rows = append(rows, treeLine{prefix: prefix + branch, directory: child.name, item: -1})
			walk(child, prefix+continuation)
		}
		for i, filteredIdx := range node.files {
			branch := "├─ "
			if i == len(node.files)-1 {
				branch = "└─ "
			}
			rows = append(rows, treeLine{prefix: prefix + branch, item: filteredIdx})
		}
	}
	walk(buildDirectoryTree(m.items, m.filtered), "")
	m.treeRows = rows
	return m.treeRows
}

func (m *browser) treeInspectorActive() bool {
	return !m.inGridMode() && m.previewAllowed && m.contentWidth() >= 86 && m.bodyHeight() >= 10
}

func (m *browser) treePaneWidths() (treeW, inspW int) {
	w := m.contentWidth()
	if !m.treeInspectorActive() {
		return w, 0
	}
	treeW = w * 56 / 100
	inspW = w - treeW - 2
	return treeW, inspW
}

func (m *browser) treePreviewPlacement(imgW, imgH int) placement {
	treeW, inspW := m.treePaneWidths()
	if inspW <= 4 {
		return placement{}
	}
	boxX := outerPadX + treeW + 2 + 1 // left pad + tree + gap + inspector left border
	boxY := gridTop + 1               // header + rule + inspector top border
	boxW := inspW - 2
	boxH := max(3, m.bodyHeight()-8)
	aspect := m.cellAspect
	if aspect <= 0 {
		aspect = 2
	}
	return fitPlacement(boxX, boxY, boxW, boxH, imgW, imgH, aspect)
}

func (m *browser) treePrefix(prefix string, maxW int) string {
	limit := max(0, maxW-16)
	width := ansi.StringWidth(prefix)
	if width <= limit {
		return prefix
	}
	if limit == 0 {
		return ""
	}
	return ansi.TruncateLeft(prefix, width-limit+1, "…")
}

type inspectorCache struct {
	path    string
	image   *gridImage
	playing bool
	width   int
	height  int
	lines   []string
}

func (m *browser) renderTreeBody() []string {
	rows := m.ensureTreeRows()
	bodyH := m.bodyHeight()
	treeW, inspW := m.treePaneWidths()

	emptyTreeLine := strings.Repeat(" ", treeW)
	leftLines := make([]string, bodyH)
	for i := range leftLines {
		leftLines[i] = emptyTreeLine
	}
	if len(rows) == 0 {
		msg := "No matching videos"
		if m.filterQuery() == "" {
			msg = "No videos found"
		}
		if bodyH > 0 {
			leftLines[bodyH/3] = lipgloss.PlaceHorizontal(treeW, lipgloss.Center, m.muted.Render(msg))
		}
	} else {
		end := min(len(rows), m.viewportOffset+bodyH)
		for i := m.viewportOffset; i < end; i++ {
			leftLines[i-m.viewportOffset] = m.renderTreeRow(rows[i], treeW)
		}
	}

	if inspW == 0 {
		return leftLines
	}

	rightLines := m.cachedInspectorLines(inspW, bodyH)
	out := make([]string, bodyH)
	for i := range bodyH {
		right := ""
		if i < len(rightLines) {
			right = rightLines[i]
		}
		out[i] = leftLines[i] + "  " + right
	}
	return out
}

func (m *browser) cachedInspectorLines(width, height int) []string {
	var path string
	var img *gridImage
	var playing bool
	if len(m.filtered) > 0 {
		item := m.items[m.filtered[m.cursor]]
		path = item.path
		img = m.images.cache[path]
		playing = m.playingCount(path) > 0
	}
	c := m.inspector
	if c.lines != nil && c.path == path && c.image == img && c.playing == playing && c.width == width && c.height == height {
		return c.lines
	}
	lines := strings.Split(m.renderInspector(width, height), "\n")
	m.inspector = inspectorCache{path: path, image: img, playing: playing, width: width, height: height, lines: lines}
	return lines
}

func (m *browser) renderTreeRow(line treeLine, width int) string {
	prefix := m.treePrefix(line.prefix, width)
	prefixW := ansi.StringWidth(prefix)

	if line.item < 0 {
		dirName := ansi.Truncate(displayText(line.directory), max(1, width-prefixW-2), "…")
		used := prefixW + 2 + ansi.StringWidth(dirName)
		pad := ""
		if rem := width - used; rem > 0 {
			pad = strings.Repeat(" ", rem)
		}
		return m.subtle.Render(prefix) + m.dirStyle.Render("▾ "+dirName) + pad
	}

	item := m.items[m.filtered[line.item]]
	selected := line.item == m.cursor && !m.searching
	playing := m.playingCount(item.path) > 0

	var metaParts []string
	if m.sortBy != sortTree && item.dir != "." && item.dir != "" {
		metaParts = append(metaParts, ansi.Truncate(displayText(item.dir), 16, "…"))
	}
	if item.durationMs > 0 {
		metaParts = append(metaParts, formatDuration(item.durationMs))
	}
	metaParts = append(metaParts, videoSize(item.size))
	if !item.locked {
		metaParts = append(metaParts, "plain")
	}
	metaText := strings.Join(metaParts, "  ")
	metaW := ansi.StringWidth(metaText)

	marker := "  "
	if playing {
		marker = "▶ "
	} else if selected {
		marker = "› "
	}
	markerW := 2

	nameAvail := width - prefixW - markerW - metaW - 3
	if nameAvail < 8 {
		metaText = ""
		metaW = 0
		nameAvail = max(1, width-prefixW-markerW-1)
	}
	title := ansi.Truncate(item.Title(), nameAvail, "…")
	titleW := ansi.StringWidth(title)
	gap := max(1, width-prefixW-markerW-titleW-metaW-1)
	trail := max(0, width-(prefixW+markerW+titleW+gap+metaW))

	if selected {
		rowText := marker + title + strings.Repeat(" ", gap) + metaText
		return m.accentStyle.Render(prefix) + m.rowSelected.Width(max(1, width-prefixW)).Render(rowText)
	}
	markerStyled := marker
	if playing {
		markerStyled = m.playingStyle.Render(marker)
	}
	metaStyled := m.muted.Render(metaText)
	if playing {
		metaStyled = m.playingStyle.Render(metaText)
	}
	return m.subtle.Render(prefix) + markerStyled + m.text.Render(title) + strings.Repeat(" ", gap) + metaStyled + strings.Repeat(" ", trail)
}

func (m *browser) renderInspector(width, height int) string {
	innerW := max(4, width-2)
	previewH := max(3, height-8)

	if len(m.filtered) == 0 {
		empty := lipgloss.Place(innerW, max(1, height-2), lipgloss.Center, lipgloss.Center, m.muted.Render("No selection"))
		return m.cardBorder.Width(width).Render(empty)
	}

	item := m.items[m.filtered[m.cursor]]
	playing := m.playingCount(item.path) > 0

	var picture string
	img := m.images.cache[item.path]
	switch {
	case img == nil:
		picture = m.subtle.Render("Loading…")
	case img.status != "":
		picture = m.muted.Render(ansi.Truncate(img.status, innerW, "…"))
	case !m.images.native:
		picture = img.blocks
	}
	picture = lipgloss.Place(innerW, previewH, lipgloss.Center, lipgloss.Center, picture)

	rule := " " + m.ruleStyle.Render(strings.Repeat("─", max(1, innerW-2))) + " "

	// Wrap filename cleanly across up to 2 lines.
	titleLines := wrapTwoLines(item.Title(), max(1, innerW-2))
	t1 := m.text.Bold(true).Render(" " + titleLines[0])
	t2 := m.text.Bold(true).Render(" " + titleLines[1])

	folder := item.dir
	if folder == "." || folder == "" {
		folder = filepath.Base(m.root)
	}
	folderLine := m.muted.Render(" " + ansi.Truncate(displayText(folder), max(1, innerW-2), "…"))

	var specs []string
	if item.durationMs > 0 {
		specs = append(specs, formatDuration(item.durationMs))
	}
	if item.videoW > 0 && item.videoH > 0 {
		specs = append(specs, fmt.Sprintf("%d×%d", item.videoW, item.videoH))
	}
	specs = append(specs, videoSize(item.size))
	specsLine := m.muted.Render(" " + ansi.Truncate(strings.Join(specs, " · "), max(1, innerW-2), "…"))

	var statusLine string
	switch {
	case playing:
		statusLine = m.playingStyle.Render(" ▶ Playing in IINA")
	case item.locked:
		statusLine = m.muted.Render(" Locked · Embedded preview")
	default:
		statusLine = m.muted.Render(" Plain video")
	}

	lines := []string{picture, rule, t1, t2, folderLine, specsLine, statusLine}
	body := strings.Join(lines, "\n")
	// Pad to exact inner height so inspector frame stays flush with viewport.
	innerH := max(1, height-2)
	body = lipgloss.Place(innerW, innerH, lipgloss.Left, lipgloss.Top, body)
	return m.cardBorder.Width(width).Render(body)
}

func wrapTwoLines(s string, maxW int) [2]string {
	if ansi.StringWidth(s) <= maxW {
		return [2]string{s, ""}
	}
	first := ansi.Cut(s, 0, maxW)
	rest := strings.TrimPrefix(s, first)
	second := ansi.Truncate(rest, maxW, "…")
	return [2]string{first, second}
}
