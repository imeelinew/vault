package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestGridGeometry(t *testing.T) {
	m := mouseBrowser(t, 31)
	m.preview = true
	for _, size := range [][2]int{{80, 24}, {120, 36}, {60, 20}, {24, 13}, {150, 59}} {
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
			x, y := 2+(i%g.cols)*g.width, gridTop+i/g.cols*g.height
			if idx, ok := m.itemAt(x+1, y+1); !ok || idx != i {
				t.Errorf("click %v at %d,%d resolved to %d,%t", size, x, y, idx, ok)
			}
			if !strings.Contains(frame[y+g.height-3], item.(videoItem).name) {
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
	m.resize(80, 24)
	defer m.images.close(&strings.Builder{})
	key := func(k rune) { m.Update(tea.KeyPressMsg{Code: k}) }
	key(tea.KeyRight)
	key(tea.KeyDown)
	if m.list.Index() != 4 {
		t.Fatal("arrow keys should move by cell and row")
	}
	key(tea.KeyDown)
	if m.list.Index() != 7 || m.viewportOffset != 1 {
		t.Fatal("did not follow selection")
	}
	m.Update(tea.MouseWheelMsg{X: 5, Y: gridTop + 1, Button: tea.MouseWheelDown})
	if m.viewportOffset != 2 || m.list.Index() != 7 {
		t.Fatal("wheel should scroll a row independently")
	}
	key(tea.KeyEnd)
	if m.list.Index() != 12 || m.viewportOffset != 3 {
		t.Fatal("end should expose the final row")
	}
	if _, ok := m.itemAt(35, gridTop+m.grid.height+1); ok {
		t.Fatal("empty cell accepted a click")
	}
	key('p')
	if m.grid.active() || m.list.Index() != 12 {
		t.Fatal("tree toggle lost selection")
	}
	key('p')
	if !m.grid.active() || m.list.Index() != 12 || m.viewportOffset != 3 {
		t.Fatal("grid toggle lost selection")
	}
	m.list.SetFilterText("01")
	m.clampViewport(true)
	click := tea.MouseClickMsg{Button: tea.MouseLeft, X: 30, Y: gridTop + 1}
	m.Update(click)
	m.Update(click)
	if m.chosen == nil || m.chosen.name != "video-010.mp4" {
		t.Fatalf("wrong filtered video chosen: %v", m.chosen)
	}
}
