package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"math"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	gridCacheMinSize       = 64
	gridLockedLoadLimit    = 8
	gridPlainLoadLimit     = 3
	maxOffscreenUploadsPer = 2
)

type placement struct {
	x, y, w, h       int
	fitWidth         bool
	sourceY, sourceH int
}

// fitPlacement computes a 1-based Kitty cell placement centered inside a
// 0-based inner box (boxX, boxY, boxW, boxH).
func fitPlacement(boxX, boxY, boxW, boxH, imgW, imgH int, cellAspect float64) placement {
	if boxW <= 0 || boxH <= 0 || imgW <= 0 || imgH <= 0 {
		return placement{}
	}
	colsPerRow := float64(imgW) / float64(imgH) * cellAspect
	fitWidth := float64(boxW) <= float64(boxH)*colsPerRow
	cols, rows := boxW, boxH
	if fitWidth {
		rows = max(1, int(math.Round(float64(boxW)/colsPerRow)))
	} else {
		cols = max(1, int(math.Round(float64(boxH)*colsPerRow)))
	}
	return placement{
		x:        boxX + 1 + (boxW-cols)/2,
		y:        boxY + 1 + (boxH-rows)/2,
		w:        cols,
		h:        rows,
		fitWidth: fitWidth,
	}
}

func (g gridLayout) position(index, width, height int) placement {
	x, y := g.origin(index)
	return fitPlacement(x+1, y+1, g.width-2, g.height-4, width, height, g.cellAspect)
}

type gridImage struct {
	id, width, height int
	data              []byte
	pixels            image.Image
	status            string
	pos               placement
	lastSeen          int
	blocks            string
	blocksW, blocksH  int
}

type gridImages struct {
	native               bool
	cache                map[string]*gridImage
	loading              map[string]context.CancelFunc
	nextID, frame, limit int
}

func newGridImages(native bool) gridImages {
	return gridImages{
		native:  native,
		cache:   make(map[string]*gridImage),
		loading: make(map[string]context.CancelFunc),
		nextID:  previewImageID,
	}
}

type gridImageMsg struct {
	path string
	img  *gridImage
	meta videoMeta
}

type warmUploadTick struct{}

func loadGridImage(ctx context.Context, e entry, native bool) gridImageMsg {
	var (
		data []byte
		meta videoMeta
		err  error
	)
	img := &gridImage{}
	if e.locked {
		data, meta.thumbW, meta.thumbH, err = readEmbeddedThumbnail(e)
	} else {
		data, meta, err = probeAndThumbnailFile(ctx, e.path)
	}
	if ctx.Err() == context.Canceled {
		clear(data)
		return gridImageMsg{path: e.path}
	}
	if err == nil && native {
		img.data, img.width, img.height = data, meta.thumbW, meta.thumbH
	} else if err == nil {
		img.pixels, err = png.Decode(bytes.NewReader(data))
		clear(data)
		if err == nil {
			b := img.pixels.Bounds()
			img.width, img.height = b.Dx(), b.Dy()
		}
	}
	if err != nil {
		clear(data)
		img.status = "No preview"
		if e.locked {
			img.status = "Run vault lock"
		}
	}
	return gridImageMsg{path: e.path, img: img, meta: meta}
}

func (s *gridImages) loaded(msg gridImageMsg) {
	if cancel, ok := s.loading[msg.path]; ok {
		cancel()
		delete(s.loading, msg.path)
	}
	if msg.img != nil {
		s.cache[msg.path] = msg.img
	}
}

