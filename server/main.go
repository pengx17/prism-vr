package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type RootDef struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Dir        string `json:"-"`
	VideoCount int    `json:"videoCount"`
}

type VideoMeta struct {
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	DurationSec float64 `json:"durationSec"`
	Size        int64   `json:"size"`
	ModUnix     int64   `json:"modUnix"`
	IsSpatial   bool    `json:"isSpatial,omitempty"`
}

type VideoState struct {
	ProgressMs int64  `json:"progressMs"`
	DurationMs int64  `json:"durationMs"`
	Projection string `json:"projection,omitempty"`
	UpdatedAt  int64  `json:"updatedAt"`
}

type Entry struct {
	RootID        string    `json:"rootId,omitempty"`
	Name          string    `json:"name"`
	RelPath       string    `json:"relPath"`
	IsDir         bool      `json:"isDir"`
	Size          int64     `json:"size"`
	Mtime         int64     `json:"mtime"`
	Width         int       `json:"width,omitempty"`
	Height        int       `json:"height,omitempty"`
	DurationSec   float64   `json:"durationSec,omitempty"`
	Projection    string    `json:"projection,omitempty"`
	ProgressMs    int64     `json:"progressMs,omitempty"`
	ThumbURL      string    `json:"thumbUrl,omitempty"`
	MediaURL      string    `json:"mediaUrl,omitempty"`
	Parts         int       `json:"parts,omitempty"`
	VideoCount    int       `json:"videoCount,omitempty"`
	HasSub        bool      `json:"hasSub,omitempty"`
	PartPaths     []string  `json:"partPaths,omitempty"`
	PartMediaURLs []string  `json:"partMediaUrls,omitempty"`
	PartDurations []float64 `json:"partDurations,omitempty"`
}

type Server struct {
	rootsMu    sync.RWMutex
	roots      []RootDef
	rootMap    map[string]RootDef
	subCfg     SubtitleConfig
	netSources []NetworkSource
	dataDir    string
	thumbDir   string
	ffmpegPath string
	ffprobe    string
	hostName   string
	port       int

	subs    *SubtitleManager
	updater *Updater

	metaMu      sync.RWMutex
	meta        map[string]VideoMeta
	stateMu     sync.RWMutex
	state       map[string]VideoState
	probeActive sync.Map

	clientMu       sync.RWMutex
	lastClientIP   string
	lastClientSeen time.Time

	logMu sync.Mutex
	logs  []LogEntry

	thumbSem   chan struct{}
	probeSem   chan struct{}
	scrubSem   chan struct{}
	scrubCache *scrubLRU
	spatialMu  sync.Mutex
	depthMu    sync.Mutex
	depthJobs  map[string]*depthJob

	metaSaveMu    sync.Mutex
	metaSaveTimer *time.Timer
	dirCountMu    sync.RWMutex
	dirCounts     map[string]cachedDirCount
}

type cachedDirCount struct {
	count int
	at    time.Time
}

var videoExts = map[string]bool{
	".mp4":  true,
	".mkv":  true,
	".mov":  true,
	".webm": true,
	".avi":  true,
	".m4v":  true,
	".ts":   true,
	".wmv":  true,
}

var (
	reBracketTag = regexp.MustCompile(`[\[\(【（][^\]\)】）]{1,48}[\]\)】）]`)
	reMultiSep   = regexp.MustCompile(`[\s._]+`)
	rePartWord   = regexp.MustCompile(`(?i)^(.*?)(?:[\s._\-]*)((?:part|pt|cd|disc|disk|ep)[\s._\-]*(\d{1,3}))$`)
	rePartNum    = regexp.MustCompile(`(?i)^(.+?)[\s._\-]+(\d{1,2})$`)
	rePartAlpha  = regexp.MustCompile(`(?i)^(.+?)[\s._\-]+([a-f])$`)
	reBarePart   = regexp.MustCompile(`(?i)^(?:(?:part|pt|cd|disc|disk|ep)[\s._\-]*)?(\d{1,3}|[a-f])$`)
)

var noiseTokens = map[string]bool{
	"8k": true, "7k": true, "6k": true, "5k": true, "4k": true, "2k": true,
	"4320p": true, "2880p": true, "2160p": true, "1440p": true, "1080p": true, "720p": true,
	"vr": true, "vr180": true, "vr360": true, "180": true, "360": true, "180x180": true, "360x180": true,
	"sbs": true, "lr": true, "rl": true, "tb": true, "ou": true, "3dh": true, "3dv": true, "3d": true,
	"fisheye": true, "fisheye190": true, "fisheye200": true, "mkx200": true, "overunder": true, "topbottom": true,
	"30fps": true, "50fps": true, "60fps": true, "90fps": true, "120fps": true, "fps": true,
	"hevc": true, "h265": true, "x265": true, "h264": true, "x264": true, "av1": true, "vp9": true,
	"10bit": true, "8bit": true, "hdr": true, "hdr10": true, "sdr": true,
	"aac": true, "ac3": true, "dts": true, "flac": true, "mp4": true, "mkv": true,
	"web-dl": true, "webdl": true, "webrip": true, "bluray": true, "bdrip": true, "remux": true,
	"full": true, "hq": true, "uhd": true, "fhd": true, "hd": true, "raw": true,
}

