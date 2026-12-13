package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	magic       = "VAULTV2\n"
	headerSize  = 90
	extension   = ".vlt"
	domainName  = 0x80
	domainThumb = 0x40
)

// Format constant, not a secret. Touch ID gates access through the app.
var (
	formatKey    = sha256.Sum256([]byte("vault-v2-reversible-video-obfuscation"))
	formatCipher = mustNewAES(formatKey[:])
)

func mustNewAES(key []byte) cipher.Block {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	return block
}

var videoExt = map[string]bool{
	".mp4": true, ".mkv": true, ".mov": true, ".m4v": true,
	".avi": true, ".webm": true, ".wmv": true, ".flv": true,
	".mpg": true, ".mpeg": true, ".ts": true, ".3gp": true,
}

var errNoThumbnail = errors.New("preview unavailable; run vault lock to generate")

type entry struct {
	path        string
	name        string
	size        int64
	modTime     time.Time
	locked      bool
	iv          [16]byte
	thumbOffset int64
	thumbLen    uint32
	thumbW      int
	thumbH      int
	durationMs  uint32
	videoW      int
	videoH      int
}

type header struct {
	iv          [16]byte
	size        int64
	thumbOffset int64
	thumbLen    uint32
	durationMs  uint32
	videoW      uint16
	videoH      uint16
	thumbW      uint16
	thumbH      uint16
	name        string
	digest      [32]byte
	offset      int64
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "vault:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	return runWithAuthentication(args, authenticate)
}

func runWithAuthentication(args []string, auth func(string) error) error {
	command, root := "browse", "."
	if len(args) > 0 {
		switch args[0] {
		case "lock", "unlock":
			command = args[0]
			args = args[1:]
		case "help", "-h", "--help":
			fmt.Println("vault [directory]         Browse and play\nvault lock [directory]    Encrypt videos and embed previews\nvault unlock [directory]  Restore videos")
			return nil
		}
	}
	if len(args) > 1 {
		return errors.New("usage: vault [directory] | vault lock [directory] | vault unlock [directory]")
	}
	if len(args) == 1 {
		root = args[0]
	}
	var err error
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	items, err := scan(root)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return fmt.Errorf("no videos in directory: %s", root)
	}
	if command == "unlock" {
		hasLocked := false
		for _, item := range items {
			if item.locked {
				hasLocked = true
				break
			}
		}
		if !hasLocked {
			return fmt.Errorf("no locked videos to restore: %s", root)
		}
	}
	reason := "浏览和播放此文件夹中的视频"
	switch command {
	case "lock":
		reason = "加密此文件夹中的视频并生成预览图"
	case "unlock":
		reason = "还原此文件夹中的已加密视频"
	}
	if err := auth(reason); err != nil {
		return fmt.Errorf("Touch ID: %w", err)
	}
	switch command {
	case "lock", "unlock":
		unlock := command == "unlock"
		p := newProgress(items, unlock)
		err := process(items, unlock, p)
		p.finish(err)
		return err
	default:
		return browse(root, items)
	}
}

func isIgnoredJunk(name string) bool {
	return name == ".DS_Store" || name == ".localized" || strings.HasPrefix(name, "._")
}

func scan(root string) ([]entry, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a directory: %s", root)
	}
	var items []entry
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink unsupported: %s", path)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("not a regular file: %s", path)
		}
		if isIgnoredJunk(d.Name()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if strings.HasSuffix(d.Name(), extension) {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			h, readErr := readHeader(f)
			closeErr := f.Close()
			if readErr != nil {
				return fmt.Errorf("%s: %w", path, readErr)
			}
			if closeErr != nil {
				return closeErr
			}
			expectedSize := h.offset + h.size
			if h.thumbLen > 0 {
				if h.thumbOffset != expectedSize {
					return fmt.Errorf("invalid thumbnail offset: %s", path)
				}
				expectedSize += int64(h.thumbLen)
			}
			if fi.Size() != expectedSize {
				return fmt.Errorf("invalid size: %s", path)
			}
			items = append(items, entry{
				path:        path,
				name:        h.name,
				size:        h.size,
				modTime:     fi.ModTime(),
				locked:      true,
				iv:          h.iv,
				thumbOffset: h.thumbOffset,
				thumbLen:    h.thumbLen,
				thumbW:      int(h.thumbW),
				thumbH:      int(h.thumbH),
				durationMs:  h.durationMs,
				videoW:      int(h.videoW),
				videoH:      int(h.videoH),
			})
			return nil
		}
		if !videoExt[strings.ToLower(filepath.Ext(d.Name()))] {
			return fmt.Errorf("non-video file: %s", path)
		}
		items = append(items, entry{
			path:    path,
			name:    d.Name(),
			size:    fi.Size(),
			modTime: fi.ModTime(),
		})
		return nil
	})
	sort.Slice(items, func(i, j int) bool { return items[i].path < items[j].path })
	return items, err
}

