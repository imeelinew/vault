package main

import (
	"fmt"
	"image/color"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
	"golang.org/x/text/unicode/norm"
)

const outerPadX = 2

// Compose display text without changing filenames on disk.
func displayText(s string) string { return norm.NFC.String(s) }

type videoItem struct {
	entry
	dir         string
	displayName string
	searchKey   string
}

func (i videoItem) Title() string { return i.displayName }

func formatDuration(ms uint32) string {
	secs := int(ms / 1000)
	h := secs / 3600
	m := (secs % 3600) / 60
	s := secs % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func videoSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	}
}

func shortenPath(p string) string {
	p = displayText(p)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}

type sortMode int

const (
	sortTree sortMode = iota
	sortSize
	sortDuration
	sortRecent
	sortCount
)

func (s sortMode) label() string {
	switch s {
	case sortSize:
		return "Size ↓"
	case sortDuration:
		return "Length ↓"
	case sortRecent:
		return "Recent ↓"
	default:
		return "Name"
	}
}

type hitSpan struct{ x1, x2 int }

func (h hitSpan) contains(x int) bool { return h.x2 > h.x1 && x >= h.x1 && x < h.x2 }

type playStartedMsg struct {
	handle *playbackHandle
	err    error
}

type playEndedMsg struct {
	id   uint64
	path string
	err  error
}

type browser struct {
	root           string
	shortRoot      string
	items          []videoItem
	byPath         map[string]int
	filtered       []int
	totalSize      int64
	cursor         int
	sortBy         sortMode
	searching      bool
	searchInput    textinput.Model
	width, height  int
	preview        bool
	previewAllowed bool
	grid           gridLayout
	cellAspect     float64
	images         gridImages
	viewportOffset int
	motion         scrollMotion
	cards          map[string]cardLines
	inspector      inspectorCache
	treeRows       []treeLine
	treeDirty      bool
	lastFrame      tea.View
	reuseFrame     bool
	lastClick      time.Time
	lastClickIndex int

	// Background playback tracking (keeps TUI open & terminal images intact).
	playSeq     uint64
	players     map[uint64]*playbackHandle
	playStartFn func(uint64, entry) (*playbackHandle, error)
	confirmQuit bool
	statusMsg   string
	statusErr   bool
	showHelp    bool

	// Clickable header spans (0-based columns on row 1).
	gridBtn, treeBtn, sortBtn hitSpan

	// Adaptive theme styles.
	accent             color.Color
	accentStyle        lipgloss.Style
	brandStyle         lipgloss.Style
	text               lipgloss.Style
	muted              lipgloss.Style
	subtle             lipgloss.Style
	ruleStyle          lipgloss.Style
	dirStyle           lipgloss.Style
	playingStyle         lipgloss.Style
	playingSelectedStyle lipgloss.Style
	errorStyle           lipgloss.Style
	pillActive         lipgloss.Style
	pillInactive       lipgloss.Style
	keyStyle           lipgloss.Style
	cardBorder         lipgloss.Style
	cardBorderSelected lipgloss.Style
	cardSelectedTitle  lipgloss.Style
	cardSelectedMeta   lipgloss.Style
	rowSelected        lipgloss.Style
	scrollTrack        lipgloss.Style
	scrollThumb        lipgloss.Style
}