func isVideoFile(name string) bool {
	return videoExts[strings.ToLower(filepath.Ext(name))]
}

func stripVideoExt(name string) string {
	ext := filepath.Ext(name)
	if videoExts[strings.ToLower(ext)] {
		return strings.TrimSuffix(name, ext)
	}
	return name
}

func cleanDisplayName(raw string) string {
	stem := strings.TrimSpace(stripVideoExt(raw))
	if stem == "" {
		return raw
	}
	noBrackets := reBracketTag.ReplaceAllString(stem, " ")
	cleaned := cleanTokens(noBrackets)
	if cleaned == "" {
		cleaned = cleanTokens(strings.NewReplacer("[", " ", "]", " ", "(", " ", ")", " ", "【", " ", "】", " ").Replace(stem))
	}
	if cleaned == "" {
		return strings.TrimSpace(reMultiSep.ReplaceAllString(stem, " "))
	}
	return cleaned
}

func cleanTokens(s string) string {
	s = reMultiSep.ReplaceAllString(s, " ")
	fields := strings.Fields(s)
	kept := make([]string, 0, len(fields))
	for _, f := range fields {
		trimmed := strings.Trim(f, "-–—|:,;")
		if trimmed == "" {
			continue
		}
		low := strings.ToLower(trimmed)
		if noiseTokens[low] {
			continue
		}
		if strings.Contains(trimmed, "-") && allNoiseHyphenated(trimmed) {
			continue
		}
		kept = append(kept, trimmed)
	}
	out := strings.Trim(strings.Join(kept, " "), " -–—|:,;")
	return out
}

func allNoiseHyphenated(tok string) bool {
	parts := strings.Split(tok, "-")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			continue
		}
		if !noiseTokens[strings.ToLower(p)] {
			return false
		}
	}
	return true
}

type partKey struct {
	base  string
	order int
}

func stripTrailingNoiseTokens(stem string) string {
	s := strings.TrimSpace(stem)
	for {
		idx := strings.LastIndexAny(s, " ._-")
		if idx <= 0 {
			break
		}
		tail := strings.ToLower(strings.TrimSpace(s[idx+1:]))
		if tail == "" || noiseTokens[tail] || allNoiseHyphenated(tail) {
			s = strings.TrimSpace(s[:idx])
			continue
		}
		break
	}
	return s
}

func parsePartStem(stem string) (partKey, bool) {
	s := stripTrailingNoiseTokens(stem)
	if m := rePartWord.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[3])
		return partKey{base: normalizePartBase(m[1]), order: n}, true
	}
	if m := reBarePart.FindStringSubmatch(s); m != nil {
		return partKey{base: "", order: parsePartOrder(m[1])}, true
	}
	if m := rePartNum.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[2])
		return partKey{base: normalizePartBase(m[1]), order: n}, true
	}
	if m := rePartAlpha.FindStringSubmatch(s); m != nil {
		return partKey{base: normalizePartBase(m[1]), order: parsePartOrder(m[2])}, true
	}
	return partKey{}, false
}

func filterMainDirVideos(files []rawDirVideo) []rawDirVideo {
	if len(files) <= 1 {
		return files
	}
	var maxSize int64
	for _, f := range files {
		if f.Info != nil && f.Info.Size() > maxSize {
			maxSize = f.Info.Size()
		}
	}
	const minLargeVideo = int64(200) * 1024 * 1024
	if maxSize < minLargeVideo {
		return files
	}
	cutoff := maxSize / 20
	if cutoff < 50*1024*1024 {
		cutoff = 50 * 1024 * 1024
	}
	out := make([]rawDirVideo, 0, len(files))
	for _, f := range files {
		if f.Info == nil || f.Info.Size() >= cutoff {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return files
	}
	return out
}

func normalizePartBase(s string) string {
	return strings.ToLower(strings.Trim(reMultiSep.ReplaceAllString(s, " "), " -_"))
}

func parsePartOrder(tok string) int {
	if n, err := strconv.Atoi(tok); err == nil {
		return n
	}
	low := strings.ToLower(tok)
	if len(low) == 1 && low[0] >= 'a' && low[0] <= 'z' {
		return int(low[0]-'a') + 1
	}
	return 0
}

type rawDirVideo struct {
	Name string
	Info os.FileInfo
}

func orderMultiPartVideos(files []rawDirVideo) ([]rawDirVideo, bool) {
	if len(files) < 2 {
		return nil, false
	}
	type tagged struct {
		f   rawDirVideo
		key partKey
	}
	items := make([]tagged, 0, len(files))
	seenOrder := make(map[int]bool, len(files))
	var commonBase string
	for i, f := range files {
		pk, ok := parsePartStem(stripVideoExt(f.Name))
		if !ok {
			return nil, false
		}
		if i == 0 {
			commonBase = pk.base
		} else if pk.base != commonBase {
			return nil, false
		}
		if seenOrder[pk.order] {
			return nil, false
		}
		seenOrder[pk.order] = true
		items = append(items, tagged{f: f, key: pk})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].key.order != items[j].key.order {
			return items[i].key.order < items[j].key.order
		}
		return items[i].f.Name < items[j].f.Name
	})
	out := make([]rawDirVideo, len(items))
	for i, it := range items {
		out[i] = it.f
	}
	return out, true
}