func xorWithSubkey(iv [16]byte, domain byte, dst, src []byte) {
	iv[0] ^= domain
	cipher.NewCTR(formatCipher, iv[:]).XORKeyStream(dst, src)
}

func readHeader(r io.Reader) (header, error) {
	var h header
	var buf [headerSize]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return h, errors.New("invalid vault header")
	}
	if string(buf[:8]) != magic {
		return h, errors.New("invalid vault format")
	}
	copy(h.iv[:], buf[8:24])
	sizeU := binary.BigEndian.Uint64(buf[24:32])
	thumbOffU := binary.BigEndian.Uint64(buf[32:40])
	if sizeU > 1<<63-1 || thumbOffU > 1<<63-1 {
		return h, errors.New("invalid video size")
	}
	h.size = int64(sizeU)
	h.thumbOffset = int64(thumbOffU)
	h.thumbLen = binary.BigEndian.Uint32(buf[40:44])
	h.durationMs = binary.BigEndian.Uint32(buf[44:48])
	h.videoW = binary.BigEndian.Uint16(buf[48:50])
	h.videoH = binary.BigEndian.Uint16(buf[50:52])
	h.thumbW = binary.BigEndian.Uint16(buf[52:54])
	h.thumbH = binary.BigEndian.Uint16(buf[54:56])
	nameLen := int(binary.BigEndian.Uint16(buf[56:58]))
	if nameLen == 0 || nameLen > 4096 {
		return h, errors.New("invalid video name")
	}
	if h.thumbLen > maxPreviewBytes {
		return h, errors.New("invalid thumbnail size")
	}
	copy(h.digest[:], buf[58:90])
	name := make([]byte, nameLen)
	if _, err := io.ReadFull(r, name); err != nil {
		return h, errors.New("invalid vault name")
	}
	xorWithSubkey(h.iv, domainName, name, name)
	h.name = string(name)
	if filepath.Base(h.name) != h.name || !videoExt[strings.ToLower(filepath.Ext(h.name))] {
		return h, errors.New("invalid video name")
	}
	h.offset = headerSize + int64(nameLen)
	return h, nil
}

func encodeFixedHeader(h header, nameLen int) [headerSize]byte {
	var buf [headerSize]byte
	copy(buf[:8], magic)
	copy(buf[8:24], h.iv[:])
	binary.BigEndian.PutUint64(buf[24:32], uint64(h.size))
	binary.BigEndian.PutUint64(buf[32:40], uint64(h.thumbOffset))
	binary.BigEndian.PutUint32(buf[40:44], h.thumbLen)
	binary.BigEndian.PutUint32(buf[44:48], h.durationMs)
	binary.BigEndian.PutUint16(buf[48:50], h.videoW)
	binary.BigEndian.PutUint16(buf[50:52], h.videoH)
	binary.BigEndian.PutUint16(buf[52:54], h.thumbW)
	binary.BigEndian.PutUint16(buf[54:56], h.thumbH)
	binary.BigEndian.PutUint16(buf[56:58], uint16(nameLen))
	copy(buf[58:90], h.digest[:])
	return buf
}

func writeHeader(w io.Writer, h header) error {
	name := []byte(h.name)
	if len(name) == 0 || len(name) > 4096 {
		return errors.New("video name too long")
	}
	fixed := encodeFixedHeader(h, len(name))
	buf := make([]byte, headerSize+len(name))
	copy(buf[:headerSize], fixed[:])
	xorWithSubkey(h.iv, domainName, buf[headerSize:], name)
	_, err := w.Write(buf)
	return err
}

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

