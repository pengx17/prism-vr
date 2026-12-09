package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DepthPoint struct {
	T int64   `json:"t"`
	D float64 `json:"d"`
}

type DepthCurve struct {
	Version int          `json:"version"`
	Stereo  int          `json:"stereo"`
	Ready   bool         `json:"ready"`
	Points  []DepthPoint `json:"points"`
}

type depthJob struct {
	mu     sync.RWMutex
	points []DepthPoint
	ready  bool
	done   chan struct{}
}

func estimateRegionDisparity(gray []byte, stride int, lOffX, lOffY, rOffX, rOffY, eyeW, eyeH int, x0, x1, y0, y1, maxShift int) (float64, bool) {
	if x0 < maxShift {
		x0 = maxShift
	}
	if x1 > eyeW-2 {
		x1 = eyeW - 2
	}
	if y0 < 1 {
		y0 = 1
	}
	if y1 > eyeH-1 {
		y1 = eyeH - 1
	}
	if x1 <= x0+4 || y1 <= y0+4 {
		return 0, false
	}

	var gradSum float64
	var count int
	for y := y0; y < y1; y += 2 {
		row := (lOffY + y) * stride
		for x := x0; x < x1; x += 2 {
			a := int(gray[row+lOffX+x])
			b := int(gray[row+lOffX+x+1])
			d := a - b
			if d < 0 {
				d = -d
			}
			gradSum += float64(d)
			count++
		}
	}
	if count == 0 || gradSum/float64(count) < 2.2 {
		return 0, false
	}

	costs := make([]float64, maxShift+1)
	bestShift := 0
	bestCost := math.MaxFloat64
	worstCost := 0.0

	for shift := 0; shift <= maxShift; shift++ {
		var lSum, rSum float64
		n := 0
		for y := y0; y < y1; y += 2 {
			lRow := (lOffY + y) * stride
			rRow := (rOffY + y) * stride
			for x := x0; x < x1; x += 2 {
				lSum += float64(gray[lRow+lOffX+x])
				rSum += float64(gray[rRow+rOffX+x-shift])
				n++
			}
		}
		if n == 0 {
			continue
		}
		bias := (lSum - rSum) / float64(n)
		var sad float64
		for y := y0; y < y1; y += 2 {
			lRow := (lOffY + y) * stride
			rRow := (rOffY + y) * stride
			for x := x0; x < x1; x += 2 {
				lv := float64(gray[lRow+lOffX+x])
				rv := float64(gray[rRow+rOffX+x-shift]) + bias
				sad += math.Abs(lv - rv)
			}
		}
		cost := sad / float64(n)
		costs[shift] = cost
		if cost < bestCost {
			bestCost = cost
			bestShift = shift
		}
		if cost > worstCost {
			worstCost = cost
		}
	}

	if worstCost < bestCost+1.2 {
		return 0, false
	}

	refined := float64(bestShift)
	if bestShift > 0 && bestShift < maxShift {
		c0 := costs[bestShift-1]
		c1 := costs[bestShift]
		c2 := costs[bestShift+1]
		denom := c0 - 2*c1 + c2
		if denom > 1e-6 {
			delta := 0.5 * (c0 - c2) / denom
			if delta > -0.5 && delta < 0.5 {
				refined += delta
			}
		}
	}
	if refined < 0 {
		refined = 0
	}
	return refined, true
}

func disparityToMetersVR180(shiftPx float64, eyeW int) float64 {
	if eyeW <= 0 || shiftPx <= 0.15 {
		return 3.8
	}
	ang := (shiftPx / float64(eyeW)) * math.Pi
	halfTan := math.Tan(ang * 0.5)
	if halfTan <= 1e-4 {
		return 3.8
	}
	dist := 0.064 / (2.0 * halfTan)
	if dist < 0.20 {
		dist = 0.20
	} else if dist > 3.8 {
		dist = 3.8
	}
	return math.Round(dist*1000) / 1000
}