func detectProjection(name string, w, h int) string {
	low := strings.ToLower(name)
	is360 := strings.Contains(low, "360")
	is180 := strings.Contains(low, "180") || strings.Contains(low, "mkx200") || strings.Contains(low, "fisheye")
	isTB := strings.Contains(low, "_tb") || strings.Contains(low, "_ou") || strings.Contains(low, "3dv") || strings.Contains(low, "overunder") || strings.Contains(low, "topbottom")
	isLR := strings.Contains(low, "_lr") || strings.Contains(low, "sbs") || strings.Contains(low, "3dh") || strings.Contains(low, "_sbs")

	if is360 {
		if isTB {
			return "vr360_ou"
		}
		if isLR {
			return "vr360_sbs"
		}
		return "vr360_mono"
	}
	if is180 {
		if isTB {
			return "vr180_ou"
		}
		return "vr180_sbs"
	}
	if strings.Contains(low, "vr") && (isLR || strings.Contains(low, "8k") || strings.Contains(low, "6k") || strings.Contains(low, "4k")) {
		if isTB {
			return "vr180_ou"
		}
		return "vr180_sbs"
	}
	if w >= 3840 && h > 0 {
		aspect := float64(w) / float64(h)
		if aspect >= 1.92 && aspect <= 2.08 {
			return "vr180_sbs"
		}
	}
	if strings.Contains(low, "mvhevc") || strings.Contains(low, "mv-hevc") || strings.Contains(low, "spatial_video") || strings.Contains(low, "spatialvideo") {
		return "spatial_mvhevc"
	}
	if isLR {
		return "flat_sbs"
	}
	return "flat_2d"
}

type recentCandidate struct {
	Key   string
	State VideoState
}

func selectRecentCandidates(states map[string]VideoState, limit int) []recentCandidate {
	if limit <= 0 {
		return nil
	}
	out := make([]recentCandidate, 0, len(states))
	for k, st := range states {
		if st.ProgressMs < 10_000 {
			continue
		}
		if st.DurationMs > 0 && float64(st.ProgressMs)/float64(st.DurationMs) >= 0.95 {
			continue
		}
		out = append(out, recentCandidate{Key: k, State: st})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].State.UpdatedAt != out[j].State.UpdatedAt {
			return out[i].State.UpdatedAt > out[j].State.UpdatedAt
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Server) resolvePath(rootID, rel string) (string, string, error) {
	rd, ok := s.getRoot(rootID)
	if !ok {
		return "", "", fmt.Errorf("unknown root")
	}
	clean := filepath.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if clean == "." || clean == "/" || clean == "" {
		return rd.Dir, "", nil
	}
	clean = strings.TrimPrefix(clean, "/")
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", "", fmt.Errorf("invalid path")
	}
	full := filepath.Join(rd.Dir, filepath.FromSlash(clean))
	relCheck, err := filepath.Rel(rd.Dir, full)
	if err != nil || strings.HasPrefix(relCheck, "..") {
		return "", "", fmt.Errorf("path escape")
	}
	return full, filepath.ToSlash(relCheck), nil
}

func (s *Server) stateKey(rootID, rel string) string {
	return rootID + "/" + strings.TrimPrefix(filepath.ToSlash(rel), "/")
}

func splitStateKey(key string) (string, string, bool) {
	idx := strings.IndexByte(key, '/')
	if idx <= 0 || idx+1 >= len(key) {
		return "", "", false
	}
	return key[:idx], key[idx+1:], true
}

func (s *Server) loadCaches() {
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "meta.json")); err == nil {
		_ = json.Unmarshal(b, &s.meta)
	}
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "state.json")); err == nil {
		_ = json.Unmarshal(b, &s.state)
	}
}

func (s *Server) saveMeta() {
	s.metaMu.RLock()
	b, err := json.Marshal(s.meta)
	s.metaMu.RUnlock()
	if err == nil && s.dataDir != "" {
		_ = os.WriteFile(filepath.Join(s.dataDir, "meta.json"), b, 0o644)
	}
}

func (s *Server) scheduleSaveMeta() {
	s.metaSaveMu.Lock()
	defer s.metaSaveMu.Unlock()
	if s.metaSaveTimer != nil {
		s.metaSaveTimer.Reset(1500 * time.Millisecond)
		return
	}
	s.metaSaveTimer = time.AfterFunc(1500*time.Millisecond, func() {
		s.saveMeta()
	})
}

func (s *Server) invalidateDirCountCache() {
	s.dirCountMu.Lock()
	s.dirCounts = nil
	s.dirCountMu.Unlock()
}

