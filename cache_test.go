package main

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockPreviewAndRestore(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("integration test requires %s", tool)
		}
	}
	root := t.TempDir()
	originals := make(map[string][]byte)
	for name, size := range map[string]string{"wide.mp4": "320x180", "tall.mp4": "180x320"} {
		path := filepath.Join(root, name)
		cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size="+size+":duration=1:rate=4", "-c:v", "mpeg4", path)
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
	plain, err := scan(root)
	if err != nil {
		t.Fatal(err)
	}
	frame := loadGridImage(context.Background(), plain[0], false).img
	if frame.pixels == nil || !strings.Contains(colorBlocks(frame.pixels, 12, 4), "▀") {
		t.Fatal("missing color preview for a plain video")
	}
	if _, err := os.Stat(filepath.Join(root, thumbnailCacheDir)); !os.IsNotExist(err) {
		t.Fatal("plain video preview created a disk cache")
	}
	runCommand("lock")
	items, err := scan(root)
	if err != nil || len(items) != 2 {
		t.Fatalf("scan: %v %v", items, err)
	}
	var paths []string
	for _, e := range items {
		if !e.locked {
			t.Fatalf("not locked: %s", e.path)
		}
		path, err := thumbnailCachePath(e)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		sealed, err := os.ReadFile(path)
		if err != nil || bytes.Contains(sealed, []byte("\x89PNG")) {
			t.Fatalf("expected sealed thumbnail: %v", err)
		}
		image := loadGridImage(context.Background(), e, true).img
		config, err := png.DecodeConfig(bytes.NewReader(image.data))
		if err != nil || (config.Width > config.Height) != (e.name == "wide.mp4") {
			t.Fatalf("wrong preview for %s: %v %v", e.name, config, err)
		}
	}
	t.Run("cache hit without ffmpeg", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		runCommand("lock")
		for _, e := range items {
			img := loadGridImage(context.Background(), e, true).img
			if img.status != "" || len(img.data) == 0 {
				t.Fatalf("cache miss on %s", e.name)
			}
		}
	})
	before, err := os.ReadFile(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[0], []byte("bad cache"), 0600); err != nil {
		t.Fatal(err)
	}
	if img := loadGridImage(context.Background(), items[0], true).img; !strings.Contains(img.status, "vault lock") {
		t.Fatalf("expected cache recovery instructions, got %q", img.status)
	}
	runCommand("lock")
	if _, err := readThumbnailCache(items[0]); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(paths[1]); err != nil || !bytes.Equal(after, before) {
		t.Fatal("valid cache was rewritten")
	}
	runCommand("unlock")
	if _, err := os.Stat(filepath.Join(root, thumbnailCacheDir)); !os.IsNotExist(err) {
		t.Fatal("cache not removed")
	}
	for name, want := range originals {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("failed round trip: %s: %v", name, err)
		}
	}
}

func TestCacheFailureReportsLockedVideo(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.mp4"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	err := runWithAuthentication([]string{"lock", root}, func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "ffmpeg required") {
		t.Fatalf("missing cache error: %v", err)
	}
	items, err := scan(root)
	if err != nil || len(items) != 1 || !items[0].locked {
		t.Fatalf("lost encrypted video: %v", err)
	}
}
