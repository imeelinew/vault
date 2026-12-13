package main

import (
	"fmt"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func finishScroll(t *testing.T, m *browser) {
	t.Helper()
	for n := 0; m.motion.pending; n++ {
		if n > 8 {
			t.Fatal("scroll animation did not settle")
		}
		m.Update(scrollTick(m.motion.generation))
	}
}

func TestScrollBurstAndReversal(t *testing.T) {
	m := testBrowser(t, 100)
	m.preview = true
	m.resize(160, 40)
	defer m.images.close(io.Discard)
	wheel := func(b tea.MouseButton) { m.Update(tea.MouseWheelMsg{X: 5, Y: gridTop + 1, Button: b}) }
	wheel(tea.MouseWheelDown)
	if m.viewportOffset != 1 {
		t.Fatal("first line should move immediately")
	}
	for range 14 {
		wheel(tea.MouseWheelDown)
	}
	if m.viewportOffset != 1 {
		t.Fatal("wheel burst was not coalesced")
	}
	tick := scrollTick(m.motion.generation)
	m.Update(tick)
	if m.viewportOffset <= 1 || m.viewportOffset >= 15 {
		t.Fatal("expected a partial step")
	}
	before := m.viewportOffset
	wheel(tea.MouseWheelUp)
	if m.viewportOffset != before-1 {
		t.Fatal("reverse direction should respond immediately")
	}
	m.Update(tick)
	finishScroll(t, m)
	if m.viewportOffset != before-1 || m.cursor != 0 {
		t.Fatal("old motion leaked into reversed scroll")
	}
	for range 12 {
		wheel(tea.MouseWheelDown)
	}
	m.Update(tea.MouseClickMsg{X: 6, Y: gridTop + 2, Button: tea.MouseLeft})
	before = m.viewportOffset
	m.Update(scrollTick(m.motion.generation))
	if m.viewportOffset != before || m.motion.pending {
		t.Fatal("click did not interrupt motion")
	}
}

func TestPartialGridRows(t *testing.T) {
	m := testBrowser(t, 32)
	m.preview = true
	m.resize(160, 40)
	g := m.grid
	for offset := 0; offset <= g.strideY()*2; offset++ {
		m.viewportOffset = offset
		frame := strings.Split(ansi.Strip(m.View().Content), "\n")
		if len(frame) != m.height || !strings.Contains(frame[1], "VAULT") || !strings.Contains(frame[m.height-2], "play") {
			t.Fatalf("chrome moved at %d", offset)
		}
		for y := gridTop; y < gridTop+g.bodyHeight(); y++ {
			row := y - gridTop + offset
			idx, ok := m.itemAt(6, y)
			if row%g.strideY() == g.height {
				if ok || strings.TrimSpace(ansi.Cut(frame[y], 0, m.contentWidth())) != "" {
					t.Fatalf("gap became clickable at %d:%d", offset, y)
				}
				continue
			}
			if !ok || idx != row/g.strideY()*g.cols {
				t.Fatalf("hit mismatch at %d:%d", offset, y)
			}
			if row%g.strideY() == g.height-3 && !strings.Contains(frame[y], fmt.Sprintf("video-%03d.mp4", idx)) {
				t.Fatalf("wrong title at %d:%d", offset, y)
			}
		}
	}
}

func TestNativeScrollCropping(t *testing.T) {
	g := layoutGrid(234, 60)
	for _, size := range [][2]int{{400, 225}, {225, 400}, {400, 150}} {
		for _, row := range []int{0, g.rows} {
			cropped := false
			for shift := 0; shift <= g.strideY(); shift++ {
				pos := g.clippedPosition(row*g.cols, shift, size[0], size[1])
				if pos.w == 0 {
					continue
				}
				if pos.y < gridTop+1 || pos.y+pos.h > gridTop+1+g.bodyHeight() || pos.sourceY < 0 || pos.sourceY+pos.sourceH > size[1] {
					t.Fatalf("image outside scroll area: %+v", pos)
				}
				if pos.sourceH > 0 {
					cropped = true
					if (row == 0 && pos.sourceY == 0) || (row != 0 && pos.sourceY != 0) {
						t.Fatalf("cropped wrong edge: %+v", pos)
					}
					var out strings.Builder
					renderPreview(&out, 7, nil, pos)
					if !strings.Contains(out.String(), fmt.Sprintf(",y=%d,h=%d,", pos.sourceY, pos.sourceH)) {
						t.Fatal("missing source crop")
					}
				}
			}
			if !cropped {
				t.Fatalf("%v row %d never partially visible", size, row)
			}
		}
	}
}

func TestTreeViewportScrollAndBounds(t *testing.T) {
	m := testBrowser(t, 60)
	m.preview = false
	m.resize(120, 24)
	for range 10 {
		m.Update(tea.MouseWheelMsg{X: 4, Y: gridTop + 1, Button: tea.MouseWheelDown})
		finishScroll(t, m)
	}
	if m.viewportOffset != 10 || m.cursor != 0 {
		t.Fatalf("offset=%d cursor=%d", m.viewportOffset, m.cursor)
	}
	for range 200 {
		m.Update(tea.MouseWheelMsg{X: 4, Y: gridTop + 1, Button: tea.MouseWheelDown})
	}
	finishScroll(t, m)
	if m.viewportOffset != 60-m.bodyHeight() {
		t.Fatalf("scroll exceeded end: %d vs %d", m.viewportOffset, 60-m.bodyHeight())
	}
	for range 200 {
		m.Update(tea.MouseWheelMsg{X: 4, Y: gridTop + 1, Button: tea.MouseWheelUp})
	}
	finishScroll(t, m)
	if m.viewportOffset != 0 {
		t.Fatalf("scroll exceeded start: %d", m.viewportOffset)
	}
}

func BenchmarkGridScroll(b *testing.B) {
	var items []entry
	for i := range 200 {
		name := fmt.Sprintf("video-%03d.mp4", i)
		items = append(items, entry{path: "/videos/" + name, name: name, size: 100 << 20, durationMs: 120_000, locked: true})
	}
	m := newBrowser("/videos", items)
	m.preview = true
	m.images = newGridImages(true)
	m.resize(260, 70)
	for _, e := range items[:60] {
		m.images.cache[e.path] = &gridImage{width: 400, height: 225, id: m.images.nextID}
		m.images.nextID++
	}
	b.ReportAllocs()
	for b.Loop() {
		m.viewportOffset = (m.viewportOffset + 1) % m.grid.strideY()
		m.refreshImages()
		_ = m.View()
	}
}

func BenchmarkTreeScroll(b *testing.B) {
	var items []entry
	for i := range 500 {
		dir := fmt.Sprintf("/videos/folder-%02d", i%20)
		name := fmt.Sprintf("video-%04d.mp4", i)
		items = append(items, entry{path: dir + "/" + name, name: name, size: 100 << 20, durationMs: 120_000, locked: true})
	}
	m := newBrowser("/videos", items)
	m.preview = false
	m.resize(140, 40)
	b.ReportAllocs()
	for b.Loop() {
		m.viewportOffset = (m.viewportOffset + 1) % 200
		_ = m.View()
	}
}