func (s *Server) cachedCountVideosRecursive(dirFull string) int {
	now := time.Now()
	s.dirCountMu.RLock()
	if s.dirCounts != nil {
		if entry, ok := s.dirCounts[dirFull]; ok && now.Sub(entry.at) < 15*time.Second {
			s.dirCountMu.RUnlock()
			return entry.count
		}
	}
	s.dirCountMu.RUnlock()
	n := s.countVideosRecursive(dirFull)
	s.dirCountMu.Lock()
	if s.dirCounts == nil {
		s.dirCounts = make(map[string]cachedDirCount)
	}
	s.dirCounts[dirFull] = cachedDirCount{count: n, at: now}
	s.dirCountMu.Unlock()
	return n
}

func (s *Server) saveState() {
	s.stateMu.RLock()
	b, err := json.MarshalIndent(s.state, "", "  ")
	s.stateMu.RUnlock()
	if err == nil {
		_ = os.WriteFile(filepath.Join(s.dataDir, "state.json"), b, 0o644)
	}
}

func (s *Server) probeMetaSync(key, fullPath string, fi os.FileInfo) (VideoMeta, bool) {
	s.metaMu.RLock()
	m, ok := s.meta[key]
	s.metaMu.RUnlock()
	if ok && m.Size == fi.Size() && m.ModUnix == fi.ModTime().Unix() {
		return m, true
	}
	if s.ffprobe == "" {
		return VideoMeta{}, false
	}
	s.probeSem <- struct{}{}
	defer func() { <-s.probeSem }()

	s.metaMu.RLock()
	m, ok = s.meta[key]
	s.metaMu.RUnlock()
	if ok && m.Size == fi.Size() && m.ModUnix == fi.ModTime().Unix() {
		return m, true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.ffprobe,
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height:format=duration",
		"-of", "json",
		fullPath,
	)
	hideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return VideoMeta{}, false
	}
	var parsed struct {
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(out, &parsed) != nil || len(parsed.Streams) == 0 {
		return VideoMeta{}, false
	}
	dur, _ := strconv.ParseFloat(parsed.Format.Duration, 64)
	vm := VideoMeta{
		Width:       parsed.Streams[0].Width,
		Height:      parsed.Streams[0].Height,
		DurationSec: dur,
		Size:        fi.Size(),
		ModUnix:     fi.ModTime().Unix(),
		IsSpatial:   detectSpatialMVHEVC(fullPath),
	}
	s.metaMu.Lock()
	s.meta[key] = vm
	s.metaMu.Unlock()
	s.scheduleSaveMeta()
	return vm, true
}

func (s *Server) getOrProbeMeta(key, fullPath string, fi os.FileInfo) (VideoMeta, bool) {
	s.metaMu.RLock()
	m, ok := s.meta[key]
	s.metaMu.RUnlock()
	if ok && m.Size == fi.Size() && m.ModUnix == fi.ModTime().Unix() {
		return m, true
	}
	if s.ffprobe == "" {
		return VideoMeta{}, false
	}
	if _, loaded := s.probeActive.LoadOrStore(key, struct{}{}); !loaded {
		go func() {
			defer s.probeActive.Delete(key)
			_, _ = s.probeMetaSync(key, fullPath, fi)
		}()
	}
	return VideoMeta{}, false
}

func (s *Server) prewarmRoots() {
	if s.ffprobe == "" {
		return
	}
	for _, r := range s.snapshotRoots() {
		rootID := r.ID
		rootDir := r.Dir
		_ = filepath.WalkDir(rootDir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
				if d.IsDir() && path != rootDir {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !isVideoFile(name) {
				return nil
			}
			fi, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			rel, rerr := filepath.Rel(rootDir, path)
			if rerr != nil {
				return nil
			}
			key := s.stateKey(rootID, filepath.ToSlash(rel))
			_, _ = s.probeMetaSync(key, path, fi)
			return nil
		})
	}
}

func makeQueryURL(endpoint, rootID, relPath string) string {
	q := url.Values{}
	q.Set("root", rootID)
	q.Set("path", relPath)
	return endpoint + "?" + q.Encode()
}

func (s *Server) buildVideoEntry(rootID, relPath, displayName, fullPath string, info os.FileInfo) Entry {
	key := s.stateKey(rootID, relPath)
	vm, _ := s.getOrProbeMeta(key, fullPath, info)
	s.stateMu.RLock()
	st := s.state[key]
	s.stateMu.RUnlock()

	proj := st.Projection
	if proj == "" {
		if vm.IsSpatial {
			proj = "spatial_mvhevc"
		} else {
			proj = detectProjection(info.Name()+" "+displayName, vm.Width, vm.Height)
		}
	}
	durSec := vm.DurationSec
	if durSec <= 0 && st.DurationMs > 0 {
		durSec = float64(st.DurationMs) / 1000.0
	}
	return Entry{
		RootID:      rootID,
		Name:        cleanDisplayName(displayName),
		RelPath:     relPath,
		IsDir:       false,
		Size:        info.Size(),
		Mtime:       info.ModTime().Unix(),
		Width:       vm.Width,
		Height:      vm.Height,
		DurationSec: durSec,
		Projection:  proj,
		ProgressMs:  st.ProgressMs,
		ThumbURL:    makeQueryURL("/api/thumb", rootID, relPath),
		MediaURL:    makeQueryURL("/api/media", rootID, relPath),
		Parts:       1,
		HasSub:      s.subs != nil && s.subs.hasAnySubtitles(fullPath),
	}
}