func newBrowser(root string, raw []entry) *browser {
	videos := make([]videoItem, 0, len(raw))
	var totalBytes int64
	for _, e := range raw {
		dir, _ := filepath.Rel(root, filepath.Dir(e.path))
		dn := displayText(e.name)
		sk := strings.ToLower(displayText(filepath.Join(dir, e.name)))
		videos = append(videos, videoItem{
			entry:       e,
			dir:         dir,
			displayName: dn,
			searchKey:   sk,
		})
		totalBytes += e.size
	}
	videos = orderTreeItems(videos)
	byPath := make(map[string]int, len(videos))
	for i, v := range videos {
		byPath[v.path] = i
	}

	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "Search videos or folders…"
	ti.CharLimit = 200

	native := graphicsSupported()
	allowed := native || (os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == "")
	m := &browser{
		root:           root,
		shortRoot:      shortenPath(root),
		items:          videos,
		byPath:         byPath,
		totalSize:      totalBytes,
		searchInput:    ti,
		images:         newGridImages(native),
		preview:        allowed,
		previewAllowed: allowed,
		players:        make(map[uint64]*playbackHandle),
		playStartFn:    startPlayback,
		treeDirty:      true,
	}
	m.applyTheme(true)
	m.rebuildFiltered("")
	m.resize(80, 24)
	return m
}

func (m *browser) applyTheme(dark bool) {
	m.cards = nil
	m.inspector = inspectorCache{}
	pick := lipgloss.LightDark(dark)

	m.accent = pick(lipgloss.Color("#2563EB"), lipgloss.Color("#60A5FA"))
	m.accentStyle = lipgloss.NewStyle().Foreground(m.accent)
	m.brandStyle = lipgloss.NewStyle().Foreground(m.accent).Bold(true)
	m.text = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#111827"), lipgloss.Color("#E5E7EB")))
	m.muted = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#6B7280"), lipgloss.Color("#94A3B8")))
	m.subtle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#CBD5E1"), lipgloss.Color("#475569")))
	m.ruleStyle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#E2E8F0"), lipgloss.Color("#263042")))
	m.dirStyle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#1D4ED8"), lipgloss.Color("#93C5FD"))).Bold(true)
	m.playingStyle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#059669"), lipgloss.Color("#34D399"))).Bold(true)
	m.errorStyle = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#DC2626"), lipgloss.Color("#F87171"))).Bold(true)

	m.pillActive = lipgloss.NewStyle().
		Foreground(pick(lipgloss.Color("#FFFFFF"), lipgloss.Color("#0B1120"))).
		Background(m.accent).
		Bold(true).
		Padding(0, 1)
	m.pillInactive = lipgloss.NewStyle().
		Foreground(pick(lipgloss.Color("#64748B"), lipgloss.Color("#94A3B8"))).
		Padding(0, 1)
	m.keyStyle = lipgloss.NewStyle().
		Foreground(pick(lipgloss.Color("#1E293B"), lipgloss.Color("#CBD5E1"))).
		Bold(true)

	m.cardBorder = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(pick(lipgloss.Color("#CBD5E1"), lipgloss.Color("#2A3447")))
	m.cardBorderSelected = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.accent)

	selBg := pick(lipgloss.Color("#DBEAFE"), lipgloss.Color("#172554"))
	m.playingSelectedStyle = m.playingStyle.Background(selBg)
	m.cardSelectedTitle = lipgloss.NewStyle().
		Background(selBg).
		Foreground(pick(lipgloss.Color("#1E3A8A"), lipgloss.Color("#F8FAFC"))).
		Bold(true)
	m.cardSelectedMeta = lipgloss.NewStyle().
		Background(selBg).
		Foreground(pick(lipgloss.Color("#1D4ED8"), lipgloss.Color("#93C5FD")))
	m.rowSelected = lipgloss.NewStyle().
		Background(selBg).
		Foreground(pick(lipgloss.Color("#1E3A8A"), lipgloss.Color("#F8FAFC"))).
		Bold(true)

	m.scrollTrack = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#E2E8F0"), lipgloss.Color("#1E293B")))
	m.scrollThumb = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#94A3B8"), lipgloss.Color("#475569")))

	styles := textinput.DefaultStyles(dark)
	styles.Focused.Prompt = m.brandStyle
	styles.Focused.Text = m.text
	styles.Focused.Placeholder = m.muted
	styles.Cursor.Color = m.accent
	m.searchInput.SetStyles(styles)
}

