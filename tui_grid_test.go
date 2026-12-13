package main

import (
	"fmt"
	"math"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestGridGeometry(t *testing.T) {
	m := mouseBrowser(t, 31)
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
				t.Errorf("frame too wide: %q", line)
			}
		}
		for i, item := range m.gridItems() {
			x, y := g.origin(i)
			if idx, ok := m.itemAt(x+1, y+1); !ok || idx != i {
				t.Errorf("click %v at %d,%d resolved to %d,%t", size, x, y, idx, ok)
			}
			if !strings.Contains(ansi.Cut(frame[y+g.height-3], x, x+g.width), item.(videoItem).name) {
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

func TestGridNavigation(t *testing.T) {
	m := mouseBrowser(t, 13)
	m.preview = true
	m.resize(120, 36)
	defer m.images.close(&strings.Builder{})
	key := func(k rune) { m.Update(tea.KeyPressMsg{Code: k}) }
	key(tea.KeyRight)
	key(tea.KeyDown)
	if m.list.Index() != 4 {
		t.Fatal("arrow keys should move by cell and row")
	}
	key(tea.KeyDown)
	if m.list.Index() != 7 || m.viewportOffset <= 0 || m.viewportOffset >= m.grid.strideY() {
		t.Fatal("selection should update immediately while the viewport follows")
	}
	finishScroll(t, m)
	if m.list.Index() != 7 || m.viewportOffset != m.grid.strideY() {
		t.Fatal("did not follow selection")
	}
	m.Update(tea.MouseWheelMsg{X: 5, Y: gridTop + 1, Button: tea.MouseWheelDown})
	if m.viewportOffset != m.grid.strideY()+1 || m.list.Index() != 7 {
		t.Fatal("wheel should scroll one terminal line independently")
	}
	key(tea.KeyEnd)
	if m.list.Index() != 12 || m.viewportOffset != 3*m.grid.strideY() {
		t.Fatal("end should expose the final row")
	}
	if _, ok := m.itemAt(50, gridTop+m.grid.strideY()+1); ok {
		t.Fatal("empty cell accepted a click")
	}
	key('p')
	if m.grid.active() || m.list.Index() != 12 {
		t.Fatal("tree toggle lost selection")
	}
	key('p')
	if !m.grid.active() || m.list.Index() != 12 || m.viewportOffset != 3*m.grid.strideY() {
		t.Fatal("grid toggle lost selection")
	}
	m.list.SetFilterText("01")
	m.clampViewport(true)
	click := tea.MouseClickMsg{Button: tea.MouseLeft, X: 50, Y: gridTop + 1}
	m.Update(click)
	m.Update(click)
	if m.chosen == nil || m.chosen.name != "video-010.mp4" {
		t.Fatalf("wrong filtered video chosen: %v", m.chosen)
	}
}

func TestGridSpacing(t *testing.T) {
	m := mouseBrowser(t, 50)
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
		if _, ok := m.itemAt(x+1, y+g.height); ok || strings.TrimSpace(frame[y+g.height]) != "" {
			t.Fatal("row gap is not empty")
		}
	}
}

func TestGridImageAspectRatio(t *testing.T) {
	m := mouseBrowser(t, 0)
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
			// Both initial transmission and redisplay from the terminal cache
			// must leave the other dimension to the graphics protocol.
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