func (s *Server) tryCollapseDir(rootID, dirRel, dirName, dirFull string, dirInfo os.FileInfo) (Entry, bool) {
	children, err := os.ReadDir(dirFull)
	if err != nil {
		return Entry{}, false
	}
	var videos []rawDirVideo
	for _, ch := range children {
		cname := ch.Name()
		if strings.HasPrefix(cname, ".") || strings.HasPrefix(cname, "$") {
			continue
		}
		if ch.IsDir() {
			return Entry{}, false
		}
		if !isVideoFile(cname) {
			continue
		}
		ci, err := ch.Info()
		if err != nil {
			continue
		}
		videos = append(videos, rawDirVideo{Name: cname, Info: ci})
	}
	videos = filterMainDirVideos(videos)
	if len(videos) == 1 {
		v := videos[0]
		vRel := dirRel + "/" + v.Name
		vFull := filepath.Join(dirFull, v.Name)
		label := v.Name
		if len(cleanDisplayName(dirName)) > len(cleanDisplayName(v.Name)) {
			label = dirName
		}
		e := s.buildVideoEntry(rootID, vRel, label, vFull, v.Info)
		if dirInfo.ModTime().Unix() > e.Mtime {
			e.Mtime = dirInfo.ModTime().Unix()
		}
		return e, true
	}
	ordered, ok := orderMultiPartVideos(videos)
	if !ok {
		return Entry{}, false
	}
	partPaths := make([]string, len(ordered))
	partURLs := make([]string, len(ordered))
	partDurs := make([]float64, len(ordered))
	var totalSize int64
	var totalDur float64
	var latestMtime int64 = dirInfo.ModTime().Unix()
	var width, height int
	var hasSub bool
	for i, v := range ordered {
		pRel := dirRel + "/" + v.Name
		pFull := filepath.Join(dirFull, v.Name)
		partPaths[i] = pRel
		partURLs[i] = makeQueryURL("/api/media", rootID, pRel)
		totalSize += v.Info.Size()
		if mt := v.Info.ModTime().Unix(); mt > latestMtime {
			latestMtime = mt
		}
		if !hasSub && s.subs != nil && s.subs.hasAnySubtitles(pFull) {
			hasSub = true
		}
		vm, _ := s.getOrProbeMeta(s.stateKey(rootID, pRel), pFull, v.Info)
		partDurs[i] = vm.DurationSec
		totalDur += vm.DurationSec
		if i == 0 {
			width = vm.Width
			height = vm.Height
		}
	}
	primaryRel := partPaths[0]
	key := s.stateKey(rootID, primaryRel)
	s.stateMu.RLock()
	st := s.state[key]
	s.stateMu.RUnlock()
	proj := st.Projection
	if proj == "" {
		proj = detectProjection(dirName+" "+ordered[0].Name, width, height)
	}
	if totalDur <= 0 && st.DurationMs > 0 {
		totalDur = float64(st.DurationMs) / 1000.0
	}
	return Entry{
		RootID:        rootID,
		Name:          cleanDisplayName(dirName),
		RelPath:       primaryRel,
		IsDir:         false,
		Size:          totalSize,
		Mtime:         latestMtime,
		Width:         width,
		Height:        height,
		DurationSec:   totalDur,
		Projection:    proj,
		ProgressMs:    st.ProgressMs,
		ThumbURL:      makeQueryURL("/api/thumb", rootID, primaryRel),
		MediaURL:      partURLs[0],
		Parts:         len(ordered),
		HasSub:        hasSub,
		PartPaths:     partPaths,
		PartMediaURLs: partURLs,
		PartDurations: partDurs,
	}, true
}

func (s *Server) countLeafCollapse(dirFull string) (int, bool) {
	children, err := os.ReadDir(dirFull)
	if err != nil {
		return 0, false
	}
	var videos []rawDirVideo
	for _, ch := range children {
		cname := ch.Name()
		if strings.HasPrefix(cname, ".") || strings.HasPrefix(cname, "$") {
			continue
		}
		if ch.IsDir() {
			return 0, false
		}
		if !isVideoFile(cname) {
			continue
		}
		ci, err := ch.Info()
		if err != nil {
			continue
		}
		videos = append(videos, rawDirVideo{Name: cname, Info: ci})
	}
	videos = filterMainDirVideos(videos)
	if len(videos) == 1 {
		return 1, true
	}
	if _, ok := orderMultiPartVideos(videos); ok {
		return 1, true
	}
	return 0, false
}