func (m *browser) innerWidth() int { return max(16, m.width-2*outerPadX) }

func (m *browser) hasScrollbar() bool { return m.innerWidth() >= 24 }

func (m *browser) contentWidth() int {
	if m.hasScrollbar() {
		return m.innerWidth() - 2
	}
	return m.innerWidth()
}

func (m *browser) bodyHeight() int { return max(1, m.height-5) }

func (m *browser) inGridMode() bool { return m.preview && m.grid.active() }

func (m *browser) filterQuery() string { return strings.TrimSpace(m.searchInput.Value()) }

func (m *browser) selectedItem() (videoItem, bool) {
	if m.cursor < 0 || m.cursor >= len(m.filtered) {
		return videoItem{}, false
	}
	return m.items[m.filtered[m.cursor]], true
}

func (m *browser) playingCount(path string) int {
	n := 0
	for _, h := range m.players {
		if h.path == path {
			n++
		}
	}
	return n
}

func (m *browser) rebuildFiltered(preservePath string) {
	tokens := strings.Fields(strings.ToLower(displayText(m.searchInput.Value())))
	filtered := make([]int, 0, len(m.items))
	for i, item := range m.items {
		match := true
		for _, tok := range tokens {
			if !strings.Contains(item.searchKey, tok) {
				match = false
				break
			}
		}
		if match {
			filtered = append(filtered, i)
		}
	}
	switch m.sortBy {
	case sortSize:
		sort.SliceStable(filtered, func(i, j int) bool {
			return m.items[filtered[i]].size > m.items[filtered[j]].size
		})
	case sortDuration:
		sort.SliceStable(filtered, func(i, j int) bool {
			a, b := m.items[filtered[i]].durationMs, m.items[filtered[j]].durationMs
			if a != b {
				return a > b
			}
			return m.items[filtered[i]].size > m.items[filtered[j]].size
		})
	case sortRecent:
		sort.SliceStable(filtered, func(i, j int) bool {
			return m.items[filtered[i]].modTime.After(m.items[filtered[j]].modTime)
		})
	}

	m.filtered = filtered
	m.treeDirty = true
	m.cursor = 0
	if preservePath != "" {
		for i, idx := range m.filtered {
			if m.items[idx].path == preservePath {
				m.cursor = i
				break
			}
		}
	}
	if len(m.filtered) == 0 {
		m.cursor = 0
	} else if m.cursor >= len(m.filtered) {
		m.cursor = len(m.filtered) - 1
	}
}

func (m *browser) resize(width, height int) {
	m.motion.stop()
	m.width, m.height = width, height
	previous := m.grid
	m.grid = gridLayout{}
	if m.preview {
		m.grid = layoutGrid(m.contentWidth(), m.bodyHeight())
		if m.grid.active() && m.cellAspect > 0 {
			m.grid.cellAspect = m.cellAspect
		}
	}
	m.searchInput.SetWidth(max(10, m.innerWidth()-36))
	if previous != m.grid {
		m.cards = nil
		m.viewportOffset = 0
		m.lastClick = time.Time{}
	}
	m.clampViewport(previous != m.grid)
}

func (m *browser) clampViewport(follow bool) {
	if m.inGridMode() {
		g := m.grid
		if follow && len(m.filtered) > 0 {
			top := m.cursor / g.cols * g.strideY()
			m.viewportOffset = min(top, max(m.viewportOffset, top+g.height-g.bodyHeight()))
		}
		m.viewportOffset = min(max(0, m.viewportOffset), g.maxOffset(len(m.filtered)))
		return
	}
	rows := m.ensureTreeRows()
	capacity := m.bodyHeight()
	if follow && len(m.filtered) > 0 {
		targetRow := -1
		for row, line := range rows {
			if line.item == m.cursor {
				targetRow = row
				break
			}
		}
		if targetRow >= 0 {
			if targetRow < m.viewportOffset {
				m.viewportOffset = targetRow
			} else if targetRow >= m.viewportOffset+capacity {
				m.viewportOffset = targetRow - capacity + 1
			}
			if m.cursor == 0 && targetRow < capacity {
				m.viewportOffset = 0
			}
		}
	}
	m.viewportOffset = min(max(0, m.viewportOffset), max(0, len(rows)-capacity))
}