func estimateStereoDepthMeters(gray []byte, w, h, stereo int) (float64, bool) {
	if w <= 16 || h <= 16 || len(gray) < w*h {
		return 0, false
	}
	var eyeW, eyeH, lOffX, lOffY, rOffX, rOffY int
	switch stereo {
	case 1:
		eyeW = w / 2
		eyeH = h
		lOffX, lOffY = 0, 0
		rOffX, rOffY = eyeW, 0
	case 2:
		eyeW = w
		eyeH = h / 2
		lOffX, lOffY = 0, 0
		rOffX, rOffY = 0, eyeH
	default:
		return 0, false
	}
	maxShift := eyeW / 3
	if maxShift < 6 {
		maxShift = 6
	}

	cShift, cOk := estimateRegionDisparity(
		gray, w, lOffX, lOffY, rOffX, rOffY, eyeW, eyeH,
		eyeW*34/100, eyeW*66/100, eyeH*30/100, eyeH*70/100, maxShift,
	)
	sShift, sOk := estimateRegionDisparity(
		gray, w, lOffX, lOffY, rOffX, rOffY, eyeW, eyeH,
		eyeW*28/100, eyeW*72/100, eyeH*55/100, eyeH*80/100, maxShift,
	)

	if !cOk && !sOk {
		return 0, false
	}
	if cOk && sOk {
		dc := disparityToMetersVR180(cShift, eyeW)
		ds := disparityToMetersVR180(sShift, eyeW)
		if ds < dc {
			return math.Round((ds*0.65+dc*0.35)*1000) / 1000, true
		}
		return dc, true
	}
	if sOk {
		return disparityToMetersVR180(sShift, eyeW), true
	}
	return disparityToMetersVR180(cShift, eyeW), true
}

func smoothDepthPoints(pts []DepthPoint) []DepthPoint {
	if len(pts) <= 2 {
		return pts
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].T < pts[j].T })
	out := make([]DepthPoint, len(pts))
	for i := range pts {
		if i == 0 || i == len(pts)-1 {
			out[i] = pts[i]
			continue
		}
		a, b, c := pts[i-1].D, pts[i].D, pts[i+1].D
		med := b
		if (a <= b && b <= c) || (c <= b && b <= a) {
			med = b
		} else if (b <= a && a <= c) || (c <= a && a <= b) {
			med = a
		} else {
			med = c
		}
		out[i] = DepthPoint{T: pts[i].T, D: math.Round(med*1000) / 1000}
	}
	return out
}

func parseShowinfoPtsMs(line string) (int64, bool) {
	idx := strings.Index(line, "pts_time:")
	if idx < 0 {
		return 0, false
	}
	rest := line[idx+len("pts_time:"):]
	end := strings.IndexAny(rest, " \t\r\n")
	if end >= 0 {
		rest = rest[:end]
	}
	sec, err := strconv.ParseFloat(rest, 64)
	if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		return 0, false
	}
	return int64(math.Round(sec * 1000.0)), true
}