func readEmbeddedThumbnail(e entry) ([]byte, int, int, error) {
	if !e.locked || e.thumbLen == 0 || e.thumbLen > maxPreviewBytes {
		return nil, 0, 0, errNoThumbnail
	}
	f, err := os.Open(e.path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()
	buf := make([]byte, e.thumbLen)
	if _, err := f.ReadAt(buf, e.thumbOffset); err != nil {
		return nil, 0, 0, err
	}
	xorWithSubkey(e.iv, domainThumb, buf, buf)
	if !bytes.HasPrefix(buf, pngSignature) {
		return nil, 0, 0, errNoThumbnail
	}
	w, h := e.thumbW, e.thumbH
	if w <= 0 || h <= 0 {
		cfg, err := png.DecodeConfig(bytes.NewReader(buf))
		if err != nil {
			return nil, 0, 0, errNoThumbnail
		}
		w, h = cfg.Width, cfg.Height
	}
	return buf, w, h, nil
}

func process(items []entry, unlock bool, p *progress) error {
	workers := min(4, max(1, runtime.NumCPU()/2))
	if len(items) < workers {
		workers = max(1, len(items))
	}
	jobs := make(chan entry, len(items))
	for _, e := range items {
		jobs <- e
	}
	close(jobs)

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	}

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 4<<20)
			for e := range jobs {
				if unlock {
					if !e.locked {
						continue
					}
					if err := unlockOne(e, buf, p); err != nil {
						recordErr(fmt.Errorf("%s: %w", e.path, err))
					} else {
						p.fileDone()
					}
					continue
				}
				if !e.locked {
					if err := lockOne(e, buf, p); err != nil {
						recordErr(fmt.Errorf("%s: %w", e.path, err))
					}
					continue
				}
				// Already locked: reuse embedded thumbnail or repair if missing.
				if e.thumbLen > 0 {
					p.previewDone(true)
					continue
				}
				if err := repairThumbnail(e); err != nil {
					recordErr(fmt.Errorf("thumbnail %s: %w", e.path, err))
				} else {
					p.previewDone(false)
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func tempFile(dir string) (*os.File, error) { return os.CreateTemp(dir, ".vault-tmp-*") }

func durableClose(f *os.File) error {
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func publish(temp, final string) error {
	if err := os.Link(temp, final); err != nil {
		return err
	}
	return os.Remove(temp)
}

type thumbResult struct {
	meta videoMeta
	png  []byte
	err  error
}

func lockOne(e entry, buf []byte, p *progress) error {
	in, err := os.Open(e.path)
	if err != nil {
		return err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() || stat.Size() != e.size {
		return errors.New("file changed during scan")
	}

	// Extract thumbnail directly from plaintext concurrently with encryption.
	thumbCh := make(chan thumbResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		data, meta, err := probeAndThumbnailFile(ctx, e.path)
		thumbCh <- thumbResult{meta: meta, png: data, err: err}
	}()

	var iv, id [16]byte
	if _, err = rand.Read(iv[:]); err != nil {
		<-thumbCh
		return err
	}
	if _, err = rand.Read(id[:]); err != nil {
		<-thumbCh
		return err
	}
	final := filepath.Join(filepath.Dir(e.path), ".vault-"+hex.EncodeToString(id[:])+extension)
	if _, err = os.Lstat(final); err == nil {
		<-thumbCh
		return errors.New("vault file already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		<-thumbCh
		return err
	}

	out, err := tempFile(filepath.Dir(e.path))
	if err != nil {
		<-thumbCh
		return err
	}
	defer os.Remove(out.Name())

	h := header{iv: iv, size: e.size, name: e.name}
	if err = writeHeader(out, h); err != nil {
		out.Close()
		<-thumbCh
		return err
	}
	stream := cipher.NewCTR(formatCipher, iv[:])
	hash := sha256.New()
	var copied int64
	for copied < e.size {
		limit := int64(len(buf))
		if e.size-copied < limit {
			limit = e.size - copied
		}
		n, readErr := in.Read(buf[:limit])
		if n > 0 {
			hash.Write(buf[:n])
			stream.XORKeyStream(buf[:n], buf[:n])
			if _, err = out.Write(buf[:n]); err != nil {
				out.Close()
				<-thumbCh
				return err
			}
			p.addBytes(n)
			copied += int64(n)
		}
		if readErr == io.EOF {
			out.Close()
			<-thumbCh
			return errors.New("source shortened during lock")
		}
		if readErr != nil {
			out.Close()
			<-thumbCh
			return readErr
		}
	}
	copy(h.digest[:], hash.Sum(nil))

	res := <-thumbCh
	if res.err == nil && len(res.png) > 0 {
		h.thumbOffset = headerSize + int64(len(e.name)) + e.size
		h.thumbLen = uint32(len(res.png))
		h.durationMs = res.meta.durationMs
		h.videoW = clampUint16(res.meta.videoW)
		h.videoH = clampUint16(res.meta.videoH)
		h.thumbW = clampUint16(res.meta.thumbW)
		h.thumbH = clampUint16(res.meta.thumbH)
		xorWithSubkey(iv, domainThumb, res.png, res.png)
		if _, err = out.Write(res.png); err != nil {
			out.Close()
			return err
		}
	}

	fixed := encodeFixedHeader(h, len(e.name))
	if _, err = out.WriteAt(fixed[:], 0); err != nil {
		out.Close()
		return err
	}
	if err = durableClose(out); err != nil {
		return err
	}
	if err = publish(out.Name(), final); err != nil {
		return err
	}
	if err = os.Remove(e.path); err != nil {
		return fmt.Errorf("locked copy at %s; original remains: %w", final, err)
	}
	p.fileDone()
	if res.err == nil {
		p.previewDone(false)
		return nil
	}
	return fmt.Errorf("locked video, preview failed: %w", res.err)
}

func repairThumbnail(e entry) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, meta, err := probeAndThumbnailEntry(ctx, e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(e.path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	h, err := readHeader(f)
	if err != nil {
		f.Close()
		return err
	}
	tail := h.offset + h.size
	if err := f.Truncate(tail); err != nil {
		f.Close()
		return err
	}
	xorWithSubkey(h.iv, domainThumb, data, data)
	if _, err := f.WriteAt(data, tail); err != nil {
		f.Close()
		return err
	}
	h.thumbOffset = tail
	h.thumbLen = uint32(len(data))
	h.durationMs = meta.durationMs
	h.videoW = clampUint16(meta.videoW)
	h.videoH = clampUint16(meta.videoH)
	h.thumbW = clampUint16(meta.thumbW)
	h.thumbH = clampUint16(meta.thumbH)
	fixed := encodeFixedHeader(h, len(h.name))
	if _, err := f.WriteAt(fixed[:], 0); err != nil {
		f.Close()
		return err
	}
	return durableClose(f)
}

func unlockOne(e entry, buf []byte, p *progress) error {
	in, err := os.Open(e.path)
	if err != nil {
		return err
	}
	defer in.Close()
	h, err := readHeader(in)
	if err != nil {
		return err
	}
	stat, err := in.Stat()
	if err != nil {
		return err
	}
	expected := h.offset + h.size
	if h.thumbLen > 0 {
		expected += int64(h.thumbLen)
	}
	if stat.Size() != expected {
		return errors.New("file changed during scan")
	}
	final := filepath.Join(filepath.Dir(e.path), h.name)
	if _, err = os.Lstat(final); err == nil {
		return fmt.Errorf("destination exists: %s", final)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := tempFile(filepath.Dir(e.path))
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())

	stream := cipher.NewCTR(formatCipher, h.iv[:])
	hash := sha256.New()
	var copied int64
	for copied < h.size {
		limit := int64(len(buf))
		if h.size-copied < limit {
			limit = h.size - copied
		}
		n, readErr := io.ReadFull(in, buf[:limit])
		if readErr != nil {
			out.Close()
			return readErr
		}
		stream.XORKeyStream(buf[:n], buf[:n])
		hash.Write(buf[:n])
		if _, err = out.Write(buf[:n]); err != nil {
			out.Close()
			return err
		}
		copied += int64(n)
		p.addBytes(n)
	}
	if subtle.ConstantTimeCompare(hash.Sum(nil), h.digest[:]) != 1 {
		out.Close()
		return errors.New("checksum mismatch; encrypted file kept")
	}
	if err = durableClose(out); err != nil {
		return err
	}
	if err = publish(out.Name(), final); err != nil {
		return err
	}
	if err = os.Remove(e.path); err != nil {
		return fmt.Errorf("restored copy at %s; encrypted file remains: %w", final, err)
	}
	return nil
}

func clampUint16(v int) uint16 {
	if v <= 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}