func (m *browser) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, m.withWarmTick(m.refreshImages()))
}

func (m *browser) launchSelected() tea.Cmd {
	item, ok := m.selectedItem()
	if !ok {
		return nil
	}
	m.confirmQuit = false
	m.statusMsg = ""
	m.statusErr = false
	m.playSeq++
	id := m.playSeq
	e := item.entry
	startFn := m.playStartFn
	return func() tea.Msg {
		h, err := startFn(id, e)
		return playStartedMsg{handle: h, err: err}
	}
}

func (m *browser) stopAllPlayers() {
	for id, h := range m.players {
		h.stop()
		delete(m.players, id)
	}
}

func (m *browser) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.reuseFrame = false
	switch msg := msg.(type) {
	case gridImageMsg:
		m.images.loaded(msg)
		// Enrich plaintext videos with dynamically probed duration/resolution.
		if idx, ok := m.byPath[msg.path]; ok && !m.items[idx].locked && msg.meta.durationMs > 0 {
			if m.items[idx].durationMs == 0 {
				m.items[idx].durationMs = msg.meta.durationMs
				m.items[idx].videoW = msg.meta.videoW
				m.items[idx].videoH = msg.meta.videoH
				delete(m.cards, msg.path)
			}
		}
		return m, m.withWarmTick(m.refreshImages())
	case warmUploadTick:
		return m, m.withWarmTick(nil)
	case playStartedMsg:
		if msg.err != nil {
			m.statusMsg = msg.err.Error()
			m.statusErr = true
			return m, nil
		}
		h := msg.handle
		m.players[h.id] = h
		delete(m.cards, h.path)
		return m, func() tea.Msg {
			return playEndedMsg{id: h.id, path: h.path, err: h.wait()}
		}
	case playEndedMsg:
		delete(m.players, msg.id)
		delete(m.cards, msg.path)
		if len(m.players) == 0 && m.confirmQuit {
			m.confirmQuit = false
			m.statusMsg = ""
		}
		if msg.err != nil {
			m.statusMsg = msg.err.Error()
			m.statusErr = true
		}
		return m, nil
	case scrollTick:
		if uint64(msg) != m.motion.generation || !m.motion.pending {
			m.reuseFrame = true
			return m, nil
		}
		m.motion.pending = false
		if m.motion.distance == 0 {
			return m, m.withWarmTick(nil)
		}
		return m, m.advanceScroll()
	case tea.RawMsg:
		m.reuseFrame = true
		return m, nil
	}

	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.applyTheme(msg.IsDark())
	case tea.WindowSizeMsg:
		fd := int(os.Stdout.Fd())
		if ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err == nil &&
			ws.Xpixel > 0 && ws.Ypixel > 0 && ws.Col > 0 && ws.Row > 0 {
			m.cellAspect = (float64(ws.Ypixel) / float64(ws.Row)) / (float64(ws.Xpixel) / float64(ws.Col))
		} else if term.IsTerminal(fd) && os.Getenv("TERM") != "dumb" {
			cmd = tea.Raw(ansi.WindowOp(16))
		}
		m.resize(msg.Width, msg.Height)
	case uv.CellSizeEvent:
		if msg.Width > 0 && msg.Height > 0 {
			m.cellAspect = float64(msg.Height) / float64(msg.Width)
			if m.grid.active() {
				m.grid.cellAspect = m.cellAspect
			}
		}
	case tea.KeyPressMsg:
		m.motion.stop()
		keyStr := msg.String()
		if keyStr == "ctrl+c" {
			m.stopAllPlayers()
			return m, tea.Quit
		}
		if m.searching {
			return m.handleSearchKey(msg)
		}
		if keyStr != "q" && m.confirmQuit {
			m.confirmQuit = false
			m.statusMsg = ""
			m.statusErr = false
		}
		switch keyStr {
		case "q":
			if len(m.players) > 0 && !m.confirmQuit {
				m.confirmQuit = true
				m.statusMsg = fmt.Sprintf("Playing %d video(s) — press q again to stop & quit", len(m.players))
				m.statusErr = false
				return m, nil
			}
			m.stopAllPlayers()
			return m, tea.Quit
		case "enter":
			return m, m.launchSelected()
		case "/":
			m.searching = true
			m.statusMsg = ""
			m.statusErr = false
			return m, m.searchInput.Focus()
		case "esc":
			if m.filterQuery() != "" {
				cur, _ := m.selectedItem()
				m.searchInput.SetValue("")
				m.rebuildFiltered(cur.path)
				m.viewportOffset = 0
				m.clampViewport(true)
			} else if m.showHelp {
				m.showHelp = false
			}
		case "p", "tab":
			m.toggleViewMode()
		case "s":
			m.cycleSort()
		case "r":
			if len(m.filtered) > 1 {
				next := rand.IntN(len(m.filtered) - 1)
				if next >= m.cursor {
					next++
				}
				m.cursor = next
				m.clampViewport(true)
			}
		case "?":
			m.showHelp = !m.showHelp
		default:
			if m.inGridMode() {
				if m.moveGrid(keyStr) {
					m.lastClick = time.Time{}
					before := m.viewportOffset
					m.clampViewport(true)
					distance := m.viewportOffset - before
					if distance != 0 && distance >= -m.grid.strideY() && distance <= m.grid.strideY() {
						m.viewportOffset = before
						m.motion.distance = distance
						return m, m.advanceScroll()
					}
				}
			} else if m.moveTree(keyStr) {
				m.lastClick = time.Time{}
				m.clampViewport(true)
			}
		}
	case tea.MouseWheelMsg:
		if !m.inBody(msg.X, msg.Y) {
			return m, nil
		}
		m.lastClick = time.Time{}
		switch msg.Button {
		case tea.MouseWheelUp:
			return m, m.wheel(-1)
		case tea.MouseWheelDown:
			return m, m.wheel(1)
		}
		return m, nil
	case tea.MouseClickMsg:
		m.motion.stop()
		if msg.Button != tea.MouseLeft {
			m.lastClick = time.Time{}
			return m, nil
		}
		// Header bar clickable buttons (row 1).
		if msg.Y == 1 && !m.searching {
			if m.gridBtn.contains(msg.X) && !m.preview {
				m.toggleViewMode()
				return m, m.refreshImages()
			}
			if m.treeBtn.contains(msg.X) && m.preview {
				m.toggleViewMode()
				return m, m.refreshImages()
			}
			if m.sortBtn.contains(msg.X) {
				m.cycleSort()
				return m, m.refreshImages()
			}
			return m, nil
		}
		if m.searching {
			return m, nil
		}
		index, ok := m.itemAt(msg.X, msg.Y)
		if !ok {
			m.lastClick = time.Time{}
			return m, nil
		}
		m.cursor = index
		double := index == m.lastClickIndex && time.Since(m.lastClick) < 400*time.Millisecond
		m.lastClickIndex, m.lastClick = index, time.Now()
		if double {
			m.lastClick = time.Time{}
			return m, m.launchSelected()
		}
	}

	return m, m.withWarmTick(tea.Batch(cmd, m.refreshImages()))
}

