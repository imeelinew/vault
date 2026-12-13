package main

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// Terminal wheel reports already include macOS momentum. Move one line
// immediately, then coalesce bursts at 60Hz with a short easing tail.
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
	return tea.Batch(m.refreshImages(), tea.Tick(time.Second/60, func(time.Time) tea.Msg { return tick }))
}
