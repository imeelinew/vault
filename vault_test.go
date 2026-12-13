package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockEmbeddedPreviewRepairAndRestore(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("integration test requires %s", tool)
		}
	}
	root := t.TempDir()
	originals := make(map[string][]byte)
	for name, size := range map[string]string{"wide.mp4": "320x180", "tall.mp4": "180x320"} {
		path := filepath.Join(root, name)
		cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size="+size+":duration=2:rate=4", "-c:v", "mpeg4", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create %s: %v: %s", name, err, out)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		originals[name] = data
	}
	runCommand := func(command string) {
		t.Helper()
		if err := runWithAuthentication([]string{command, root}, func(string) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}

	// Plain videos decode thumbnails directly from disk without creating sidecar files.
	plain, err := scan(root)
	if err != nil {
		t.Fatal(err)
	}
	frame := loadGridImage(context.Background(), plain[0], false).img
	if frame.pixels == nil || !strings.Contains(colorBlocks(frame.pixels, 12, 4), "▀") {
		t.Fatal("missing color preview for plain video")
	}

	// Lock embeds encrypted thumbnails + metadata inside each .vlt file (no sidecar directory).
	runCommand("lock")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected only 2 single-file .vlt files, got %d entries", len(entries))
	}

	items, err := scan(root)
	if err != nil || len(items) != 2 {
		t.Fatalf("scan: %v %v", items, err)
	}
	for _, e := range items {
		if !e.locked {
			t.Fatalf("not locked: %s", e.path)
		}
		if e.thumbLen == 0 || e.durationMs == 0 || e.videoW == 0 || e.videoH == 0 {
			t.Fatalf("missing embedded metadata for %s: %+v", e.name, e)
		}
		raw, err := os.ReadFile(e.path)
		if err != nil || bytes.Contains(raw, pngSignature) {
			t.Fatalf("expected encrypted embedded PNG: %v", err)
		}
		img := loadGridImage(context.Background(), e, true).img
		cfg, err := png.DecodeConfig(bytes.NewReader(img.data))
		if err != nil || (cfg.Width > cfg.Height) != (e.name == "wide.mp4") {
			t.Fatalf("wrong preview for %s: %v %v", e.name, cfg, err)
		}
		if cfg.Width > maxThumbDim || cfg.Height > maxThumbDim {
			t.Fatalf("thumbnail exceeded %dpx bound: %dx%d", maxThumbDim, cfg.Width, cfg.Height)
		}
	}

	// Moving/renaming a .vlt file preserves its embedded thumbnail with zero invalidation!
	moved := filepath.Join(root, "subdir")
	if err := os.Mkdir(moved, 0700); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(moved, filepath.Base(items[0].path))
	if err := os.Rename(items[0].path, newPath); err != nil {
		t.Fatal(err)
	}
	movedItems, err := scan(root)
	if err != nil || len(movedItems) != 2 {
		t.Fatalf("scan after move: %v", err)
	}
	t.Run("embedded hit without ffmpeg", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		runCommand("lock")
		for _, e := range movedItems {
			img := loadGridImage(context.Background(), e, true).img
			if img.status != "" || len(img.data) == 0 {
				t.Fatalf("embedded preview miss on %s", e.name)
			}
		}
	})

	// Move back and test in-place repair when a .vlt was locked without a thumbnail.
	if err := os.Rename(newPath, items[0].path); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(moved)

	// Strip embedded thumbnail from items[0] and verify `vault lock` repairs it in-place.
	f, err := os.OpenFile(items[0].path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := readHeader(f)
	if err != nil {
		t.Fatal(err)
	}
	h.thumbOffset, h.thumbLen, h.thumbW, h.thumbH = 0, 0, 0, 0
	fixed := encodeFixedHeader(h, len(h.name))
	if _, err := f.WriteAt(fixed[:], 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(h.offset + h.size); err != nil {
		t.Fatal(err)
	}
	f.Close()

	repairedScan, err := scan(root)
	if err != nil {
		t.Fatal(err)
	}
	missing := repairedScan[0]
	if missing.path != items[0].path {
		missing = repairedScan[1]
	}
	if img := loadGridImage(context.Background(), missing, true).img; !strings.Contains(img.status, "vault lock") {
		t.Fatalf("expected repair hint, got %q", img.status)
	}
	runCommand("lock")
	afterRepair, err := scan(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range afterRepair {
		if e.thumbLen == 0 {
			t.Fatalf("thumbnail was not repaired for %s", e.name)
		}
	}

	// Restore and verify bit-exact round trip.
	runCommand("unlock")
	for name, want := range originals {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("failed round trip for %s: %v", name, err)
		}
	}
}

func TestLockWithoutFFmpegStillEncryptsVideo(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.mp4"), []byte("video payload"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	err := runWithAuthentication([]string{"lock", root}, func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "ffmpeg required") {
		t.Fatalf("expected ffmpeg error, got: %v", err)
	}
	items, err := scan(root)
	if err != nil || len(items) != 1 || !items[0].locked {
		t.Fatalf("lost encrypted video: %v %v", items, err)
	}
}

func TestVideoReaderSequentialAndRandomSeeks(t *testing.T) {
	plain := make([]byte, 256*1024+13)
	if _, err := rand.Read(plain); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	p := filepath.Join(root, "sample.mp4")
	if err := os.WriteFile(p, plain, 0600); err != nil {
		t.Fatal(err)
	}
	// Lock without ffmpeg so test runs fast and deterministically.
	t.Setenv("PATH", t.TempDir())
	_ = runWithAuthentication([]string{"lock", root}, func(string) error { return nil })
	items, err := scan(root)
	if err != nil || len(items) != 1 {
		t.Fatalf("scan: %v", err)
	}
	f, err := os.Open(items[0].path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, err := readHeader(f)
	if err != nil {
		t.Fatal(err)
	}
	vr := &videoReader{f: f, h: h}

	// Sequential reads across small chunks should reuse CTR stream cleanly.
	var got bytes.Buffer
	chunk := make([]byte, 4099) // non-block-aligned
	for {
		n, err := vr.Read(chunk)
		got.Write(chunk[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(got.Bytes(), plain) {
		t.Fatal("sequential decrypt mismatch")
	}

	// Random seeks to unaligned offsets.
	for _, off := range []int64{0, 1, 15, 16, 17, 12345, int64(len(plain)) - 37} {
		if _, err := vr.Seek(off, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 37)
		n, err := io.ReadFull(vr, buf)
		if err != nil && err != io.ErrUnexpectedEOF {
			t.Fatal(err)
		}
		if !bytes.Equal(buf[:n], plain[off:off+int64(n)]) {
			t.Fatalf("seek decrypt mismatch at %d", off)
		}
	}
}

func BenchmarkVideoReaderSequential(b *testing.B) {
	plain := make([]byte, 4<<20)
	root := b.TempDir()
	p := filepath.Join(root, "bench.mp4")
	if err := os.WriteFile(p, plain, 0600); err != nil {
		b.Fatal(err)
	}
	b.Setenv("PATH", b.TempDir())
	_ = runWithAuthentication([]string{"lock", root}, func(string) error { return nil })
	items, _ := scan(root)
	f, _ := os.Open(items[0].path)
	defer f.Close()
	h, _ := readHeader(f)
	vr := &videoReader{f: f, h: h}
	buf := make([]byte, 32*1024)
	b.SetBytes(int64(len(plain)))
	b.ReportAllocs()
	for b.Loop() {
		_, _ = vr.Seek(0, io.SeekStart)
		for {
			_, err := vr.Read(buf)
			if err == io.EOF {
				break
			}
		}
	}
}