func (s *Server) streamKeyframeDepth(ctx context.Context, fullPath string, stereo int, hwaccel string, job *depthJob) (int, error) {
	if s.ffmpegPath == "" {
		return 0, fmt.Errorf("ffmpeg unavailable")
	}
	w, h := 384, 192
	if stereo == 2 {
		w, h = 192, 384
	}
	frameBytes := w * h
	vf := fmt.Sprintf("scale=%d:%d:flags=fast_bilinear,format=gray,showinfo", w, h)
	args := []string{"-hide_banner", "-loglevel", "info"}
	if hwaccel != "" {
		args = append(args, "-hwaccel", hwaccel)
	}
	args = append(args,
		"-skip_frame", "nokey",
		"-i", fullPath,
		"-an", "-sn", "-dn",
		"-vf", vf,
		"-fps_mode", "passthrough",
		"-f", "rawvideo",
		"pipe:1",
	)
	cmd := exec.CommandContext(ctx, s.ffmpegPath, args...)
	hideCmdWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}

	ptsCh := make(chan int64, 128)
	var errWg sync.WaitGroup
	errWg.Add(1)
	go func() {
		defer errWg.Done()
		defer close(ptsCh)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for sc.Scan() {
			if ms, ok := parseShowinfoPtsMs(sc.Text()); ok {
				select {
				case ptsCh <- ms:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	buf := make([]byte, frameBytes)
	frames := 0
	var lastEmittedMs int64 = -10000
	for {
		_, rerr := io.ReadFull(stdout, buf)
		if rerr != nil {
			break
		}
		ptsMs, ok := <-ptsCh
		if !ok {
			ptsMs = int64(frames) * 5000
		}
		frames++
		if ptsMs-lastEmittedMs < 2500 {
			continue
		}
		if d, dok := estimateStereoDepthMeters(buf, w, h, stereo); dok {
			lastEmittedMs = ptsMs
			job.mu.Lock()
			job.points = append(job.points, DepthPoint{T: ptsMs, D: d})
			job.mu.Unlock()
		}
	}
	errWg.Wait()
	werr := cmd.Wait()
	return frames, werr
}

func (s *Server) handleSubsDepth(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("root")
	rel := r.URL.Query().Get("path")
	stereo, _ := strconv.Atoi(r.URL.Query().Get("stereo"))
	if stereo != 1 && stereo != 2 {
		stereo = 1
	}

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

	fp, err := computeFileFingerprint(full)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cacheDir := filepath.Join(s.dataDir, "subs", fp)
	cacheFile := filepath.Join(cacheDir, fmt.Sprintf("depth_s%d.json", stereo))
	if raw, err := os.ReadFile(cacheFile); err == nil && len(raw) > 2 {
		var cached DepthCurve
		if json.Unmarshal(raw, &cached) == nil && cached.Version >= 2 && cached.Ready && len(cached.Points) > 0 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
			return
		}
	}

	jobKey := fmt.Sprintf("%s|s%d", fp, stereo)
	s.depthMu.Lock()
	if s.depthJobs == nil {
		s.depthJobs = make(map[string]*depthJob)
	}
	job, running := s.depthJobs[jobKey]
	if !running {
		job = &depthJob{done: make(chan struct{})}
		s.depthJobs[jobKey] = job
		s.depthMu.Unlock()

		key := s.stateKey(rootID, cleanRel)
		vm, ok := s.getOrProbeMeta(key, full, fi)
		durSec := 0.0
		if ok {
			durSec = vm.DurationSec
		}
		if durSec <= 1.0 {
			if vm2, ok2 := s.probeMetaSync(key, full, fi); ok2 && vm2.DurationSec > 1.0 {
				durSec = vm2.DurationSec
			}
		}
		if durSec <= 1.0 {
			durSec = 60.0
		}
		go s.runDepthJob(jobKey, full, cacheDir, cacheFile, durSec, stereo, job)
	} else {
		s.depthMu.Unlock()
	}

	select {
	case <-job.done:
	case <-time.After(1500 * time.Millisecond):
	case <-r.Context().Done():
		return
	}

	job.mu.RLock()
	pts := make([]DepthPoint, len(job.points))
	copy(pts, job.points)
	ready := job.ready
	job.mu.RUnlock()

	resp := DepthCurve{
		Version: 2,
		Stereo:  stereo,
		Ready:   ready,
		Points:  smoothDepthPoints(pts),
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) runDepthJob(jobKey, fullPath, cacheDir, cacheFile string, durSec float64, stereo int, job *depthJob) {
	defer func() {
		job.mu.Lock()
		job.ready = true
		pts := smoothDepthPoints(append([]DepthPoint(nil), job.points...))
		job.points = pts
		job.mu.Unlock()
		close(job.done)

		if len(pts) > 0 {
			_ = os.MkdirAll(cacheDir, 0o755)
			curve := DepthCurve{Version: 2, Stereo: stereo, Ready: true, Points: pts}
			if raw, err := json.Marshal(curve); err == nil {
				tmp := cacheFile + ".tmp"
				if os.WriteFile(tmp, raw, 0o644) == nil {
					_ = os.Rename(tmp, cacheFile)
				}
			}
		}

		s.depthMu.Lock()
		delete(s.depthJobs, jobKey)
		s.depthMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	_ = durSec

	frames, _ := s.streamKeyframeDepth(ctx, fullPath, stereo, "cuda", job)
	if frames == 0 {
		job.mu.Lock()
		job.points = nil
		job.mu.Unlock()
		_, _ = s.streamKeyframeDepth(ctx, fullPath, stereo, "", job)
	}
}
