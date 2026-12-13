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
	m := mouseBrowser(t, 100)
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
	if m.viewportOffset != before-1 || m.list.Index() != 0 {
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
	m := mouseBrowser(t, 32)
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
				if ok || strings.TrimSpace(frame[y]) != "" {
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
	g := layoutGrid(240, 65)
	for _, size := range [][2]int{{480, 270}, {270, 480}, {480, 150}} {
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

func BenchmarkGridScroll(b *testing.B) {
	var items []entry
	for i := range 100 {
		name := fmt.Sprintf("video-%03d.mp4", i)
		items = append(items, entry{path: "/videos/" + name, name: name})
	}
	m := newBrowser("/videos", items)
	m.preview = true
	m.images = newGridImages(true)
	m.resize(260, 70)
	for _, e := range items[:40] {
		m.images.cache[e.path] = &gridImage{width: 480, height: 270, id: m.images.nextID}
		m.images.nextID++
	}
	b.ReportAllocs()
	for b.Loop() {
		m.viewportOffset = (m.viewportOffset + 1) % m.grid.strideY()
		m.refreshGrid()
		_ = m.View()
	}
}
