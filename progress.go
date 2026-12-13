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
	totalBytes, doneBytes   int64
	previews, ready, reused int
	unlock, terminal        bool
	started, last           time.Time
	barWidth                int
	bar                     bprogress.Model
}

func newProgress(items []entry, unlock bool) *progress {
	p := &progress{
		unlock:   unlock,
		terminal: term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("TERM") != "dumb",
		started:  time.Now(),
	}
	for _, e := range items {
		if e.locked == unlock {
			p.total++
			p.totalBytes += e.size
		}
	}
	if !unlock {
		p.previews = len(items)
	}
	if p.total > 0 || p.previews > 0 {
		p.drawLocked(false, nil)
	}
	return p
}

func (p *progress) addBytes(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.doneBytes += int64(n)
	p.tickLocked()
}

func (p *progress) fileDone() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.completed++
	p.tickLocked()
}

func (p *progress) previewDone(reused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ready++
	if reused {
		p.reused++
	}
	p.tickLocked()
}

func (p *progress) tickLocked() {
	if p.terminal && time.Since(p.last) >= 80*time.Millisecond {
		p.drawLocked(false, nil)
	}
}

func (p *progress) finish(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drawLocked(true, err)
}

func (p *progress) fractionLocked() float64 {
	if p.totalBytes > 0 {
		bytePart := float64(p.doneBytes) / float64(p.totalBytes)
		if p.previews == 0 {
			return clamp01(bytePart)
		}
		previewPart := float64(p.ready) / float64(p.previews)
		return clamp01(0.8*bytePart + 0.2*previewPart)
	}
	if p.previews > 0 {
		return clamp01(float64(p.ready) / float64(p.previews))
	}
	if p.total > 0 {
		return clamp01(float64(p.completed) / float64(p.total))
	}
	return 1
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (p *progress) drawLocked(final bool, err error) {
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
	if p.previews > 0 {
		stage := "Previews"
		if final || p.ready == p.previews {
			stage = "Previews ready"
		}
		labels = append(labels, fmt.Sprintf("%s %d/%d", stage, p.ready, p.previews))
	}
	if final && p.reused > 0 {
		labels = append(labels, fmt.Sprintf("%d cached", p.reused))
	}
	if elapsed := time.Since(p.started).Seconds(); elapsed > 0.2 && p.doneBytes > 0 {
		rate := float64(p.doneBytes) / elapsed
		if rate >= 1<<30 {
			labels = append(labels, fmt.Sprintf("%.1f GB/s", rate/(1<<30)))
		} else if rate >= 1<<20 {
			labels = append(labels, fmt.Sprintf("%.0f MB/s", rate/(1<<20)))
		}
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
	fraction := p.fractionLocked()
	label := lipgloss.NewStyle().Foreground(color).Bold(true).Render(status)
	if available := width - ansi.StringWidth(status) - 10; available >= 4 {
		bw := min(32, available)
		if p.barWidth != bw {
			p.barWidth = bw
			p.bar = bprogress.New(
				bprogress.WithWidth(bw),
				bprogress.WithoutPercentage(),
				bprogress.WithColors(color, lipgloss.Color("#93C5FD")),
			)
		}
		label += fmt.Sprintf("  %s %3d%%", p.bar.ViewAs(fraction), int(100*fraction))
	}
	if os.Getenv("NO_COLOR") != "" {
		label = ansi.Strip(label)
	}
	fmt.Fprint(os.Stderr, "\r\x1b[2K", ansi.Truncate(label, max(1, width-1), "…"))
	if final {
		fmt.Fprintln(os.Stderr)
	}
}
