package main

import (
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
	"golang.org/x/text/unicode/norm"
)

var (
	playKey    = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "play"))
	previewKey = key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "grid"))
)

// Compose display text without changing filenames on disk.
func displayText(s string) string { return norm.NFC.String(s) }

type videoItem struct {
	entry
	dir string
}

func (i videoItem) Title() string { return displayText(i.name) }
func (i videoItem) Description() string {
	state := "VIDEO"
	if i.locked {
		state = "LOCKED"
	}
	return state + "  ·  " + videoSize(i.size)
}
func (i videoItem) FilterValue() string { return displayText(filepath.Join(i.dir, i.name)) }

func videoSize(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.0f KB", float64(n)/1024)
}

type browser struct {
	root               string
	list               list.Model
	width, height      int
	preview            bool
	grid               gridLayout
	cellAspect         float64
	images             gridImages
	chosen             *entry
	delegate           list.DefaultDelegate
	viewportOffset     int // terminal lines in both views
	motion             scrollMotion
	cards              map[string]cardLines
	lastFrame          tea.View
	reuseFrame         bool
	lastClick          time.Time
	lastClickIndex     int
	accent             color.Color
	text, muted, panel lipgloss.Style
	selection          lipgloss.Style
}

func newBrowser(root string, items []entry) *browser {
	videos := make([]list.Item, 0, len(items))
	for _, e := range items {
		dir, _ := filepath.Rel(root, filepath.Dir(e.path))
		videos = append(videos, videoItem{e, dir})
	}
	videos = orderTreeItems(videos)
	d := list.NewDefaultDelegate()
	d.SetSpacing(2)
	l := list.New(videos, d, 76, 20)
	l.SetShowPagination(false)
	l.Title = "Videos"
	l.SetStatusBarItemName("video", "videos")
	l.KeyMap.Quit = key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit"))
	l.KeyMap.AcceptWhileFiltering = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "apply"))
	l.FilterInput.Prompt = "Search  "
	l.FilterInput.Placeholder = "Video or folder name"
	l.AdditionalShortHelpKeys = func() []key.Binding { return []key.Binding{playKey, previewKey} }
	l.AdditionalFullHelpKeys = func() []key.Binding { return []key.Binding{playKey, previewKey} }
	// Keep substring matching and directory searches while using the built-in
	// filter input, results, highlighting, and pagination.
	l.Filter = func(query string, targets []string) []list.Rank {
		query = strings.ToLower(displayText(query))
		var ranks []list.Rank
		for index, target := range targets {
			if strings.Contains(strings.ToLower(displayText(target)), query) {
				ranks = append(ranks, list.Rank{Index: index})
			}
		}
		return ranks
	}
	native := graphicsSupported()
	m := &browser{
		root: root, list: l, images: newGridImages(native),
		preview: native || (os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == ""),
	}
	m.applyTheme(true)
	m.resize(80, 24)
	return m
}

func (m *browser) applyTheme(dark bool) {
	m.cards = nil
	pick := lipgloss.LightDark(dark)
	m.accent = pick(lipgloss.Color("#2563EB"), lipgloss.Color("#60A5FA"))
	m.text = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#1F2937"), lipgloss.Color("#DDDDDD")))
	m.muted = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#526174"), lipgloss.Color("#8892A6")))
	m.panel = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(pick(lipgloss.Color("#64748B"), lipgloss.Color("#3B4558")))

	d := list.NewDefaultDelegate()
	d.SetSpacing(2)
	d.Styles = list.NewDefaultItemStyles(dark)
	m.selection = lipgloss.NewStyle().Background(pick(lipgloss.Color("#DBEAFE"), lipgloss.Color("#1E3A5F")))
	d.Styles.SelectedTitle = m.selection.Foreground(pick(lipgloss.Color("#1E3A8A"), lipgloss.Color("#EFF6FF"))).Bold(true).PaddingLeft(2)
	d.Styles.SelectedDesc = m.selection.Foreground(pick(lipgloss.Color("#1D4ED8"), lipgloss.Color("#BFDBFE"))).PaddingLeft(2)
	if !dark {
		d.Styles.NormalDesc = d.Styles.NormalDesc.Foreground(m.muted.GetForeground())
		d.Styles.DimmedTitle = d.Styles.DimmedTitle.Foreground(m.muted.GetForeground())
		d.Styles.DimmedDesc = d.Styles.DimmedDesc.Foreground(m.muted.GetForeground())
	}
	m.list.SetDelegate(d)
	m.delegate = d
	m.list.Styles = list.DefaultStyles(dark)
	m.list.Styles.Title = lipgloss.NewStyle().Foreground(pick(lipgloss.Color("#FFFFFF"), lipgloss.Color("#0F172A"))).Background(m.accent).Bold(true).Padding(0, 1)
	m.list.Help.Styles = help.DefaultStyles(dark)
	m.list.Help.Styles.ShortKey = lipgloss.NewStyle().Foreground(m.accent)
	m.list.Help.Styles.FullKey = m.list.Help.Styles.ShortKey
	if !dark {
		m.list.Styles.StatusBar = m.list.Styles.StatusBar.Foreground(m.muted.GetForeground())
		m.list.Styles.StatusEmpty = m.muted
		m.list.Styles.NoItems = m.muted
		m.list.Styles.StatusBarFilterCount = m.muted
		m.list.Styles.StatusBarActiveFilter = m.text
		m.list.Help.Styles.ShortDesc, m.list.Help.Styles.FullDesc = m.muted, m.muted
		m.list.Help.Styles.ShortSeparator, m.list.Help.Styles.FullSeparator = m.muted, m.muted
		m.list.Help.Styles.Ellipsis = m.muted
	}
	m.list.Paginator.ActiveDot = m.list.Styles.ActivePaginationDot.String()
	m.list.Paginator.InactiveDot = m.list.Styles.InactivePaginationDot.String()
	input := m.list.Styles.Filter
	input.Focused.Text, input.Blurred.Text = m.text, m.text
	input.Focused.Prompt = lipgloss.NewStyle().Foreground(m.accent)
	input.Blurred.Prompt = input.Focused.Prompt
	input.Cursor.Color = m.accent
	m.list.FilterInput.SetStyles(input)
}