// Crop partially visible first/last grid rows in Kitty source pixel space so
// line scrolling preserves exact scale without overflowing header/footer chrome.
func (g gridLayout) clippedPosition(i, shift, width, height int) placement {
	pos := g.position(i, width, height)
	if pos.w == 0 {
		return placement{}
	}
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

// Queue visible thumbnails first, then prefetch one adjacent row on either side.
// In split-pane Tree mode, load the selected item's preview and its immediate neighbors.
func (m *browser) refreshImages() tea.Cmd {
	s := &m.images
	s.frame++
	var commands []tea.Cmd
	wanted := make(map[string]bool)
	lockedLoading := 0
	plainLoading := 0
	for path := range s.loading {
		if idx, ok := m.byPath[path]; ok && m.items[idx].locked {
			lockedLoading++
		} else {
			plainLoading++
		}
	}

	request := func(indices []int) {
		for _, idx := range indices {
			if idx < 0 || idx >= len(m.items) {
				continue
			}
			e := m.items[idx].entry
			wanted[e.path] = true
			if img := s.cache[e.path]; img != nil {
				img.lastSeen = s.frame
				continue
			}
			if s.loading[e.path] != nil {
				continue
			}
			if e.locked {
				if lockedLoading >= gridLockedLoadLimit {
					continue
				}
				lockedLoading++
			} else {
				if plainLoading >= gridPlainLoadLimit {
					continue
				}
				plainLoading++
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			s.loading[e.path] = cancel
			native := s.native
			commands = append(commands, func() tea.Msg { return loadGridImage(ctx, e, native) })
		}
	}

	if m.inGridMode() {
		g := m.grid
		first, _ := m.gridWindow()
		first = min(first, len(m.filtered))
		window := m.gridFilteredSlice()
		end := first + len(window)
		request(window)
		request(m.filtered[end:min(end+g.cols, len(m.filtered))])
		request(m.filtered[max(0, first-g.cols):first])
		s.limit = max(gridCacheMinSize, g.cols*g.rows*3)
	} else if m.treeInspectorActive() && len(m.filtered) > 0 {
		sel := m.cursor
		request([]int{m.filtered[sel]})
		if sel+1 < len(m.filtered) {
			request([]int{m.filtered[sel+1]})
		}
		if sel-1 >= 0 {
			request([]int{m.filtered[sel-1]})
		}
		s.limit = max(gridCacheMinSize, s.limit)
	}

	for path, cancel := range s.loading {
		if !wanted[path] {
			cancel()
		}
	}
	return tea.Batch(commands...)
}

func (m *browser) paintImages() string {
	s := &m.images
	if len(s.cache) == 0 {
		return ""
	}
	var out bytes.Buffer
	limit := max(gridCacheMinSize, s.limit)
	for len(s.cache) > limit {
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
		delete(m.cards, oldest)
	}

	placements := make(map[*gridImage]placement)
	if m.inGridMode() {
		_, shift := m.gridWindow()
		for i, idx := range m.gridFilteredSlice() {
			item := m.items[idx]
			img := s.cache[item.path]
			if img == nil || img.status != "" {
				continue
			}
			if s.native {
				placements[img] = m.grid.clippedPosition(i, shift, img.width, img.height)
			} else {
				pos := m.grid.position(i, img.width, img.height)
				if img.blocksW != pos.w || img.blocksH != pos.h {
					img.blocks = colorBlocks(img.pixels, pos.w, pos.h)
					img.blocksW, img.blocksH = pos.w, pos.h
					delete(m.cards, item.path)
				}
			}
		}
	} else if m.treeInspectorActive() && len(m.filtered) > 0 {
		item := m.items[m.filtered[m.cursor]]
		if img := s.cache[item.path]; img != nil && img.status == "" {
			if s.native {
				placements[img] = m.treePreviewPlacement(img.width, img.height)
			} else {
				pos := m.treePreviewPlacement(img.width, img.height)
				if img.blocksW != pos.w || img.blocksH != pos.h {
					img.blocks = colorBlocks(img.pixels, pos.w, pos.h)
					img.blocksW, img.blocksH = pos.w, pos.h
				}
			}
		}
	}

	// Hide placements that moved or left the viewport (keep decoded pixels in terminal).
	for _, img := range s.cache {
		if img.id != 0 && img.pos.w > 0 && placements[img] != img.pos {
			deletePreview(&out, img.id, false)
			img.pos = placement{}
		}
	}
	// Display visible placements.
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
	// Pace offscreen prefetched uploads (at most 2 per frame) to avoid PTY stalls.
	if s.native && !m.motion.pending && (m.inGridMode() || m.treeInspectorActive()) {
		uploaded := 0
		for _, img := range s.cache {
			if img.id == 0 && img.lastSeen == s.frame && len(img.data) > 0 {
				if uploaded >= maxOffscreenUploadsPer {
					break
				}
				img.id = s.nextID
				s.nextID++
				uploadPreview(&out, img.id, img.data, "")
				clear(img.data)
				img.data = nil
				uploaded++
			}
		}
	}
	if out.Len() == 0 {
		return ""
	}
	return "\x1b7" + out.String() + "\x1b8"
}

func (s *gridImages) pendingUploads() int {
	if !s.native {
		return 0
	}
	n := 0
	for _, img := range s.cache {
		if img.id == 0 && img.lastSeen == s.frame && len(img.data) > 0 {
			n++
		}
	}
	return n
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

// Fast half-block renderer for terminals without Kitty graphics support.
func colorBlocks(src image.Image, width, height int) string {
	if src == nil || width <= 0 || height <= 0 {
		return ""
	}
	b := src.Bounds()
	dx, dy := b.Dx(), b.Dy()
	if dx <= 0 || dy <= 0 {
		return ""
	}
	out := make([]byte, 0, height*(width*26+8))
	for y := range height {
		if y > 0 {
			out = append(out, '\n')
		}
		sy1 := b.Min.Y + (4*y+1)*dy/(4*height)
		sy2 := b.Min.Y + (4*y+3)*dy/(4*height)
		var prevFG, prevBG uint32
		hasPrev := false
		for x := range width {
			sx := b.Min.X + (2*x+1)*dx/(2*width)
			r1, g1, b1, _ := src.At(sx, sy1).RGBA()
			r2, g2, b2, _ := src.At(sx, sy2).RGBA()
			fg := (r1>>8)<<16 | (g1>>8)<<8 | (b1 >> 8)
			bg := (r2>>8)<<16 | (g2>>8)<<8 | (b2 >> 8)
			if !hasPrev || fg != prevFG || bg != prevBG {
				out = append(out, "\x1b[38;2;"...)
				out = strconv.AppendUint(out, uint64(r1>>8), 10)
				out = append(out, ';')
				out = strconv.AppendUint(out, uint64(g1>>8), 10)
				out = append(out, ';')
				out = strconv.AppendUint(out, uint64(b1>>8), 10)
				out = append(out, ";48;2;"...)
				out = strconv.AppendUint(out, uint64(r2>>8), 10)
				out = append(out, ';')
				out = strconv.AppendUint(out, uint64(g2>>8), 10)
				out = append(out, ';')
				out = strconv.AppendUint(out, uint64(b2>>8), 10)
				out = append(out, 'm')
				prevFG, prevBG, hasPrev = fg, bg, true
			}
			out = append(out, "▀"...)
		}
		out = append(out, "\x1b[0m"...)
	}
	return string(out)
}
