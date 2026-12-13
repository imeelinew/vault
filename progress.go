package main

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	bprogress "charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

type progress struct {
	mu                      sync.Mutex
	total, completed        int
	previews, ready, reused int
	stage                   string
	fileSize, copied        int64
	unlock, terminal        bool
	last                    time.Time
}

func newProgress(items []entry, unlock bool) *progress {
	p := &progress{unlock: unlock,
		terminal: term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("TERM") != "dumb"}
	for _, e := range items {
		if e.locked == unlock {
			p.total++
		}
	}
	if !unlock {
		p.previews = len(items)
	}
	if p.total > 0 {
		p.draw(false, nil)
	}
	return p
}

func (p *progress) startFile(size int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fileSize = size
}

func (p *progress) add(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.copied += int64(n)
	p.tick()
}

func (p *progress) fileDone() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.completed++
	p.copied, p.fileSize = 0, 0
	p.tick()
}

func (p *progress) cacheStage(stage string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stage != stage {
		p.stage = stage
		p.draw(false, nil)
	}
}

func (p *progress) previewDone(reused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ready++
	if reused {
		p.reused++
	}
	p.tick()
}

func (p *progress) tick() {
	if p.terminal && time.Since(p.last) >= 80*time.Millisecond {
		p.draw(false, nil)
	}
}

func (p *progress) finish(err error) { p.draw(true, err) }

func (p *progress) draw(final bool, err error) {
	var labels []string
	if p.total > 0 {
		verb := "Encrypting"
		if p.unlock {
			verb = "Restoring"
		}
		if final || p.completed == p.total {
			verb = "Encrypted"
			if p.unlock {
				verb = "Restored"
			}
		}
		labels = append(labels, fmt.Sprintf("%s %d/%d", verb, p.completed, p.total))
	}
	if p.previews > 0 && (p.stage != "" || final) {
		stage := p.stage
		if final || p.ready == p.previews {
			stage = "Previews ready"
		}
		labels = append(labels, fmt.Sprintf("%s %d/%d", stage, p.ready, p.previews))
	}
	if final && p.reused > 0 {
		labels = append(labels, fmt.Sprintf("%d cached", p.reused))
	}
	color := lipgloss.Color("#60A5FA")
	if err != nil {
		color = lipgloss.Color("#F87171")
		labels = append(labels, "Errors")
	}
	status := strings.Join(labels, " · ")
	if !p.terminal {
		fmt.Fprintln(os.Stderr, status)
		return
	}
	p.last = time.Now()
	width, _, sizeErr := term.GetSize(int(os.Stderr.Fd()))
	if sizeErr != nil {
		width = 80
	}
	done := float64(p.completed) + 0.25*float64(p.ready)
	if p.fileSize > 0 {
		done += float64(p.copied) / float64(p.fileSize)
	}
	fraction := done / (float64(p.total) + 0.25*float64(p.previews))
	label := lipgloss.NewStyle().Foreground(color).Bold(true).Render(status)
	if available := width - ansi.StringWidth(status) - 10; available >= 4 {
		bar := bprogress.New(bprogress.WithWidth(min(36, available)),
			bprogress.WithoutPercentage(), bprogress.WithColors(color, lipgloss.Color("#93C5FD")))
		label += fmt.Sprintf("  %s %3d%%", bar.ViewAs(fraction), int(100*fraction))
	}
	if os.Getenv("NO_COLOR") != "" {
		label = ansi.Strip(label)
	}
	fmt.Fprint(os.Stderr, "\r\x1b[2K", ansi.Truncate(label, max(1, width-1), "…"))
	if final {
		fmt.Fprintln(os.Stderr)
	}
}
