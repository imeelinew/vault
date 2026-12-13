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

	tea "charm.land/bubbletea/v2"
)

const (
	gridCacheSize = 48 // Retain at least the visible page, even for very large windows.
	gridLoadLimit = 3
)

type placement struct {
	x, y, w, h int
	fitWidth   bool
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
	native, painting bool
	cache            map[string]*gridImage
	loading          map[string]context.CancelFunc
	nextID, frame    int
}

func newGridImages(native bool) gridImages {
	return gridImages{native: native, cache: make(map[string]*gridImage),
		loading: make(map[string]context.CancelFunc), nextID: previewImageID}
}

type gridImageMsg struct {
	path string
	img  *gridImage
}
type gridPaintMsg struct{}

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

// Coalesce bursts of scrolling and load completions. Only one Kitty command
// batch can be outstanding, so a late paint cannot undo a more recent one.
func (m *browser) refreshGrid() tea.Cmd {
	s := &m.images
	items := m.gridItems()
	if len(items) == 0 && len(s.cache) == 0 && len(s.loading) == 0 {
		return nil
	}
	s.frame++
	var commands []tea.Cmd
	visible := make(map[string]bool, len(items))
	dirty := false
	for index, item := range items {
		e := item.(videoItem).entry
		visible[e.path] = true
		if img := s.cache[e.path]; img != nil {
			img.lastSeen = s.frame
			if img.status == "" && img.pos != m.grid.position(index, img.width, img.height) {
				dirty = true
			}
		} else if s.loading[e.path] == nil && len(s.loading) < gridLoadLimit {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			s.loading[e.path] = cancel
			native := s.native
			commands = append(commands, func() tea.Msg { return loadGridImage(ctx, e, native) })
		}
	}
	for path, cancel := range s.loading {
		if !visible[path] {
			cancel()
		}
	}
	for _, img := range s.cache {
		if s.native && img.lastSeen != s.frame && img.pos.w != 0 {
			dirty = true
		}
	}
	if !s.painting && (dirty || len(s.cache) > max(gridCacheSize, len(items))) {
		s.painting = true
		commands = append(commands, tea.Tick(20*time.Millisecond, func(time.Time) tea.Msg { return gridPaintMsg{} }))
	}
	return tea.Batch(commands...)
}

func (m *browser) paintGrid() tea.Cmd {
	s := &m.images
	var out bytes.Buffer
	items := m.gridItems()
	for len(s.cache) > max(gridCacheSize, len(items)) {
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
	for _, img := range s.cache {
		if img.id != 0 && img.lastSeen != s.frame && img.pos.w > 0 {
			deletePreview(&out, img.id, false)
			img.pos = placement{}
		}
	}
	for i, item := range items {
		img := s.cache[item.(videoItem).path]
		if img == nil || img.status != "" {
			continue
		}
		pos := m.grid.position(i, img.width, img.height)
		if pos == img.pos {
			continue
		}
		if !s.native {
			if img.pos.w != pos.w || img.pos.h != pos.h {
				img.blocks = colorBlocks(img.pixels, pos.w, pos.h)
			}
		} else {
			if img.id == 0 {
				img.id = s.nextID
				s.nextID++
			} else if img.pos.w > 0 {
				deletePreview(&out, img.id, false)
			}
			renderPreview(&out, img.id, img.data, pos)
			clear(img.data)
			img.data = nil
		}
		img.pos = pos
	}
	if out.Len() == 0 {
		s.painting = false
		return nil
	}
	return tea.Raw("\x1b7" + out.String() + "\x1b8")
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
