package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	previewImageID  = 762451
	maxPreviewBytes = 2 << 20
	maxThumbDim     = 400
)

type videoMeta struct {
	durationMs uint32
	videoW     int
	videoH     int
	thumbW     int
	thumbH     int
}

type boundedImage struct{ buffer bytes.Buffer }

func (b *boundedImage) Bytes() []byte { return b.buffer.Bytes() }

func (b *boundedImage) Write(p []byte) (int, error) {
	if len(p) > maxPreviewBytes-b.buffer.Len() {
		return 0, errors.New("thumbnail too large")
	}
	return b.buffer.Write(p)
}

func probeAndThumbnailEntry(ctx context.Context, e entry) ([]byte, videoMeta, error) {
	if !e.locked {
		return probeAndThumbnailFile(ctx, e.path)
	}
	url, closeStream, err := streamVideo(e)
	if err != nil {
		return nil, videoMeta{}, err
	}
	defer closeStream()
	return probeAndThumbnailSource(ctx, url, true)
}

func probeAndThumbnailFile(ctx context.Context, path string) ([]byte, videoMeta, error) {
	return probeAndThumbnailSource(ctx, path, false)
}

func probeAndThumbnailSource(ctx context.Context, input string, isHTTP bool) ([]byte, videoMeta, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, videoMeta{}, errors.New("ffmpeg required")
	}
	meta, _ := probeVideo(ctx, input, isHTTP)
	midpoint := float64(meta.durationMs) / 2000.0

	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if isHTTP {
		args = append(args, "-protocol_whitelist", "http,tcp", "-rw_timeout", "5000000")
	}
	if midpoint > 0 {
		args = append(args, "-ss", strconv.FormatFloat(midpoint, 'f', 3, 64))
	}
	scaleFilter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:reset_sar=1", maxThumbDim, maxThumbDim)
	args = append(args,
		"-i", input,
		"-map", "0:v:0", "-an", "-sn", "-dn", "-frames:v", "1",
		"-vf", scaleFilter,
		"-f", "image2pipe", "-c:v", "png", "pipe:1",
	)
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	var output boundedImage
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	if err = cmd.Run(); err != nil {
		clear(output.Bytes())
		return nil, meta, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(output.Bytes()))
	if err != nil {
		clear(output.Bytes())
		return nil, meta, err
	}
	meta.thumbW, meta.thumbH = cfg.Width, cfg.Height
	return output.Bytes(), meta, nil
}

func probeVideo(ctx context.Context, input string, isHTTP bool) (videoMeta, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return videoMeta{}, errors.New("ffprobe required")
	}
	args := []string{"-v", "error"}
	if isHTTP {
		args = append(args, "-protocol_whitelist", "http,tcp", "-rw_timeout", "5000000")
	}
	args = append(args,
		"-select_streams", "v:0",
		"-show_entries", "format=duration:stream=duration,width,height",
		"-of", "json", input,
	)
	cmd := exec.CommandContext(ctx, ffprobe, args...)
	var output boundedImage
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	defer func() { clear(output.Bytes()) }()
	if err := cmd.Run(); err != nil {
		return videoMeta{}, err
	}
	var probe struct {
		Streams []struct {
			Duration string `json:"duration"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(output.Bytes(), &probe); err != nil {
		return videoMeta{}, err
	}
	var meta videoMeta
	var durations []string
	if len(probe.Streams) > 0 {
		meta.videoW = probe.Streams[0].Width
		meta.videoH = probe.Streams[0].Height
		durations = append(durations, probe.Streams[0].Duration)
	}
	durations = append(durations, probe.Format.Duration)
	for _, value := range durations {
		d, err := strconv.ParseFloat(value, 64)
		if err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
			ms := d * 1000
			if ms > math.MaxUint32 {
				ms = math.MaxUint32
			}
			meta.durationMs = uint32(math.Round(ms))
			return meta, nil
		}
	}
	return meta, errors.New("video duration unavailable")
}

func graphicsSupported() bool {
	if os.Getenv("TMUX") != "" {
		return false
	}
	switch os.Getenv("TERM_PROGRAM") {
	case "ghostty", "rex":
		return true
	}
	return strings.Contains(os.Getenv("TERM"), "ghostty") || os.Getenv("TERM") == "xterm-rex" || os.Getenv("KITTY_WINDOW_ID") != ""
}

// Lowercase i hides placements while retaining decoded pixels in the terminal.
// Uppercase I releases decoded pixels as well (on eviction or exit).
func deletePreview(w io.Writer, id int, release bool) {
	mode := "i"
	if release {
		mode = "I"
	}
	fmt.Fprintf(w, "\x1b_Ga=d,d=%s,i=%d,q=2\x1b\\", mode, id)
}

func renderPreview(w io.Writer, id int, data []byte, pos placement) {
	fmt.Fprintf(w, "\x1b[%d;%dH", pos.y, pos.x)
	// Specifying only the constraining axis preserves exact pixel aspect ratio.
	dimension := fmt.Sprintf("r=%d", pos.h)
	if pos.fitWidth {
		dimension = fmt.Sprintf("c=%d", pos.w)
	}
	if pos.sourceH > 0 {
		dimension += fmt.Sprintf(",y=%d,h=%d", pos.sourceY, pos.sourceH)
	}
	if len(data) == 0 {
		fmt.Fprintf(w, "\x1b_Ga=p,i=%d,%s,C=1,z=-1,q=2\x1b\\", id, dimension)
		return
	}
	uploadPreview(w, id, data, dimension)
}

// With empty dimension, transmit image data only so subsequent display frames
// can emit lightweight placement commands.
func uploadPreview(w io.Writer, id int, data []byte, dimension string) {
	var encoded [4096]byte
	first := true
	for len(data) > 0 {
		n := min(3072, len(data))
		size := base64.StdEncoding.EncodedLen(n)
		base64.StdEncoding.Encode(encoded[:size], data[:n])
		data = data[n:]
		more := 0
		if len(data) > 0 {
			more = 1
		}
		if first {
			if dimension == "" {
				fmt.Fprintf(w, "\x1b_Ga=t,t=d,f=100,i=%d,q=2,m=%d;", id, more)
			} else {
				fmt.Fprintf(w, "\x1b_Ga=T,t=d,f=100,i=%d,%s,C=1,z=-1,q=2,m=%d;", id, dimension, more)
			}
			first = false
		} else {
			fmt.Fprintf(w, "\x1b_Gq=2,m=%d;", more)
		}
		w.Write(encoded[:size])
		fmt.Fprint(w, "\x1b\\")
	}
	clear(encoded[:])
}