func (m *browser) withWarmTick(cmd tea.Cmd) tea.Cmd {
	if !m.motion.pending && m.images.pendingUploads() > maxOffscreenUploadsPer {
		tick := tea.Tick(time.Second/60, func(time.Time) tea.Msg { return warmUploadTick{} })
		if cmd == nil {
			return tick
		}
		return tea.Batch(cmd, tick)
	}
	return cmd
}

func (m *browser) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.searching = false
		m.searchInput.Blur()
		return m, m.refreshImages()
	case "esc":
		cur, _ := m.selectedItem()
		m.searching = false
		m.searchInput.Blur()
		m.searchInput.SetValue("")
		m.rebuildFiltered(cur.path)
		m.viewportOffset = 0
		m.clampViewport(true)
		return m, m.refreshImages()
	}
	prev := m.searchInput.Value()
	var cmd tea.Cmd
	m.searchInput, cmd = m.searchInput.Update(msg)
	if m.searchInput.Value() != prev {
		m.rebuildFiltered("")
		m.viewportOffset = 0
		m.clampViewport(true)
	}
	return m, tea.Batch(cmd, m.refreshImages())
}

func (m *browser) toggleViewMode() {
	m.preview = !m.preview
	m.cards = nil
	m.resize(m.width, m.height)
}

