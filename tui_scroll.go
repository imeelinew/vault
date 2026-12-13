package main

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// Terminal wheel reports already include any momentum supplied by macOS.
// Move one line immediately, then merge bursts at the display cadence. Keep
// a short easing tail rather than adding a second inertial scroll.
type scrollMotion struct {
	generation uint64
	pending    bool
	distance   int
}

type scrollTick uint64

func (s *scrollMotion) stop() {
	s.generation++
	s.pending = false
	s.distance = 0
}

func (m *browser) wheel(delta int) tea.Cmd {
	s := &m.motion
	if s.distance*delta < 0 {
		s.stop()
	}
	s.distance += delta
	if s.pending {
		m.reuseFrame = true
		return nil
	}
	return m.advanceScroll()
}

func (m *browser) advanceScroll() tea.Cmd {
	s := &m.motion
	distance := s.distance
	direction := 1
	if distance < 0 {
		direction = -1
		distance = -distance
	}
	// Drain a third of the burst each frame, slowing to one line at a time.
	step := (distance + 2) / 3
	before := m.viewportOffset
	m.viewportOffset += step * direction
	m.clampViewport(false)
	if m.viewportOffset == before {
		s.stop()
		return nil
	}
	s.distance -= step * direction
	s.pending = true
	tick := scrollTick(s.generation)
	return tea.Batch(m.refreshGrid(), tea.Tick(time.Second/60, func(time.Time) tea.Msg { return tick }))
}
