package main

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type scrubCacheItem struct {
	key  string
	data []byte
}

type scrubLRU struct {
	mu    sync.Mutex
	cap   int
	ll    *list.List
	items map[string]*list.Element
}

func newScrubLRU(capacity int) *scrubLRU {
	if capacity <= 0 {
		capacity = 128
	}
	return &scrubLRU{
		cap:   capacity,
		ll:    list.New(),
		items: make(map[string]*list.Element, capacity),
	}
}

func (c *scrubLRU) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*scrubCacheItem).data, true
	}
	return nil, false
}

func (c *scrubLRU) put(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		el.Value.(*scrubCacheItem).data = data
		c.ll.MoveToFront(el)
		return
	}
	el := c.ll.PushFront(&scrubCacheItem{key: key, data: data})
	c.items[key] = el
	for c.ll.Len() > c.cap {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		delete(c.items, back.Value.(*scrubCacheItem).key)
	}
}

func quantizeScrubSec(rawSec float64, durSec float64) int {
	if math.IsNaN(rawSec) || math.IsInf(rawSec, 0) || rawSec < 0 {
		rawSec = 0
	}
	if durSec > 1.0 && rawSec > durSec-0.5 {
		rawSec = math.Max(0, durSec-0.5)
	}
	step := 2
	if durSec > 3600 {
		step = 5
	} else if durSec > 0 && durSec < 90 {
		step = 1
	}
	q := int(math.Round(rawSec/float64(step))) * step
	if q < 0 {
		q = 0
	}
	return q
}

func scrubFilterForProjection(proj string) string {
	switch {
	case strings.HasSuffix(proj, "_sbs") || proj == "spatial_mvhevc":
		if proj == "spatial_mvhevc" {
			return "scale=320:-2"
		}
		return "crop=iw/2:ih:0:0,scale=320:-2"
	case strings.HasSuffix(proj, "_ou"):
		return "crop=iw:ih/2:0:0,scale=320:-2"
	default:
		return "scale=320:-2"
	}
}

func (s *Server) handleScrub(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("root")
	rel := r.URL.Query().Get("path")
	full, cleanRel, err := s.resolvePath(rootID, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fi, err := os.Stat(full)
	if err != nil || fi.IsDir() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	rawSec, err := strconv.ParseFloat(r.URL.Query().Get("t"), 64)
	if err != nil || math.IsNaN(rawSec) || math.IsInf(rawSec, 0) {
		rawSec = 0
	}

	key := s.stateKey(rootID, cleanRel)
	vm, ok := s.getOrProbeMeta(key, full, fi)
	durSec := 0.0
	if ok {
		durSec = vm.DurationSec
	}
	qSec := quantizeScrubSec(rawSec, durSec)
	cacheKey := fmt.Sprintf("%s|%d|%d|%d", key, fi.Size(), fi.ModTime().Unix(), qSec)

	if s.scrubCache != nil {
		if cached, hit := s.scrubCache.get(cacheKey); hit {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(cached)
			return
		}
	}

	if s.ffmpegPath == "" {
		http.Error(w, "ffmpeg unavailable", http.StatusNotFound)
		return
	}

	proj := detectProjection(fi.Name(), vm.Width, vm.Height)
	if vm.IsSpatial {
		proj = "spatial_mvhevc"
	}
	vf := scrubFilterForProjection(proj)

	if s.scrubSem != nil {
		select {
		case s.scrubSem <- struct{}{}:
			defer func() { <-s.scrubSem }()
		case <-r.Context().Done():
			http.Error(w, "cancelled", http.StatusRequestTimeout)
			return
		}
	}

	if s.scrubCache != nil {
		if cached, hit := s.scrubCache.get(cacheKey); hit {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(cached)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-ss", strconv.Itoa(qSec),
		"-i", full,
		"-an", "-sn", "-dn",
		"-threads", "2",
		"-frames:v", "1",
		"-vf", vf,
		"-q:v", "6",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	)
	hideCmdWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() < 128 {
		http.Error(w, "scrub frame failed", http.StatusNotFound)
		return
	}

	jpg := append([]byte(nil), out.Bytes()...)
	if s.scrubCache != nil {
		s.scrubCache.put(cacheKey, jpg)
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(jpg)
}

func detectSpatialMVHEVC(fullPath string) bool {
	ext := strings.ToLower(filepath.Ext(fullPath))
	if ext != ".mov" && ext != ".mp4" && ext != ".m4v" {
		return false
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < 32 {
		return false
	}
	size := fi.Size()
	var off int64
	for off+8 <= size {
		var hdr [16]byte
		n, err := f.ReadAt(hdr[:8], off)
		if err != nil && err != io.EOF {
			return false
		}
		if n < 8 {
			return false
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		hdrLen := int64(8)
		if boxSize == 1 {
			if off+16 > size {
				return false
			}
			if _, err := f.ReadAt(hdr[8:16], off+8); err != nil {
				return false
			}
			boxSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hdrLen = 16
		} else if boxSize == 0 {
			boxSize = size - off
		}
		if boxSize < hdrLen || off+boxSize > size {
			return false
		}
		if boxType == "moov" {
			const maxMoovRead = 8 * 1024 * 1024
			readLen := boxSize - hdrLen
			if readLen > maxMoovRead {
				readLen = maxMoovRead
			}
			buf := make([]byte, readLen)
			if _, err := io.ReadFull(io.NewSectionReader(f, off+hdrLen, readLen), buf); err != nil {
				return false
			}
			return moovBytesHasMVHEVC(buf)
		}
		off += boxSize
	}
	return false
}

func moovBytesHasMVHEVC(moov []byte) bool {
	hasLhvC := bytes.Contains(moov, []byte("lhvC"))
	hasVexu := bytes.Contains(moov, []byte("vexu"))
	hasStri := bytes.Contains(moov, []byte("stri"))
	return hasLhvC || (hasVexu && hasStri)
}

func (s *Server) ensureSpatialSBSFile(ctx context.Context, key, fullPath string, fi os.FileInfo) (string, error) {
	if s.ffmpegPath == "" {
		return "", fmt.Errorf("ffmpeg unavailable")
	}
	spatialDir := filepath.Join(s.dataDir, "spatial_cache")
	_ = os.MkdirAll(spatialDir, 0o755)
	h := sha1.Sum([]byte(fmt.Sprintf("sbs|%s|%d|%d", key, fi.Size(), fi.ModTime().Unix())))
	outFile := filepath.Join(spatialDir, hex.EncodeToString(h[:])+".mp4")
	if st, err := os.Stat(outFile); err == nil && st.Size() > 1024 {
		return outFile, nil
	}

	s.spatialMu.Lock()
	defer s.spatialMu.Unlock()
	if st, err := os.Stat(outFile); err == nil && st.Size() > 1024 {
		return outFile, nil
	}

	tmpFile := outFile + ".tmp.mp4"
	_ = os.Remove(tmpFile)

	cmd := exec.CommandContext(ctx, s.ffmpegPath,
		"-y", "-hide_banner", "-loglevel", "error",
		"-view_ids", "-1",
		"-i", fullPath,
		"-filter_complex", "[0:v:0][0:v:1]hstack=inputs=2",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-pix_fmt", "yuv420p",
		"-c:a", "copy",
		"-movflags", "+faststart",
		tmpFile,
	)
	hideCmdWindow(cmd)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmpFile)
		return "", err
	}
	if err := os.Rename(tmpFile, outFile); err != nil {
		_ = os.Remove(tmpFile)
		return "", err
	}
	return outFile, nil
}