func (m *browser) resize(width, height int) {
	m.motion.stop()
	m.width, m.height = width, height
	previous := m.grid
	m.grid = gridLayout{}
	if m.preview {
		m.grid = layoutGrid(width, height)
		if m.grid.active() && m.cellAspect > 0 {
			m.grid.cellAspect = m.cellAspect
		}
	}
	m.list.SetSize(max(8, width-4), max(6, height-4))
	if previous != m.grid {
		m.cards = nil
		m.viewportOffset = 0
		m.lastClick = time.Time{}
	}
	m.clampViewport(previous != m.grid)
}

func (m *browser) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, m.refreshGrid())
}

func (m *browser) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.reuseFrame = false
	switch msg := msg.(type) {
	case gridImageMsg:
		m.images.loaded(msg)
		return m, m.refreshGrid()
	case scrollTick:
		if uint64(msg) != m.motion.generation || !m.motion.pending {
			m.reuseFrame = true
			return m, nil
		}
		m.motion.pending = false
		if m.motion.distance == 0 {
			// One final frame can warm the terminal cache after scrolling.
			return m, nil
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
		// Some terminals report pixel dimensions through the PTY, others
		// respond to the cell-size query with a CellSizeEvent.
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
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if !m.list.SettingFilter() {
			switch msg.String() {
			case "enter":
				if item, ok := m.list.SelectedItem().(videoItem); ok {
					e := item.entry
					m.chosen = &e
					return m, tea.Quit
				}
			case "p":
				m.preview = !m.preview
				m.resize(m.width, m.height)
				return m, m.refreshGrid()
			}
		}
		if m.grid.active() && !m.list.SettingFilter() && m.moveGrid(msg.String()) {
			m.lastClick = time.Time{}
			before := m.viewportOffset
			m.clampViewport(true)
			// Keep selection immediate. Ease a short reveal, but jump directly
			// when navigating to a distant page or an off-screen selection.
			distance := m.viewportOffset - before
			if distance != 0 && distance >= -m.grid.strideY() && distance <= m.grid.strideY() {
				m.viewportOffset = before
				m.motion.distance = distance
				return m, m.advanceScroll()
			}
			return m, m.refreshGrid()
		}
		keys := m.list.KeyMap
		follow := m.list.SettingFilter() || key.Matches(msg,
			keys.CursorUp, keys.CursorDown, keys.PrevPage, keys.NextPage,
			keys.GoToStart, keys.GoToEnd, keys.Filter, keys.ClearFilter)
		m.list, cmd = m.list.Update(msg)
		m.lastClick = time.Time{}
		m.clampViewport(follow)
	case tea.MouseWheelMsg:
		if !m.inLibrary(msg.X, msg.Y) {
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
		index, ok := m.itemAt(msg.X, msg.Y)
		if msg.Button != tea.MouseLeft || !ok || m.list.SettingFilter() {
			m.lastClick = time.Time{}
			return m, nil
		}
		m.list.Select(index)
		double := index == m.lastClickIndex && time.Since(m.lastClick) < 400*time.Millisecond
		m.lastClickIndex, m.lastClick = index, time.Now()
		if double {
			e := m.list.SelectedItem().(videoItem).entry
			m.chosen = &e
			m.lastClick = time.Time{}
			return m, tea.Quit
		}
	case list.FilterMatchesMsg:
		m.motion.stop()
		m.list, cmd = m.list.Update(msg)
		m.viewportOffset = 0
		m.lastClick = time.Time{}
		m.clampViewport(true)
	default:
		m.list, cmd = m.list.Update(msg)
	}
	return m, tea.Batch(cmd, m.refreshGrid())
}

func (m *browser) View() tea.View {
	if m.reuseFrame && m.lastFrame.Content != "" {
		return m.lastFrame
	}
	graphics := m.paintGrid()
	var content string
	if m.grid.active() {
		// Card lines already carry their styles. Avoid parsing and styling
		// the entire ANSI grid again just to add the outer margins.
		content = "\n  " + strings.ReplaceAll(m.gridView(), "\n", "\n  ") + "\n"
	} else {
		header := lipgloss.NewStyle().Foreground(m.accent).Bold(true).Render("VAULT") + "  " + m.muted.Render(ansi.Truncate(displayText(m.root), max(1, m.width-13), "…"))
		body := lipgloss.NewStyle().Width(m.list.Width()).Render(m.libraryView())
		content = m.text.Margin(1, 2).Render(header + "\n\n" + body)
	}
	v := tea.NewView(content)
	v.AltScreen = true
	v.DisableScrollOptimization = m.grid.active() && m.images.native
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
	for {
		m.chosen = nil
		_, err := tea.NewProgram(m).Run()
		m.images.close(os.Stdout)
		m.motion.stop()
		m.cards = nil
		m.lastFrame = tea.View{}
		m.reuseFrame = false
		if err != nil {
			return err
		}
		if m.chosen == nil {
			return nil
		}
		if err := play(*m.chosen); err != nil {
			return err
		}
	}
}