func (s *Server) countVideosRecursive(dirFull string) int {
	items, err := os.ReadDir(dirFull)
	if err != nil {
		return 0
	}
	total := 0
	for _, it := range items {
		name := it.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
			continue
		}
		if it.IsDir() {
			subFull := filepath.Join(dirFull, name)
			if c, ok := s.countLeafCollapse(subFull); ok {
				total += c
			} else {
				total += s.countVideosRecursive(subFull)
			}
			continue
		}
		if isVideoFile(name) {
			total++
		}
	}
	return total
}

func (s *Server) collectFlatVideos(rootID, baseRel, dirFull string, out *[]Entry) {
	items, err := os.ReadDir(dirFull)
	if err != nil {
		return
	}
	for _, it := range items {
		name := it.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
			continue
		}
		info, err := it.Info()
		if err != nil {
			continue
		}
		itemRel := name
		if baseRel != "" {
			itemRel = baseRel + "/" + name
		}
		itemFull := filepath.Join(dirFull, name)
		if it.IsDir() {
			if merged, ok := s.tryCollapseDir(rootID, itemRel, name, itemFull, info); ok {
				*out = append(*out, merged)
				continue
			}
			s.collectFlatVideos(rootID, itemRel, itemFull, out)
			continue
		}
		if !isVideoFile(name) {
			continue
		}
		*out = append(*out, s.buildVideoEntry(rootID, itemRel, name, itemFull, info))
	}
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	s.recordClientActivity(r, "ping")
	roots := s.snapshotRoots()
	rootsResp := make([]RootDef, len(roots))
	for i, rd := range roots {
		rd.VideoCount = s.cachedCountVideosRecursive(rd.Dir)
		rootsResp[i] = rd
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    true,
		"name":  s.getHostName(),
		"roots": rootsResp,
	})
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	s.recordClientActivity(r, "list")
	rootID := r.URL.Query().Get("root")
	mode := r.URL.Query().Get("mode")
	roots := s.snapshotRoots()
	if rootID == "" && len(roots) > 0 {
		rootID = roots[0].ID
	}

	if rootID == "all" {
		entries := make([]Entry, 0, 64)
		for _, rd := range roots {
			s.collectFlatVideos(rd.ID, "", rd.Dir, &entries)
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Mtime != entries[j].Mtime {
				return entries[i].Mtime > entries[j].Mtime
			}
			return entries[i].Name < entries[j].Name
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"root":    "all",
			"path":    "",
			"mode":    "flat",
			"entries": entries,
		})
		return
	}

	rel := r.URL.Query().Get("path")
	full, cleanRel, err := s.resolvePath(rootID, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if mode == "flat" {
		entries := make([]Entry, 0, 64)
		s.collectFlatVideos(rootID, cleanRel, full, &entries)
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Mtime != entries[j].Mtime {
				return entries[i].Mtime > entries[j].Mtime
			}
			return entries[i].Name < entries[j].Name
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"root":    rootID,
			"path":    cleanRel,
			"mode":    "flat",
			"entries": entries,
		})
		return
	}

	items, err := os.ReadDir(full)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	entries := make([]Entry, 0, len(items))
	for _, it := range items {
		name := it.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
			continue
		}
		info, err := it.Info()
		if err != nil {
			continue
		}
		itemRel := name
		if cleanRel != "" {
			itemRel = cleanRel + "/" + name
		}
		if it.IsDir() {
			subFull := filepath.Join(full, name)
			if merged, ok := s.tryCollapseDir(rootID, itemRel, name, subFull, info); ok {
				entries = append(entries, merged)
				continue
			}
			vc := s.countVideosRecursive(subFull)
			if vc == 0 {
				continue
			}
			entries = append(entries, Entry{
				RootID:     rootID,
				Name:       name,
				RelPath:    itemRel,
				IsDir:      true,
				Mtime:      info.ModTime().Unix(),
				VideoCount: vc,
			})
			continue
		}
		if !isVideoFile(name) {
			continue
		}
		entries = append(entries, s.buildVideoEntry(rootID, itemRel, name, filepath.Join(full, name), info))
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Mtime > entries[j].Mtime
	})

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"root":    rootID,
		"path":    cleanRel,
		"mode":    "folder",
		"entries": entries,
	})
}

