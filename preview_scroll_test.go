package main

import (
	"bytes"
	"image"
	"image/png"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

type previewOutput struct {
	sync.Mutex
	bytes.Buffer
}

func (w *previewOutput) Write(p []byte) (int, error) {
	w.Lock()
	defer w.Unlock()
	return w.Buffer.Write(p)
}

func (w *previewOutput) take() string {
	w.Lock()
	defer w.Unlock()
	text := w.Buffer.String()
	w.Buffer.Reset()
	return text
}

// Exercise Bubble Tea's actual terminal renderer: checking only model state
// misses hardware-scroll commands that move an independently painted image.
func TestGridScrollReusesTerminalImages(t *testing.T) {
	m := testBrowser(t, 40)
	m.preview = true
	m.resize(160, 40)
	m.images = newGridImages(true)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	for _, item := range m.items {
		m.images.cache[item.path] = &gridImage{
			width: 16, height: 16, data: bytes.Clone(data.Bytes()),
		}
	}
	capacity := m.grid.rows * m.grid.cols
	stride := m.grid.strideY()
	output := &previewOutput{}
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(output), tea.WithWindowSize(160, 40), tea.WithoutSignalHandler())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	defer func() {
		p.Quit()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			p.Kill()
			t.Error("terminal program did not stop")
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	var initial string
	for strings.Count(initial, "\x1b_Ga=T") < capacity {
		if time.Now().After(deadline) {
			t.Fatal("preview was not painted")
		}
		time.Sleep(10 * time.Millisecond)
		initial += output.take()
	}
	// Wait for paced offscreen pre-upload ticks to complete (4 prefetched images @ 2/frame).
	deadline = time.Now().Add(500 * time.Millisecond)
	for strings.Count(initial, "\x1b_Ga=t,") < m.grid.cols && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
		initial += output.take()
	}
	if got := strings.Count(initial, "\x1b_Ga=t,"); got != m.grid.cols {
		t.Fatalf("expected one prefetched row (%d), got %d cached images", m.grid.cols, got)
	}
	p.Send(tea.KeyPressMsg{Code: tea.KeyRight})
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(output.take(), "\x1b_G") {
		t.Error("moving the selection within a page should not repaint images")
	}
	scroll := regexp.MustCompile("\x1b\\[[0-9;]*[LMSTr]|\x1b[MDE]")
	var frames string
	for _, button := range []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelUp} {
		for range stride {
			p.Send(tea.MouseWheelMsg{X: 5, Y: gridTop + 5, Button: button})
		}
		time.Sleep(240 * time.Millisecond)
		frames += output.take()
	}
	if frames == "" {
		t.Fatal("scroll did not render any frames")
	}
	if command := scroll.FindString(frames); command != "" {
		t.Errorf("scrolling the list emitted terminal scroll command %q", command)
	}
	if got := strings.Count(frames, "\x1b_Ga=T"); got != 0 {
		t.Errorf("expected the entering row to reuse preloaded images, got %d uploads", got)
	}
	if !strings.Contains(frames, ",y=") {
		t.Error("missing partial image placements")
	}
	if !strings.Contains(frames, "\x1b_Ga=p") {
		t.Error("images already in the terminal were not reused")
	}
}
