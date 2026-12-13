package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

const (
	gridCacheSize = 48 // Retain at least the visible page, even for very large windows.
	gridLoadLimit = 3
)

type placement struct {
	x, y, w, h       int
	fitWidth         bool
	sourceY, sourceH int
}

func (g gridLayout) position(index, width, height int) placement {
	x, y := g.origin(index)
	w, h := g.width-2, g.height-4
	// The unconstrained dimension is only an estimate for centering and
	// text-mode previews. Kitty computes it from the PNG in actual pixels.
	colsPerRow := float64(width) / float64(height) * g.cellAspect
	fitWidth := float64(w) <= float64(h)*colsPerRow
	cols, rows := w, h
	if fitWidth {
		rows = max(1, int(math.Round(float64(w)/colsPerRow)))
	} else {
		cols = max(1, int(math.Round(float64(h)*colsPerRow)))
	}
	return placement{
		x: x + 2 + (w-cols)/2, y: y + 2 + (h-rows)/2,
		w: cols, h: rows, fitWidth: fitWidth,
	}
}

type gridImage struct {
	id, width, height int
	data              []byte
	pixels            image.Image
	status            string
	pos               placement
	lastSeen          int
	blocks            string
}

type gridImages struct {
	native               bool
	cache                map[string]*gridImage
	loading              map[string]context.CancelFunc
	nextID, frame, limit int
}

func newGridImages(native bool) gridImages {
	return gridImages{native: native, cache: make(map[string]*gridImage),
		loading: make(map[string]context.CancelFunc), nextID: previewImageID}
}

type gridImageMsg struct {
	path string
	img  *gridImage
}

func loadGridImage(ctx context.Context, e entry, native bool) gridImageMsg {
	var data []byte
	var err error
	img := &gridImage{}
	if e.locked {
		data, err = readThumbnailCache(e)
	} else {
		// Plain videos have no on-disk cache. Keep their frames in memory only.
		data, err = thumbnail(ctx, e)
	}
	if ctx.Err() == context.Canceled {
		clear(data)
		return gridImageMsg{e.path, nil}
	}
	if err == nil && native {
		var cfg image.Config
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
		if err == nil {
			img.data, img.width, img.height = data, cfg.Width, cfg.Height
		}
	} else if err == nil {
		// Decode off the UI thread and reuse pixels on resize.
		img.pixels, err = png.Decode(bytes.NewReader(data))
		clear(data)
		if err == nil {
			img.width, img.height = img.pixels.Bounds().Dx(), img.pixels.Bounds().Dy()
		}
	}
	if err != nil {
		clear(data)
		img.status = "No preview"
		if e.locked {
			img.status = "Run vault lock"
		}
	}
	return gridImageMsg{e.path, img}
}

func (s *gridImages) loaded(msg gridImageMsg) {
	s.loading[msg.path]()
	delete(s.loading, msg.path)
	if msg.img != nil {
		s.cache[msg.path] = msg.img
	}
}

// The first and last rows may only be partly visible. Crop the source PNG
// in the terminal, keeping the same scale as the full placement. Coordinates
// for Kitty are one-based, with an exclusive bottom edge here.
func (g gridLayout) clippedPosition(i, shift, width, height int) placement {
	pos := g.position(i, width, height)
	pos.y -= shift
	top, bottom := gridTop+1, gridTop+1+g.bodyHeight()
	if pos.y >= bottom || pos.y+pos.h <= top {
		return placement{}
	}
	if pos.y >= top && pos.y+pos.h <= bottom {
		return pos
	}
	pixelsPerRow := float64(height) / float64(pos.h)
	if pos.fitWidth {
		pixelsPerRow = float64(width) * g.cellAspect / float64(pos.w)
	}
	start := max(0, top-pos.y)
	end := min(pos.h, bottom-pos.y)
	pos.sourceY = int(math.Round(float64(start) * pixelsPerRow))
	stop := height
	if end < pos.h {
		stop = int(math.Floor(float64(end) * pixelsPerRow))
	}
	pos.sourceH = stop - pos.sourceY
	if pos.sourceH <= 0 {
		return placement{}
	}
	pos.y += start
	pos.h = end - start
	return pos
}

