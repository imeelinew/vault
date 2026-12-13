package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestDirectoryTreeRenderingClicksAndInspector(t *testing.T) {
	t.Setenv("TERM", "dumb")
	t.Setenv("TMUX", "test")
	m := newBrowser("/videos", []entry{
		{path: "/videos/root.mp4", name: "root.mp4", size: 20 << 20, durationMs: 95_000, videoW: 1920, videoH: 1080, locked: true},
		{path: "/videos/Other/c.mp4", name: "c.mp4", size: 30 << 20, locked: true},
		{path: "/videos/ASMR/b.mp4", name: "b.mp4", size: 40 << 20, locked: true},
		{path: "/videos/ASMR/Soft/a.mp4", name: "a.mp4", size: 50 << 20, durationMs: 245_000, videoW: 1280, videoH: 720, locked: true},
	})
	m.preview = false
	m.previewAllowed = true
	m.resize(120, 30)

	if !m.treeInspectorActive() {
		t.Fatal("expected split-pane inspector on wide terminal")
	}

	frame := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(frame) != 30 {
		t.Fatalf("expected 30 lines, got %d", len(frame))
	}
	if !strings.Contains(frame[gridTop], "├─ ▾ ASMR") || !strings.Contains(frame[gridTop+1], "│  ├─ ▾ Soft") {
		t.Fatalf("missing nested directory branches:\n%s", strings.Join(frame, "\n"))
	}
	if _, ok := m.itemAt(4, gridTop); ok {
		t.Fatal("directory heading should not be clickable")
	}

	want := []string{"a.mp4", "b.mp4", "c.mp4", "root.mp4"}
	for index, name := range want {
		if m.items[index].name != name {
			t.Fatalf("keyboard and tree order differ: got %s want %s", m.items[index].name, name)
		}
	}

	// Verify 1-line-per-video compact rows and click hit-testing.
	for row, line := range m.ensureTreeRows() {
		if line.item < 0 {
			continue
		}
		if !strings.Contains(frame[gridTop+row], want[line.item]) {
			t.Fatalf("video %s missing at row %d: %s", want[line.item], row, frame[gridTop+row])
		}
		m.Update(tea.MouseClickMsg{X: 5, Y: gridTop + row, Button: tea.MouseLeft})
		if m.cursor != line.item {
			t.Fatalf("tree click at row %d selected %d, want %d", row, m.cursor, line.item)
		}
	}

	// Inspector shows full metadata for currently selected video (root.mp4).
	rendered := ansi.Strip(m.View().Content)
	if !strings.Contains(rendered, "1920×1080") || !strings.Contains(rendered, "1:35") {
		t.Fatalf("inspector missing metadata:\n%s", rendered)
	}

	// Multi-term search preserves matching directory ancestry.
	m.Update(tea.KeyPressMsg{Text: "/", Code: '/'})
	for _, r := range "soft a" {
		m.Update(tea.KeyPressMsg{Text: string(r), Code: r})
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.filtered) != 1 || m.items[m.filtered[0]].name != "a.mp4" {
		t.Fatalf("multi-term filter failed: %v", m.filtered)
	}
	filtered := ansi.Strip(m.View().Content)
	if !strings.Contains(filtered, "└─ ▾ ASMR") || !strings.Contains(filtered, "└─ ▾ Soft") || strings.Contains(filtered, "Other") {
		t.Fatalf("search did not preserve matching ancestry:\n%s", filtered)
	}

	// Header pill clicks toggle Grid / Tree and Sort mode.
	m.Update(tea.MouseClickMsg{X: m.gridBtn.x1 + 1, Y: 1, Button: tea.MouseLeft})
	if !m.inGridMode() {
		t.Fatal("clicking Grid header pill did not switch to grid")
	}
	m.Update(tea.MouseClickMsg{X: m.treeBtn.x1 + 1, Y: 1, Button: tea.MouseLeft})
	if m.inGridMode() {
		t.Fatal("clicking Tree header pill did not switch to tree")
	}
	m.Update(tea.MouseClickMsg{X: m.sortBtn.x1 + 1, Y: 1, Button: tea.MouseLeft})
	if m.sortBy != sortSize {
		t.Fatalf("clicking Sort header pill did not cycle sort, got %v", m.sortBy)
	}
}
