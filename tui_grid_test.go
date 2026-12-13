package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func testBrowser(t *testing.T, count int) *browser {
	t.Helper()
	t.Setenv("TERM", "dumb")
	t.Setenv("TMUX", "test")
	items := make([]entry, count)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range items {
		name := fmt.Sprintf("video-%03d.mp4", i)
		items[i] = entry{
			path:       "/videos/" + name,
			name:       name,
			size:       int64((i + 1) * 10 << 20),
			modTime:    base.Add(time.Duration(i) * time.Hour),
			durationMs: uint32((i + 1) * 30_000),
			videoW:     1920,
			videoH:     1080,
			locked:     true,
		}
	}
	m := newBrowser("/videos", items)
	m.playStartFn = func(id uint64, e entry) (*playbackHandle, error) {
		return &playbackHandle{id: id, path: e.path}, nil
	}
	return m
}

func TestGridGeometry(t *testing.T) {
	m := testBrowser(t, 31)
	m.preview = true
	for _, size := range [][2]int{{80, 24}, {120, 36}, {60, 20}, {24, 13}, {150, 59}, {240, 70}, {320, 85}} {
		m.resize(size[0], size[1])
		g := m.grid
		frame := strings.Split(ansi.Strip(m.View().Content), "\n")
		if len(frame) != size[1] {
			t.Errorf("frame %v had %d lines", size, len(frame))
		}
		for _, line := range frame {
			if ansi.StringWidth(line) > size[0] {
				t.Errorf("frame %v too wide (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}
		for i, itemIdx := range m.gridFilteredSlice() {
			item := m.items[itemIdx]
			x, y := g.origin(i)
			if idx, ok := m.itemAt(x+1, y+1); !ok || idx != i {
				t.Errorf("click %v at %d,%d resolved to %d,%t", size, x, y, idx, ok)
			}
			if !strings.Contains(ansi.Cut(frame[y+g.height-3], x, x+g.width), item.name) {
				t.Errorf("%v title missing at %d: %s", size, y+g.height-3, frame[y+g.height-3])
			}
			for _, dims := range [][2]int{{16, 9}, {9, 16}, {2, 1}} {
				pos := g.position(i, dims[0], dims[1])
				if pos.x < x+2 || pos.x+pos.w > x+g.width || pos.y < y+2 || pos.y+pos.h > y+g.height-2 {
					t.Errorf("preview exceeds cell %d: %#v", i, pos)
				}
			}
		}
	}
}

func TestGridNavigationPlaybackAndSort(t *testing.T) {
	m := testBrowser(t, 13)
	m.preview = true
	m.resize(120, 36)
	defer m.images.close(&strings.Builder{})

	var launched []string
	m.playStartFn = func(id uint64, e entry) (*playbackHandle, error) {
		launched = append(launched, e.name)
		return &playbackHandle{id: id, path: e.path}, nil
	}

	press := func(k rune) tea.Cmd {
		_, cmd := m.Update(tea.KeyPressMsg{Code: k})
		return cmd
	}
	press(tea.KeyRight)
	press(tea.KeyDown)
	if m.cursor != 4 {
		t.Fatalf("arrow keys should move by cell and row, got %d", m.cursor)
	}
	press(tea.KeyDown)
	if m.cursor != 7 || m.viewportOffset <= 0 || m.viewportOffset >= m.grid.strideY() {
		t.Fatal("selection should update immediately while the viewport follows")
	}
	finishScroll(t, m)
	if m.cursor != 7 || m.viewportOffset != m.grid.strideY() {
		t.Fatal("did not follow selection")
	}
	m.Update(tea.MouseWheelMsg{X: 5, Y: gridTop + 1, Button: tea.MouseWheelDown})
	if m.viewportOffset != m.grid.strideY()+1 || m.cursor != 7 {
		t.Fatal("wheel should scroll one terminal line independently")
	}
	press(tea.KeyEnd)
	if m.cursor != 12 || m.viewportOffset != 3*m.grid.strideY() {
		t.Fatal("end should expose the final row")
	}
	if _, ok := m.itemAt(50, gridTop+m.grid.strideY()+1); ok {
		t.Fatal("empty cell accepted a click")
	}
	press('p')
	if m.inGridMode() || m.cursor != 12 {
		t.Fatal("tree toggle lost selection")
	}
	press('p')
	if !m.inGridMode() || m.cursor != 12 || m.viewportOffset != 3*m.grid.strideY() {
		t.Fatal("grid toggle lost selection")
	}

	// Search filtering and double-click background playback.
	m.searchInput.SetValue("01")
	m.rebuildFiltered("")
	m.clampViewport(true)
	x1, y1 := m.grid.origin(1)
	click := tea.MouseClickMsg{Button: tea.MouseLeft, X: x1 + 2, Y: y1 + 1}
	m.Update(click)
	_, cmd := m.Update(click)
	if cmd == nil {
		t.Fatal("double click did not launch playback")
	}
	msg := cmd()
	started, ok := msg.(playStartedMsg)
	if !ok || started.err != nil || len(launched) != 1 || launched[0] != "video-010.mp4" {
		t.Fatalf("unexpected playback start: %#v launched=%v", msg, launched)
	}
	m.Update(started)
	if len(m.players) != 1 {
		t.Fatal("active playback not tracked")
	}

	// Pressing q once while playing should ask for confirmation instead of killing stream.
	if quitCmd := press('q'); quitCmd != nil || !m.confirmQuit {
		t.Fatal("first q while playing should request confirmation")
	}
	// Second q quits and stops active streams.
	if quitCmd := press('q'); quitCmd == nil || len(m.players) != 0 {
		t.Fatal("second q should stop streams and quit")
	}

	// Sorting cycles through Size ↓ (largest first).
	m.searchInput.SetValue("")
	m.rebuildFiltered("")
	press('s')
	if m.sortBy != sortSize || m.items[m.filtered[0]].name != "video-012.mp4" {
		t.Fatalf("sort by size failed: mode=%v first=%s", m.sortBy, m.items[m.filtered[0]].name)
	}
}

func TestGridSpacing(t *testing.T) {
	m := testBrowser(t, 50)
	m.preview = true
	for _, tc := range []struct{ width, height, cols int }{
		{80, 24, 2}, {120, 36, 3}, {160, 42, 4}, {240, 65, 5}, {340, 90, 5},
	} {
		m.resize(tc.width, tc.height)
		g := m.grid
		if g.cols != tc.cols || g.rows < 2 {
			t.Fatalf("unexpected layout at %dx%d: %+v", tc.width, tc.height, g)
		}
		x, y := g.origin(0)
		x2, _ := g.origin(1)
		_, y2 := g.origin(g.cols)
		if x2-x-g.width < 2 || y2-y-g.height < 1 {
			t.Fatal("adjacent cards touch")
		}
		frame := strings.Split(ansi.Strip(m.View().Content), "\n")
		for col := x + g.width; col < x2; col++ {
			if _, ok := m.itemAt(col, y+1); ok || ansi.Cut(frame[y+1], col, col+1) != " " {
				t.Fatalf("column gap is not empty at %d", col)
			}
		}
		if _, ok := m.itemAt(x+1, y+g.height); ok || strings.TrimSpace(ansi.Cut(frame[y+g.height], 0, m.contentWidth())) != "" {
			t.Fatal("row gap is not empty")
		}
	}
}

func TestGridImageAspectRatio(t *testing.T) {
	m := testBrowser(t, 0)
	m.preview = true
	m.resize(240, 65)
	for _, cell := range []uv.CellSizeEvent{{Width: 10, Height: 16}, {Width: 9, Height: 22}} {
		m.Update(cell)
		g := m.grid
		for _, dims := range [][2]int{{16, 9}, {9, 16}, {1, 1}, {21, 9}, {4, 3}} {
			pos := g.position(3, dims[0], dims[1])
			ratio := float64(dims[0]) / float64(dims[1])
			w, h := float64((g.width-2)*cell.Width), float64((g.height-4)*cell.Height)
			scale := math.Min(w/float64(dims[0]), h/float64(dims[1]))
			wantCols := int(math.Round(scale * float64(dims[0]) / float64(cell.Width)))
			wantRows := int(math.Round(scale * float64(dims[1]) / float64(cell.Height)))
			if pos.w != wantCols || pos.h != wantRows {
				t.Errorf("image %v in cells %v: got %+v, want %dx%d", dims, cell, pos, wantCols, wantRows)
			}
			want, forbidden := fmt.Sprintf(",r=%d,", wantRows), ",c="
			if ratio >= w/h {
				want, forbidden = fmt.Sprintf(",c=%d,", wantCols), ",r="
			}
			for _, data := range [][]byte{[]byte("image"), nil} {
				var output strings.Builder
				renderPreview(&output, 7, data, pos)
				if s := output.String(); !strings.Contains(s, want) || strings.Contains(s, forbidden) {
					t.Errorf("bad aspect constraint %q for %v, want only %q", s, dims, want)
				}
			}
		}
	}
}