func (s *Server) handleRecent(w http.ResponseWriter, r *http.Request) {
	limit := 3
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 30 {
		limit = v
	}
	s.stateMu.RLock()
	snapshot := make(map[string]VideoState, len(s.state))
	for k, v := range s.state {
		snapshot[k] = v
	}
	s.stateMu.RUnlock()

	candidates := selectRecentCandidates(snapshot, limit*3)
	entries := make([]Entry, 0, limit)
	for _, c := range candidates {
		if len(entries) >= limit {
			break
		}
		rootID, relPath, ok := splitStateKey(c.Key)
		if !ok {
			continue
		}
		full, cleanRel, err := s.resolvePath(rootID, relPath)
		if err != nil {
			continue
		}
		fi, err := os.Stat(full)
		if err != nil || fi.IsDir() {
			continue
		}
		parentRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(cleanRel)))
		if parentRel != "." && parentRel != "" {
			parentFull := filepath.Dir(full)
			if pfi, perr := os.Stat(parentFull); perr == nil && pfi.IsDir() {
				if merged, ok := s.tryCollapseDir(rootID, parentRel, filepath.Base(parentFull), parentFull, pfi); ok && merged.RelPath == cleanRel {
					entries = append(entries, merged)
					continue
				}
			}
		}
		entries = append(entries, s.buildVideoEntry(rootID, cleanRel, fi.Name(), full, fi))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"entries": entries,
	})
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	s.recordClientActivity(r, "play")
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
	servePath := full
	if r.URL.Query().Get("raw") != "1" {
		wantSpatial := r.URL.Query().Get("spatial") == "sbs"
		if !wantSpatial {
			key := s.stateKey(rootID, cleanRel)
			s.metaMu.RLock()
			vm := s.meta[key]
			s.metaMu.RUnlock()
			wantSpatial = vm.IsSpatial
		}
		if wantSpatial {
			if sbsPath, serr := s.ensureSpatialSBSFile(r.Context(), s.stateKey(rootID, cleanRel), full, fi); serr == nil {
				servePath = sbsPath
			}
		}
	}
	f, err := os.Open(servePath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	sfi, err := f.Stat()
	if err != nil || sfi.IsDir() {
		http.Error(w, "not a file", http.StatusBadRequest)
		return
	}
	ext := strings.ToLower(filepath.Ext(servePath))
	if ext == ".mkv" {
		w.Header().Set("Content-Type", "video/x-matroska")
	} else if ct := mime.TypeByExtension(ext); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, sfi.Name(), sfi.ModTime(), f)
}

func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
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
	key := s.stateKey(rootID, cleanRel)
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", key, fi.Size(), fi.ModTime().Unix())))
	thumbFile := filepath.Join(s.thumbDir, hex.EncodeToString(h[:])+".jpg")

	if _, err := os.Stat(thumbFile); err != nil {
		if s.ffmpegPath == "" {
			http.Error(w, "ffmpeg unavailable", http.StatusNotFound)
			return
		}
		s.thumbSem <- struct{}{}
		_, statErr := os.Stat(thumbFile)
		if statErr != nil {
			vm, ok := s.probeMetaSync(key, full, fi)
			proj := detectProjection(fi.Name(), vm.Width, vm.Height)
			vf := "scale=480:-2"
			if strings.HasSuffix(proj, "_sbs") {
				vf = "crop=iw/2:ih:0:0,scale=480:-2"
			} else if strings.HasSuffix(proj, "_ou") {
				vf = "crop=iw:ih/2:0:0,scale=480:-2"
			}
			seekSec := "15"
			if ok && vm.DurationSec > 20 {
				seekSec = strconv.Itoa(int(vm.DurationSec * 0.12))
			}
			tmp := thumbFile + ".tmp.jpg"
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			cmd := exec.CommandContext(ctx, s.ffmpegPath,
				"-y", "-ss", seekSec, "-i", full,
				"-an", "-sn", "-dn", "-threads", "2",
				"-frames:v", "1", "-vf", vf, "-q:v", "4", tmp,
			)
			hideCmdWindow(cmd)
			err = cmd.Run()
			cancel()
			if err != nil {
				ctx2, cancel2 := context.WithTimeout(r.Context(), 8*time.Second)
				cmd2 := exec.CommandContext(ctx2, s.ffmpegPath,
					"-y", "-ss", "1", "-i", full,
					"-an", "-sn", "-dn", "-threads", "2",
					"-frames:v", "1", "-vf", vf, "-q:v", "4", tmp,
				)
				hideCmdWindow(cmd2)
				err = cmd2.Run()
				cancel2()
			}
			if err == nil {
				_ = os.Rename(tmp, thumbFile)
			} else {
				_ = os.Remove(tmp)
			}
		}
		<-s.thumbSem
	}

	if _, err := os.Stat(thumbFile); err != nil {
		http.Error(w, "thumb failed", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, thumbFile)
}