func (m *browser) cycleSort() {
	cur, _ := m.selectedItem()
	m.sortBy = (m.sortBy + 1) % sortCount
	m.cards = nil
	m.rebuildFiltered(cur.path)
	m.viewportOffset = 0
	m.clampViewport(true)
}

func (m *browser) moveTree(key string) bool {
	n := len(m.filtered)
	if n == 0 {
		return false
	}
	index := m.cursor
	switch key {
	case "up", "k":
		index--
	case "down", "j":
		index++
	case "pgup", "b", "u":
		index -= max(1, m.bodyHeight()-2)
	case "pgdown", "f", "d":
		index += max(1, m.bodyHeight()-2)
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

func (m *browser) inBody(x, y int) bool {
	if y < gridTop || y >= gridTop+m.bodyHeight() {
		return false
	}
	if m.inGridMode() {
		g := m.grid
		left, _ := g.origin(0)
		return x >= left && x < left+g.cols*g.strideX()-gridColumnGap && y < gridTop+g.bodyHeight()
	}
	treeW, _ := m.treePaneWidths()
	return x >= outerPadX && x < outerPadX+treeW
}

func (m *browser) itemAt(x, y int) (int, bool) {
	if !m.inBody(x, y) {
		return 0, false
	}
	row := y - gridTop + m.viewportOffset
	if m.inGridMode() {
		g := m.grid
		left, _ := g.origin(0)
		rx := x - left
		if rx%g.strideX() >= g.width || row%g.strideY() >= g.height {
			return 0, false
		}
		index := row/g.strideY()*g.cols + rx/g.strideX()
		return index, index >= 0 && index < len(m.filtered)
	}
	rows := m.ensureTreeRows()
	if row < 0 || row >= len(rows) {
		return 0, false
	}
	idx := rows[row].item
	return idx, idx >= 0
}

func (m *browser) renderHeader() string {
	w := m.innerWidth()
	m.gridBtn, m.treeBtn, m.sortBtn = hitSpan{}, hitSpan{}, hitSpan{}

	if m.searching {
		countText := fmt.Sprintf("%d / %d", len(m.filtered), len(m.items))
		right := m.muted.Render(countText)
		rightW := ansi.StringWidth(right)
		m.searchInput.SetWidth(max(8, w-rightW-6))
		left := m.searchInput.View()
		gap := max(1, w-ansi.StringWidth(left)-rightW)
		return ansi.Truncate(left+strings.Repeat(" ", gap)+right, w, "…")
	}

	// Build right-side controls: [Grid][Tree] · Sort · Count
	var gridLabel, treeLabel string
	if m.inGridMode() {
		gridLabel = m.pillActive.Render("Grid")
		treeLabel = m.pillInactive.Render("Tree")
	} else {
		gridLabel = m.pillInactive.Render("Grid")
		treeLabel = m.pillActive.Render("Tree")
	}
	sortLabel := m.muted.Render(m.sortBy.label())
	stats := fmt.Sprintf("%d videos · %s", len(m.filtered), videoSize(m.totalSize))
	if m.filterQuery() != "" {
		stats = fmt.Sprintf("%d/%d · “%s”", len(m.filtered), len(m.items), ansi.Truncate(m.filterQuery(), 18, "…"))
	} else if len(m.filtered) == 1 {
		stats = fmt.Sprintf("1 video · %s", videoSize(m.totalSize))
	}
	statsStyled := m.muted.Render(stats)

	sep := m.subtle.Render(" · ")
	var right string
	var gridW, treeW, sortW, sepW int
	gridW = ansi.StringWidth(gridLabel)
	treeW = ansi.StringWidth(treeLabel)
	sortW = ansi.StringWidth(sortLabel)
	sepW = ansi.StringWidth(sep)

	if w >= 68 {
		right = gridLabel + treeLabel + sep + sortLabel + sep + statsStyled
	} else if w >= 44 {
		right = gridLabel + treeLabel + sep + statsStyled
	} else {
		right = statsStyled
	}
	rightW := ansi.StringWidth(right)

	// Record clickable spans for Grid / Tree / Sort pills.
	rightStart := outerPadX + max(0, w-rightW)
	if w >= 44 {
		m.gridBtn = hitSpan{rightStart, rightStart + gridW}
		m.treeBtn = hitSpan{rightStart + gridW, rightStart + gridW + treeW}
	}
	if w >= 68 {
		sStart := rightStart + gridW + treeW + sepW
		m.sortBtn = hitSpan{sStart, sStart + sortW}
	}

	brand := m.brandStyle.Render("◆ VAULT")
	playBadge := ""
	if n := len(m.players); n > 0 {
		playBadge = "  " + m.playingStyle.Render(fmt.Sprintf("▶ %d playing", n))
	}

	leftBudget := w - rightW - 2
	locBudget := leftBudget - ansi.StringWidth(brand) - ansi.StringWidth(playBadge) - 2
	left := brand
	if locBudget >= 6 {
		left += "  " + m.muted.Render(ansi.Truncate(m.shortRoot, locBudget, "…"))
	}
	left += playBadge

	gap := max(1, w-ansi.StringWidth(left)-rightW)
	return ansi.Truncate(left+strings.Repeat(" ", gap)+right, w, "…")
}

func (m *browser) renderScrollbar(bodyH int) []string {
	bar := make([]string, bodyH)
	var total, visible int
	if m.inGridMode() {
		total = m.grid.totalLines(len(m.filtered))
		visible = m.grid.bodyHeight()
	} else {
		total = len(m.ensureTreeRows())
		visible = bodyH
	}
	if total <= visible || bodyH <= 1 {
		for i := range bar {
			bar[i] = " "
		}
		return bar
	}
	maxOff := max(1, total-visible)
	thumbH := max(1, bodyH*visible/total)
	if thumbH >= bodyH {
		thumbH = max(1, bodyH-1)
	}
	thumbStart := (m.viewportOffset * (bodyH - thumbH)) / maxOff
	thumbStart = max(0, min(bodyH-thumbH, thumbStart))
	track := m.scrollTrack.Render("│")
	thumb := m.scrollThumb.Render("┃")
	for i := range bodyH {
		if i >= thumbStart && i < thumbStart+thumbH {
			bar[i] = thumb
		} else {
			bar[i] = track
		}
	}
	return bar
}

func (m *browser) renderFooter() string {
	w := m.innerWidth()
	if m.statusMsg != "" {
		style := m.accentStyle
		if m.statusErr {
			style = m.errorStyle
		}
		return ansi.Truncate(style.Render(m.statusMsg), w, "…")
	}

	hint := func(k, desc string) string {
		return m.keyStyle.Render(k) + " " + m.muted.Render(desc)
	}
	sep := m.subtle.Render("  ·  ")

	var parts []string
	switch {
	case m.searching:
		parts = []string{hint("enter", "apply"), hint("esc", "clear")}
	case m.showHelp:
		parts = []string{
			hint("pgup/dn", "page"),
			hint("g/G", "top/end"),
			hint("r", "random"),
			hint("s", "sort"),
			hint("esc", "clear filter"),
			hint("?", "back"),
		}
	default:
		modeLabel := "tree"
		if !m.inGridMode() {
			modeLabel = "grid"
		}
		parts = []string{
			hint("←↑↓→", "move"),
			hint("↵", "play"),
			hint("/", "search"),
			hint("p", modeLabel),
			hint("s", "sort"),
			hint("r", "random"),
			hint("q", "quit"),
			hint("?", "more"),
		}
	}
	left := strings.Join(parts, sep)

	// Right-side selection position indicator (e.g. 3 / 42).
	var posText string
	if len(m.filtered) > 0 {
		posText = m.muted.Render(fmt.Sprintf("%d / %d", m.cursor+1, len(m.filtered)))
	}
	posW := ansi.StringWidth(posText)
	if posW > 0 && ansi.StringWidth(left)+2+posW <= w {
		gap := w - ansi.StringWidth(left) - posW
		return left + strings.Repeat(" ", gap) + posText
	}
	return ansi.Truncate(left, w, "…")
}

func (m *browser) View() tea.View {
	if m.reuseFrame && m.lastFrame.Content != "" {
		return m.lastFrame
	}
	graphics := m.paintImages()

	innerW := m.innerWidth()
	bodyH := m.bodyHeight()
	pad := strings.Repeat(" ", outerPadX)

	var bodyLines []string
	if m.inGridMode() {
		bodyLines = m.renderGridBody()
	} else {
		bodyLines = m.renderTreeBody()
	}

	var scroll []string
	if m.hasScrollbar() {
		scroll = m.renderScrollbar(bodyH)
	}

	var screen strings.Builder
	screen.Grow(m.width * m.height)
	// Row 0: top breathing space
	screen.WriteByte('\n')
	// Row 1: unified header
	screen.WriteString(pad)
	screen.WriteString(m.renderHeader())
	screen.WriteByte('\n')
	// Row 2: crisp horizontal rule
	screen.WriteString(pad)
	screen.WriteString(m.ruleStyle.Render(strings.Repeat("─", innerW)))
	screen.WriteByte('\n')
	// Rows 3 .. height-3: body (exact contentWidth) + optional 1-col scrollbar
	for i := range bodyH {
		screen.WriteString(pad)
		if i < len(bodyLines) {
			screen.WriteString(bodyLines[i])
		}
		if scroll != nil {
			screen.WriteByte(' ')
			screen.WriteString(scroll[i])
		}
		screen.WriteByte('\n')
	}
	// Row height-2: unified footer
	screen.WriteString(pad)
	screen.WriteString(m.renderFooter())
	// Row height-1: bottom breathing space
	screen.WriteByte('\n')

	v := tea.NewView(screen.String())
	v.AltScreen = true
	v.DisableScrollOptimization = m.images.native && (m.inGridMode() || m.treeInspectorActive())
	v.MouseMode = tea.MouseModeCellMotion
	m.lastFrame = v
	v.FrameOutput = graphics
	return v
}

func browse(root string, items []entry) error {
	if len(items) == 0 {
		fmt.Println("No videos.")
		return nil
	}
	if _, err := exec.LookPath("iina"); err != nil {
		return fmt.Errorf("IINA is required (install IINA and its command-line tool)")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return fmt.Errorf("browse requires a terminal")
	}
	m := newBrowser(root, items)
	defer func() {
		m.stopAllPlayers()
		m.images.close(os.Stdout)
		m.motion.stop()
	}()
	_, err := tea.NewProgram(m).Run()
	return err
}