// Load the visible cards first, then warm one adjacent row on either side.
// Only the visible window and its neighbors are kept in the loading queue.
func (m *browser) refreshGrid() tea.Cmd {
	s := &m.images
	s.frame++
	var commands []tea.Cmd
	wanted := make(map[string]bool)
	request := func(items []list.Item) {
		for _, item := range items {
			e := item.(videoItem).entry
			wanted[e.path] = true
			if img := s.cache[e.path]; img != nil {
				img.lastSeen = s.frame
			} else if s.loading[e.path] == nil && len(s.loading) < gridLoadLimit {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				s.loading[e.path] = cancel
				native := s.native
				commands = append(commands, func() tea.Msg { return loadGridImage(ctx, e, native) })
			}
		}
	}
	if g := m.grid; g.active() {
		items := m.list.VisibleItems()
		first, _ := m.gridWindow()
		first = min(first, len(items))
		window := m.gridItems()
		end := first + len(window)
		request(window)
		request(items[end:min(end+g.cols, len(items))])
		request(items[max(0, first-g.cols):first])
	}
	s.limit = max(gridCacheSize, len(wanted))
	for path, cancel := range s.loading {
		if !wanted[path] {
			cancel()
		}
	}
	return tea.Batch(commands...)
}

func (m *browser) paintGrid() string {
	s := &m.images
	if len(s.cache) == 0 {
		return ""
	}
	var out bytes.Buffer
	for len(s.cache) > max(gridCacheSize, s.limit) {
		var oldest string
		for path, img := range s.cache {
			if oldest == "" || img.lastSeen < s.cache[oldest].lastSeen {
				oldest = path
			}
		}
		img := s.cache[oldest]
		if img.id != 0 {
			deletePreview(&out, img.id, true)
		}
		clear(img.data)
		delete(s.cache, oldest)
	}

	placements := make(map[*gridImage]placement)
	if m.grid.active() {
		_, shift := m.gridWindow()
		for i, item := range m.gridItems() {
			img := s.cache[item.(videoItem).path]
			if img == nil || img.status != "" {
				continue
			}
			if s.native {
				placements[img] = m.grid.clippedPosition(i, shift, img.width, img.height)
			} else {
				// Color blocks are sliced together with the card's text.
				pos := m.grid.position(i, img.width, img.height)
				if img.pos.w != pos.w || img.pos.h != pos.h {
					img.blocks = colorBlocks(img.pixels, pos.w, pos.h)
					delete(m.cards, item.(videoItem).path)
					img.pos = pos
				}
			}
		}
	}
	for _, img := range s.cache {
		if img.id != 0 && img.pos.w > 0 && placements[img] != img.pos {
			deletePreview(&out, img.id, false)
			img.pos = placement{}
		}
	}
	for img, pos := range placements {
		if pos.w == 0 || pos == img.pos {
			continue
		}
		if img.id == 0 {
			img.id = s.nextID
			s.nextID++
		}
		renderPreview(&out, img.id, img.data, pos)
		clear(img.data)
		img.data = nil
		img.pos = pos
	}
	// Don't spend bandwidth on offscreen uploads during a flick.
	if s.native && m.grid.active() && !m.motion.pending {
		for _, img := range s.cache {
			if img.id == 0 && img.lastSeen == s.frame && len(img.data) > 0 {
				img.id = s.nextID
				s.nextID++
				uploadPreview(&out, img.id, img.data, "")
				clear(img.data)
				img.data = nil
			}
		}
	}
	if out.Len() == 0 {
		return ""
	}
	return "\x1b7" + out.String() + "\x1b8"
}

func (s *gridImages) close(w io.Writer) {
	for _, cancel := range s.loading {
		cancel()
	}
	for _, img := range s.cache {
		clear(img.data)
		if img.id != 0 {
			deletePreview(w, img.id, true)
		}
	}
	*s = newGridImages(s.native)
}

// Two sampled pixels per cell for terminals without the Kitty protocol.
func colorBlocks(src image.Image, width, height int) string {
	b := src.Bounds()
	var out strings.Builder
	for y := range height {
		if y > 0 {
			out.WriteByte('\n')
		}
		for x := range width {
			sx := (2*x + 1) * b.Dx() / (2 * width)
			r, g, blue, _ := src.At(sx, (4*y+1)*b.Dy()/(4*height)).RGBA()
			r2, g2, b2, _ := src.At(sx, (4*y+3)*b.Dy()/(4*height)).RGBA()
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀", r>>8, g>>8, blue>>8, r2>>8, g2>>8, b2>>8)
		}
		out.WriteString("\x1b[0m")
	}
	return out.String()
}