func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Root       string `json:"root"`
		Path       string `json:"path"`
		ProgressMs int64  `json:"progressMs"`
		DurationMs int64  `json:"durationMs"`
		Projection string `json:"projection"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, cleanRel, err := s.resolvePath(body.Root, body.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key := s.stateKey(body.Root, cleanRel)
	s.stateMu.Lock()
	cur := s.state[key]
	if body.ProgressMs >= 0 {
		cur.ProgressMs = body.ProgressMs
	}
	if body.DurationMs > 0 {
		cur.DurationMs = body.DurationMs
	}
	if body.Projection != "" {
		cur.Projection = body.Projection
	}
	cur.UpdatedAt = time.Now().Unix()
	s.state[key] = cur
	s.stateMu.Unlock()
	s.saveState()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func startDiscoveryResponder(srv *Server, httpPort int) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 13399})
	if err != nil {
		log.Printf("discovery udp listen skipped: %v", err)
		return
	}
	go func() {
		defer conn.Close()
		buf := make([]byte, 256)
		for {
			n, addr, err := conn.ReadFromUDP(buf)
			if err != nil {
				continue
			}
			if strings.TrimSpace(string(buf[:n])) == "PRISMVR_DISCOVER" {
				resp, _ := json.Marshal(map[string]any{
					"app":  "prismvr",
					"name": srv.getHostName(),
					"port": httpPort,
				})
				_, _ = conn.WriteToUDP(resp, addr)
			}
		}
	}()
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleDashboard)
	mux.HandleFunc("/api/ping", s.handlePing)
	mux.HandleFunc("/api/list", s.handleList)
	mux.HandleFunc("/api/recent", s.handleRecent)
	mux.HandleFunc("/api/media", s.handleMedia)
	mux.HandleFunc("/api/thumb", s.handleThumb)
	mux.HandleFunc("/api/scrub", s.handleScrub)
	mux.HandleFunc("/api/progress", s.handleProgress)
	mux.HandleFunc("/api/subs", s.handleSubsList)
	mux.HandleFunc("/api/subs/cues", s.handleSubsCues)
	mux.HandleFunc("/api/subs/generate", s.handleSubsGenerate)
	mux.HandleFunc("/api/subs/job", s.handleSubsJob)
	mux.HandleFunc("/api/subs/depth", s.handleSubsDepth)
	mux.HandleFunc("/api/network-sources", s.handleNetworkSources)
	mux.HandleFunc("/api/admin/status", s.handleAdminStatus)
	mux.HandleFunc("/api/admin/roots", s.handleAdminRoots)
	mux.HandleFunc("/api/admin/network-sources", s.handleAdminNetworkSources)
	mux.HandleFunc("/api/admin/settings", s.handleAdminSettings)
	mux.HandleFunc("/api/admin/browse", s.handleAdminBrowse)
	mux.HandleFunc("/api/admin/open-folder", s.handleAdminOpenFolder)
	mux.HandleFunc("/api/admin/rescan", s.handleAdminRescan)
	mux.HandleFunc("/api/admin/subs/status", s.handleAdminSubsStatus)
	mux.HandleFunc("/api/admin/subs/config", s.handleAdminSubsConfig)
	mux.HandleFunc("/api/admin/subs/download", s.handleAdminSubsDownload)
	mux.HandleFunc("/api/admin/subs/pregen", s.handleAdminSubsPregen)
	mux.HandleFunc("/api/admin/subs/export", s.handleAdminSubsExport)
	mux.HandleFunc("/api/admin/update", s.handleAdminUpdate)
	return mux
}

func main() {
	addr := flag.String("addr", ":1339", "listen address")
	name := flag.String("name", "", "server display name")
	noTray := flag.Bool("no-tray", false, "run headless without system tray")
	openUI := flag.Bool("open", false, "open dashboard in browser on startup")
	flag.Parse()

	port := 1339
	if _, p, err := net.SplitHostPort(*addr); err == nil {
		if v, err := strconv.Atoi(p); err == nil {
			port = v
		}
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		if !*noTray {
			openURLInBrowser(fmt.Sprintf("http://127.0.0.1:%d/", port))
			return
		}
		log.Fatalf("listen %s: %v", *addr, err)
	}

	home, _ := os.UserHomeDir()
	dataDir := filepath.Join(home, ".local", "share", "prism-vr")
	thumbDir := filepath.Join(dataDir, "thumbs")
	_ = os.MkdirAll(thumbDir, 0o755)

	ffmpegPath, _ := exec.LookPath("ffmpeg")
	ffprobePath, _ := exec.LookPath("ffprobe")

	srv := &Server{
		dataDir:    dataDir,
		thumbDir:   thumbDir,
		ffmpegPath: ffmpegPath,
		ffprobe:    ffprobePath,
		port:       port,
		meta:       make(map[string]VideoMeta),
		state:      make(map[string]VideoState),
		thumbSem:   make(chan struct{}, 3),
		probeSem:   make(chan struct{}, 4),
		scrubSem:   make(chan struct{}, 2),
		scrubCache: newScrubLRU(128),
	}
	cleanupOldBinary()
	cleanupOrphanLlamaServers(dataDir)
	srv.subs = newSubtitleManager(srv)
	srv.updater = newUpdater(srv)
	srv.loadOrInitConfig(*name)
	srv.loadCaches()
	srv.addLog(fmt.Sprintf("服务已启动 · v%s · 监听 %s · %d 个媒体目录", ServerVersion, *addr, len(srv.snapshotRoots())))
	go srv.prewarmRoots()
	srv.subs.startPregenWatcher()
	srv.updater.startBackgroundLoop()
	startDiscoveryResponder(srv, port)

	httpSrv := &http.Server{Handler: srv.routes()}
	if *noTray {
		log.Printf("PrismVR server listening on %s (ffmpeg=%v, roots=%d)", *addr, ffmpegPath != "", len(srv.snapshotRoots()))
		log.Fatal(httpSrv.Serve(ln))
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("http server exited: %v", err)
		}
	}()
	runPlatformTray(srv, *openUI)
	_ = httpSrv.Close()
}
