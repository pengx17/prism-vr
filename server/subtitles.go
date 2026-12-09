package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type SubCue struct {
	StartMs int64  `json:"s"`
	EndMs   int64  `json:"e"`
	Text    string `json:"t"`
	SubText string `json:"sub,omitempty"`
}

type SubTrackInfo struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	Lang      string `json:"lang"`
	PartIndex int    `json:"partIndex"`
	Scope     string `json:"scope"`
	Complete  bool   `json:"complete"`
	Rev       int64  `json:"rev"`
	CueCount  int    `json:"cueCount"`
}

type SubCacheMeta struct {
	Fingerprint string `json:"fingerprint"`
	PartName    string `json:"partName"`
	SourceLang  string `json:"sourceLang"`
	TargetLang  string `json:"targetLang"`
	Model       string `json:"model"`
	Rev         int64  `json:"rev"`
	Complete    bool   `json:"complete"`
	CoveredMs   int64  `json:"coveredMs"`
	UpdatedAt   int64  `json:"updatedAt"`
}

type SubJobState struct {
	Running    bool   `json:"running"`
	Root       string `json:"root,omitempty"`
	Path       string `json:"path,omitempty"`
	PartIndex  int    `json:"partIndex"`
	PartName   string `json:"partName,omitempty"`
	Phase      string `json:"phase,omitempty"`
	Message    string `json:"message,omitempty"`
	Progress   int    `json:"progress"`
	ChunkDone  int    `json:"chunkDone"`
	ChunkTotal int    `json:"chunkTotal"`
	Error      string `json:"error,omitempty"`
	StartedAt  int64  `json:"startedAt,omitempty"`
}

type DownloadAsset struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Name     string `json:"name"`
	SizeHint string `json:"sizeHint"`
	License  string `json:"license"`
	URL      string `json:"url"`
	DestRel  string `json:"destRel"`
	IsZip    bool   `json:"isZip"`
	CheckRel string `json:"checkRel"`
}

type DownloadState struct {
	Running  bool   `json:"running"`
	AssetID  string `json:"assetId,omitempty"`
	Name     string `json:"name,omitempty"`
	Progress int    `json:"progress"`
	DoneMB   int64  `json:"doneMb"`
	TotalMB  int64  `json:"totalMb"`
	Error    string `json:"error,omitempty"`
}

type SubtitleConfigPublic struct {
	ASREngine        string `json:"asrEngine"`
	WhisperBin       string `json:"whisperBin"`
	WhisperModel     string `json:"whisperModel"`
	VADModel         string `json:"vadModel"`
	SourceLang       string `json:"sourceLang"`
	ASRApiURL        string `json:"asrApiUrl"`
	HasASRApiKey     bool   `json:"hasAsrApiKey"`
	ASRApiModel      string `json:"asrApiModel"`
	TranslateEnabled bool   `json:"translateEnabled"`
	TranslateMode    string `json:"translateMode"`
	LlamaBin         string `json:"llamaBin"`
	LlamaModel       string `json:"llamaModel"`
	TranslateURL     string `json:"translateUrl"`
	HasTranslateKey   bool   `json:"hasTranslateKey"`
	TranslateModel    string `json:"translateModel"`
	TargetLang        string `json:"targetLang"`
	AutoPregen        bool   `json:"autoPregen"`
	PauseOnFullscreen bool   `json:"pauseOnFullscreen"`
}

type SubPregenState struct {
	Running     bool   `json:"running"`
	Paused      bool   `json:"paused"`
	PauseReason string `json:"pauseReason,omitempty"`
	AutoEnabled bool   `json:"autoEnabled"`
	RootFilter  string `json:"rootFilter,omitempty"`
	TotalParts  int    `json:"totalParts"`
	CachedParts int    `json:"cachedParts"`
	QueuedCount int    `json:"queuedCount"`
	DoneCount   int    `json:"doneCount"`
	FailedCount int    `json:"failedCount"`
	CurrentFile string `json:"currentFile,omitempty"`
	CurrentRoot string `json:"currentRoot,omitempty"`
	CurrentPct  int    `json:"currentPct"`
	Message     string `json:"message,omitempty"`
}

type pregenItem struct {
	RootID   string
	RelPath  string
	FullPath string
	BaseName string
}

type SubtitleAssetStatus struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Name      string `json:"name"`
	SizeHint  string `json:"sizeHint"`
	License   string `json:"license"`
	Installed bool   `json:"installed"`
}

type SubtitleEngineStatus struct {
	WhisperReady    bool                  `json:"whisperReady"`
	WhisperBinPath  string                `json:"whisperBinPath"`
	ModelReady      bool                  `json:"modelReady"`
	ModelPath       string                `json:"modelPath"`
	VADReady        bool                  `json:"vadReady"`
	LlamaReady      bool                  `json:"llamaReady"`
	LlamaModelReady bool                  `json:"llamaModelReady"`
	Config          SubtitleConfigPublic  `json:"config"`
	Job             SubJobState           `json:"job"`
	Pregen          SubPregenState        `json:"pregen"`
	Download        DownloadState         `json:"download"`
	Assets          []SubtitleAssetStatus `json:"assets"`
}

type SubtitleManager struct {
	srv      *Server
	subsDir  string
	engDir   string
	modelDir string

	jobMu     sync.Mutex
	job       SubJobState
	jobSeq    uint64
	jobCancel context.CancelFunc

	dlMu     sync.Mutex
	dl       DownloadState
	dlCancel context.CancelFunc

	pregenMu          sync.Mutex
	pregen            SubPregenState
	pregenQueue       []pregenItem
	pregenCancel      context.CancelFunc
	pregenItemCancel  context.CancelFunc
	pregenWake        chan struct{}
	pregenFailed      map[string]time.Time
	pregenStatsAt     time.Time
	pregenTotalParts  int
	pregenCachedParts int
	pregenRunner      func(ctx context.Context, fullPath string, cfg SubtitleConfig, sharedLlama **ephemeralLlama, onProgress func(int, string, string)) (int, error)
}

var curatedAssets = []DownloadAsset{
	{
		ID:       "whisper_cuda",
		Category: "asr_engine",
		Name:     "whisper.cpp CUDA 12.4 (NVIDIA GPU)",
		SizeHint: "701 MB",
		License:  "MIT",
		URL:      "https://github.com/ggml-org/whisper.cpp/releases/download/b5907/whisper-bin-win-cuda-12.4.0-x64.zip",
		DestRel:  "engines/whisper-cpp",
		IsZip:    true,
		CheckRel: "engines/whisper-cpp/whisper-cli.exe",
	},
	{
		ID:       "whisper_cpu",
		Category: "asr_engine",
		Name:     "whisper.cpp CPU x64",
		SizeHint: "9 MB",
		License:  "MIT",
		URL:      "https://github.com/ggml-org/whisper.cpp/releases/download/b5907/whisper-bin-x64.zip",
		DestRel:  "engines/whisper-cpp",
		IsZip:    true,
		CheckRel: "engines/whisper-cpp/whisper-cli.exe",
	},
	{
		ID:       "silero_vad",
		Category: "vad",
		Name:     "Silero VAD v6.2.0",
		SizeHint: "0.9 MB",
		License:  "MIT",
		URL:      "https://huggingface.co/ggml-org/whisper-vad/resolve/main/ggml-silero-v6.2.0.bin",
		DestRel:  "models/ggml-silero-v6.2.0.bin",
		IsZip:    false,
		CheckRel: "models/ggml-silero-v6.2.0.bin",
	},
	{
		ID:       "model_large_v3_q5",
		Category: "asr_model",
		Name:     "Whisper Large-v3 Q5_0 (Recommended)",
		SizeHint: "1.03 GB",
		License:  "MIT",
		URL:      "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-q5_0.bin",
		DestRel:  "models/ggml-large-v3-q5_0.bin",
		IsZip:    false,
		CheckRel: "models/ggml-large-v3-q5_0.bin",
	},
	{
		ID:       "model_turbo_q5",
		Category: "asr_model",
		Name:     "Whisper Large-v3-Turbo Q5_0 (Fast)",
		SizeHint: "547 MB",
		License:  "MIT",
		URL:      "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin",
		DestRel:  "models/ggml-large-v3-turbo-q5_0.bin",
		IsZip:    false,
		CheckRel: "models/ggml-large-v3-turbo-q5_0.bin",
	},
	{
		ID:       "model_kotoba_v2_q5",
		Category: "asr_model",
		Name:     "Kotoba Whisper v2.0 Q5_0 (JA)",
		SizeHint: "513 MB",
		License:  "MIT",
		URL:      "https://huggingface.co/kotoba-tech/kotoba-whisper-v2.0-ggml/resolve/main/ggml-kotoba-whisper-v2.0-q5_0.bin",
		DestRel:  "models/ggml-kotoba-whisper-v2.0-q5_0.bin",
		IsZip:    false,
		CheckRel: "models/ggml-kotoba-whisper-v2.0-q5_0.bin",
	},
	{
		ID:       "llama_vulkan",
		Category: "llm_engine",
		Name:     "llama.cpp Vulkan (NVIDIA/AMD/Intel)",
		SizeHint: "37 MB",
		License:  "MIT",
		URL:      "https://github.com/ggml-org/llama.cpp/releases/download/b13017/llama-b13017-bin-win-vulkan-x64.zip",
		DestRel:  "engines/llama-cpp",
		IsZip:    true,
		CheckRel: "engines/llama-cpp/llama-server.exe",
	},
	{
		ID:       "model_qwen3_8b",
		Category: "llm_model",
		Name:     "Qwen3-8B Q4_K_M (Local Translation)",
		SizeHint: "4.8 GB",
		License:  "Apache-2.0",
		URL:      "https://huggingface.co/Qwen/Qwen3-8B-GGUF/resolve/main/Qwen3-8B-Q4_K_M.gguf",
		DestRel:  "models/Qwen3-8B-Q4_K_M.gguf",
		IsZip:    false,
		CheckRel: "models/Qwen3-8B-Q4_K_M.gguf",
	},
}

func newSubtitleManager(srv *Server) *SubtitleManager {
	sm := &SubtitleManager{
		srv:          srv,
		subsDir:      filepath.Join(srv.dataDir, "subs"),
		engDir:       filepath.Join(srv.dataDir, "engines"),
		modelDir:     filepath.Join(srv.dataDir, "models"),
		pregenWake:   make(chan struct{}, 1),
		pregenFailed: make(map[string]time.Time),
	}
	_ = os.MkdirAll(sm.subsDir, 0o755)
	_ = os.MkdirAll(sm.engDir, 0o755)
	_ = os.MkdirAll(sm.modelDir, 0o755)
	return sm
}

func (sm *SubtitleManager) resolveWhisperBin(cfg SubtitleConfig) string {
	if cfg.WhisperBin != "" {
		if _, err := os.Stat(cfg.WhisperBin); err == nil {
			return cfg.WhisperBin
		}
	}
	exe := "whisper-cli"
	if runtime.GOOS == "windows" {
		exe = "whisper-cli.exe"
	}
	local := filepath.Join(sm.engDir, "whisper-cpp", exe)
	if _, err := os.Stat(local); err == nil {
		return local
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return ""
}

func (sm *SubtitleManager) resolveLlamaBin(cfg SubtitleConfig) string {
	if cfg.LlamaBin != "" {
		if _, err := os.Stat(cfg.LlamaBin); err == nil {
			return cfg.LlamaBin
		}
	}
	exe := "llama-server"
	if runtime.GOOS == "windows" {
		exe = "llama-server.exe"
	}
	local := filepath.Join(sm.engDir, "llama-cpp", exe)
	if _, err := os.Stat(local); err == nil {
		return local
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return ""
}

func (sm *SubtitleManager) resolveModelPath(val string) string {
	val = strings.TrimSpace(val)
	if val == "" {
		return ""
	}
	if filepath.IsAbs(val) {
		if _, err := os.Stat(val); err == nil {
			return val
		}
		return ""
	}
	p := filepath.Join(sm.modelDir, val)
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return ""
}

func (sm *SubtitleManager) buildStatus() SubtitleEngineStatus {
	cfg := sm.srv.getSubtitleConfig()
	wBin := sm.resolveWhisperBin(cfg)
	mPath := sm.resolveModelPath(cfg.WhisperModel)
	vadPath := sm.resolveModelPath(cfg.VADModel)
	lBin := sm.resolveLlamaBin(cfg)
	lModel := sm.resolveModelPath(cfg.LlamaModel)

	sm.jobMu.Lock()
	jobCopy := sm.job
	sm.jobMu.Unlock()

	sm.dlMu.Lock()
	dlCopy := sm.dl
	sm.dlMu.Unlock()

	assets := make([]SubtitleAssetStatus, len(curatedAssets))
	for i, a := range curatedAssets {
		_, err := os.Stat(filepath.Join(sm.srv.dataDir, filepath.FromSlash(a.CheckRel)))
		assets[i] = SubtitleAssetStatus{
			ID:        a.ID,
			Category:  a.Category,
			Name:      a.Name,
			SizeHint:  a.SizeHint,
			License:   a.License,
			Installed: err == nil,
		}
	}

	return SubtitleEngineStatus{
		WhisperReady:    wBin != "",
		WhisperBinPath:  wBin,
		ModelReady:      mPath != "",
		ModelPath:       mPath,
		VADReady:        vadPath != "",
		LlamaReady:      lBin != "",
		LlamaModelReady: lModel != "",
		Config: SubtitleConfigPublic{
			ASREngine:        cfg.ASREngine,
			WhisperBin:       cfg.WhisperBin,
			WhisperModel:     cfg.WhisperModel,
			VADModel:         cfg.VADModel,
			SourceLang:       cfg.SourceLang,
			ASRApiURL:        cfg.ASRApiURL,
			HasASRApiKey:     cfg.ASRApiKey != "",
			ASRApiModel:      cfg.ASRApiModel,
			TranslateEnabled: cfg.TranslateEnabled,
			TranslateMode:    cfg.TranslateMode,
			LlamaBin:         cfg.LlamaBin,
			LlamaModel:       cfg.LlamaModel,
			TranslateURL:     cfg.TranslateURL,
			HasTranslateKey:   cfg.TranslateKey != "",
			TranslateModel:    cfg.TranslateModel,
			TargetLang:        cfg.TargetLang,
			AutoPregen:        cfg.autoPregenEnabled(),
			PauseOnFullscreen: cfg.pauseOnFullscreenEnabled(),
		},
		Job:      jobCopy,
		Pregen:   sm.snapshotPregenStatus(),
		Download: dlCopy,
		Assets:   assets,
	}
}

func computeFileFingerprint(fullPath string) (string, error) {
	f, err := os.Open(fullPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := fi.Size()
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|", size)
	const sampleSize = 65536
	buf := make([]byte, sampleSize)
	n, _ := io.ReadFull(f, buf)
	_, _ = h.Write(buf[:n])
	if size > sampleSize {
		off := size - sampleSize
		if off < 0 {
			off = 0
		}
		if _, err := f.Seek(off, io.SeekStart); err == nil {
			n2, _ := io.ReadFull(f, buf)
			_, _ = h.Write(buf[:n2])
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:20], nil
}

func (sm *SubtitleManager) cacheDirForFile(fullPath string) (string, string, error) {
	fp, err := computeFileFingerprint(fullPath)
	if err != nil {
		return "", "", err
	}
	return fp, filepath.Join(sm.subsDir, fp), nil
}

var (
	reSubExt      = map[string]bool{".srt": true, ".vtt": true, ".ass": true, ".ssa": true}
	reAssTag      = regexp.MustCompile(`\{[^}]*\}`)
	reHtmlTag     = regexp.MustCompile(`<[^>]+>`)
	reTimeSRT     = regexp.MustCompile(`(\d{1,2}:)?(\d{1,2}):(\d{2})[,.](\d{1,3})\s*-->\s*(\d{1,2}:)?(\d{1,2}):(\d{2})[,.](\d{1,3})`)
	reMultiSpace  = regexp.MustCompile(`\s+`)
	reNumberedTr = regexp.MustCompile(`^\s*(?:\[(\d+)\]|(\d+)[\.\)\]:：])\s*(.+)$`)
	reThinkTag   = regexp.MustCompile(`(?s)<think>.*?</think>`)
)

func isRepeatedLoop(s string) bool {
	r := []rune(s)
	n := len(r)
	if n < 5 {
		return false
	}
	for unit := 1; unit <= 6 && unit*5 <= n; unit++ {
		if n%unit != 0 {
			continue
		}
		match := true
		for i := unit; i < n; i++ {
			if r[i] != r[i%unit] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func parseTimePartMs(hStr, mStr, sStr, msStr string) int64 {
	var h int64
	if hStr != "" {
		h, _ = strconv.ParseInt(strings.TrimSuffix(hStr, ":"), 10, 64)
	}
	m, _ := strconv.ParseInt(mStr, 10, 64)
	sec, _ := strconv.ParseInt(sStr, 10, 64)
	for len(msStr) < 3 {
		msStr += "0"
	}
	if len(msStr) > 3 {
		msStr = msStr[:3]
	}
	ms, _ := strconv.ParseInt(msStr, 10, 64)
	return ((h*60+m)*60+sec)*1000 + ms
}

func parseAssTimeMs(raw string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 3 {
		return 0, false
	}
	h, err1 := strconv.ParseInt(parts[0], 10, 64)
	m, err2 := strconv.ParseInt(parts[1], 10, 64)
	secParts := strings.Split(parts[2], ".")
	if err1 != nil || err2 != nil || len(secParts) == 0 {
		return 0, false
	}
	sec, err3 := strconv.ParseInt(secParts[0], 10, 64)
	if err3 != nil {
		return 0, false
	}
	var cs int64
	if len(secParts) > 1 {
		frac := secParts[1]
		for len(frac) < 3 {
			frac += "0"
		}
		cs, _ = strconv.ParseInt(frac[:3], 10, 64)
	}
	return ((h*60+m)*60+sec)*1000 + cs, true
}

func parseSRTOrVTT(content string) []SubCue {
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	lines := strings.Split(content, "\n")

	var out []SubCue
	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		m := reTimeSRT.FindStringSubmatch(line)
		if m == nil {
			i++
			continue
		}
		startMs := parseTimePartMs(m[1], m[2], m[3], m[4])
		endMs := parseTimePartMs(m[5], m[6], m[7], m[8])
		i++
		var textLines []string
		for i < len(lines) {
			tl := strings.TrimSpace(lines[i])
			if tl == "" {
				break
			}
			clean := strings.TrimSpace(reHtmlTag.ReplaceAllString(tl, ""))
			if clean != "" {
				textLines = append(textLines, clean)
			}
			i++
		}
		if len(textLines) > 0 && endMs > startMs {
			out = append(out, SubCue{
				StartMs: startMs,
				EndMs:   endMs,
				Text:    strings.Join(textLines, "\n"),
			})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].StartMs != out[b].StartMs {
			return out[a].StartMs < out[b].StartMs
		}
		return out[a].EndMs < out[b].EndMs
	})
	return out
}

func parseASS(content string) []SubCue {
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	scanner := bufio.NewScanner(strings.NewReader(content))
	inEvents := false
	startIdx, endIdx, textIdx, fieldCount := 1, 2, 9, 10
	var out []SubCue

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inEvents = strings.EqualFold(line, "[Events]")
			continue
		}
		if !inEvents {
			continue
		}
		if strings.HasPrefix(line, "Format:") {
			rawCols := strings.Split(strings.TrimPrefix(line, "Format:"), ",")
			fieldCount = len(rawCols)
			for idx, c := range rawCols {
				switch strings.ToLower(strings.TrimSpace(c)) {
				case "start":
					startIdx = idx
				case "end":
					endIdx = idx
				case "text":
					textIdx = idx
				}
			}
			continue
		}
		if !strings.HasPrefix(line, "Dialogue:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "Dialogue:"))
		cols := strings.SplitN(payload, ",", fieldCount)
		if len(cols) <= textIdx || len(cols) <= startIdx || len(cols) <= endIdx {
			continue
		}
		sMs, ok1 := parseAssTimeMs(cols[startIdx])
		eMs, ok2 := parseAssTimeMs(cols[endIdx])
		if !ok1 || !ok2 || eMs <= sMs {
			continue
		}
		txt := reAssTag.ReplaceAllString(cols[textIdx], "")
		txt = strings.NewReplacer(`\N`, "\n", `\n`, "\n", `\h`, " ").Replace(txt)
		txt = strings.TrimSpace(txt)
		if txt != "" {
			out = append(out, SubCue{StartMs: sMs, EndMs: eMs, Text: txt})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].StartMs != out[b].StartMs {
			return out[a].StartMs < out[b].StartMs
		}
		return out[a].EndMs < out[b].EndMs
	})
	return out
}

func parseSubtitleFile(path string) ([]SubCue, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".ass" || ext == ".ssa" {
		return parseASS(string(b)), nil
	}
	return parseSRTOrVTT(string(b)), nil
}

func formatSRTTime(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	h := ms / 3600000
	ms %= 3600000
	m := ms / 60000
	ms %= 60000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

func formatSRT(cues []SubCue) string {
	var b strings.Builder
	for i, c := range cues {
		if strings.TrimSpace(c.Text) == "" {
			continue
		}
		fmt.Fprintf(&b, "%d\n%s --> %s\n", i+1, formatSRTTime(c.StartMs), formatSRTTime(c.EndMs))
		b.WriteString(strings.TrimSpace(c.Text))
		if strings.TrimSpace(c.SubText) != "" {
			b.WriteByte('\n')
			b.WriteString(strings.TrimSpace(c.SubText))
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

func writeFileAtomic(dst string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		return os.Rename(tmp, dst)
	}
	return nil
}

func inferSubtitleLangLabel(stem, filename string) (string, string) {
	ext := filepath.Ext(filename)
	base := strings.TrimSuffix(filename, ext)
	suffix := strings.TrimPrefix(base, stem)
	suffix = strings.TrimLeft(suffix, "._- ")
	low := strings.ToLower(suffix)
	switch {
	case low == "":
		return "und", "外挂字幕 (" + strings.TrimPrefix(strings.ToUpper(ext), ".") + ")"
	case strings.Contains(low, "zh") || strings.Contains(low, "chs") || strings.Contains(low, "cht") || strings.Contains(low, "cn") || strings.Contains(low, "sc") || strings.Contains(low, "tc"):
		return "zh", "外挂 中文 (" + suffix + ")"
	case strings.Contains(low, "ja") || strings.Contains(low, "jp"):
		return "ja", "外挂 日语 (" + suffix + ")"
	case strings.Contains(low, "en"):
		return "en", "外挂 English (" + suffix + ")"
	default:
		return low, "外挂 (" + suffix + ")"
	}
}

func (sm *SubtitleManager) listTracksForPart(fullPath string, partIndex int) []SubTrackInfo {
	var tracks []SubTrackInfo
	dir := filepath.Dir(fullPath)
	videoBase := filepath.Base(fullPath)
	stem := strings.TrimSuffix(videoBase, filepath.Ext(videoBase))
	lowerStem := strings.ToLower(stem)

	if entries, err := os.ReadDir(dir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			name := ent.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if !reSubExt[ext] {
				continue
			}
			noExt := strings.TrimSuffix(name, filepath.Ext(name))
			lowNoExt := strings.ToLower(noExt)
			if lowNoExt == lowerStem || strings.HasPrefix(lowNoExt, lowerStem+".") || strings.HasPrefix(lowNoExt, lowerStem+"_") || strings.HasPrefix(lowNoExt, lowerStem+"-") {
				lang, label := inferSubtitleLangLabel(stem, name)
				var rev int64
				if fi, err := ent.Info(); err == nil {
					rev = fi.ModTime().Unix()
				}
				tracks = append(tracks, SubTrackInfo{
					ID:        "ext:" + name,
					Label:     label,
					Kind:      "external",
					Lang:      lang,
					PartIndex: partIndex,
					Scope:     "part",
					Complete:  true,
					Rev:       rev,
				})
			}
		}
	}

	_, cacheDir, err := sm.cacheDirForFile(fullPath)
	if err != nil {
		return tracks
	}
	var meta SubCacheMeta
	if b, err := os.ReadFile(filepath.Join(cacheDir, "meta.json")); err == nil {
		_ = json.Unmarshal(b, &meta)
	}

	if b, err := os.ReadFile(filepath.Join(cacheDir, "cues.bi."+meta.TargetLang+".json")); err == nil && meta.TargetLang != "" {
		var cues []SubCue
		if json.Unmarshal(b, &cues) == nil && len(cues) > 0 {
			tracks = append(tracks, SubTrackInfo{
				ID:        "ai:bi:" + meta.TargetLang,
				Label:     fmt.Sprintf("AI 双语 (%s)", meta.TargetLang),
				Kind:      "ai_bi",
				Lang:      meta.TargetLang,
				PartIndex: partIndex,
				Scope:     "part",
				Complete:  meta.Complete,
				Rev:       meta.Rev,
				CueCount:  len(cues),
			})
		}
	}
	if b, err := os.ReadFile(filepath.Join(cacheDir, "cues.tr."+meta.TargetLang+".json")); err == nil && meta.TargetLang != "" {
		var cues []SubCue
		if json.Unmarshal(b, &cues) == nil && len(cues) > 0 {
			tracks = append(tracks, SubTrackInfo{
				ID:        "ai:tr:" + meta.TargetLang,
				Label:     fmt.Sprintf("AI 译文 (%s)", meta.TargetLang),
				Kind:      "ai_tr",
				Lang:      meta.TargetLang,
				PartIndex: partIndex,
				Scope:     "part",
				Complete:  meta.Complete,
				Rev:       meta.Rev,
				CueCount:  len(cues),
			})
		}
	}
	if b, err := os.ReadFile(filepath.Join(cacheDir, "cues.orig.json")); err == nil {
		var cues []SubCue
		if json.Unmarshal(b, &cues) == nil && len(cues) > 0 {
			src := meta.SourceLang
			if src == "" {
				src = "auto"
			}
			tracks = append(tracks, SubTrackInfo{
				ID:        "ai:orig",
				Label:     fmt.Sprintf("AI 原文 (%s)", src),
				Kind:      "ai_orig",
				Lang:      src,
				PartIndex: partIndex,
				Scope:     "part",
				Complete:  meta.Complete,
				Rev:       meta.Rev,
				CueCount:  len(cues),
			})
		}
	}
	return tracks
}

func (sm *SubtitleManager) loadCuesForPart(fullPath, trackID string) ([]SubCue, int64, bool, error) {
	if strings.HasPrefix(trackID, "ext:") {
		fileName := filepath.Base(strings.TrimPrefix(trackID, "ext:"))
		subPath := filepath.Join(filepath.Dir(fullPath), fileName)
		cues, err := parseSubtitleFile(subPath)
		if err != nil {
			return nil, 0, true, err
		}
		var rev int64
		if fi, err := os.Stat(subPath); err == nil {
			rev = fi.ModTime().Unix()
		}
		return cues, rev, true, nil
	}

	_, cacheDir, err := sm.cacheDirForFile(fullPath)
	if err != nil {
		return nil, 0, false, err
	}
	var meta SubCacheMeta
	if b, err := os.ReadFile(filepath.Join(cacheDir, "meta.json")); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	var targetFile string
	switch {
	case trackID == "ai:orig":
		targetFile = filepath.Join(cacheDir, "cues.orig.json")
	case strings.HasPrefix(trackID, "ai:tr:"):
		lang := filepath.Base(strings.TrimPrefix(trackID, "ai:tr:"))
		targetFile = filepath.Join(cacheDir, "cues.tr."+lang+".json")
	case strings.HasPrefix(trackID, "ai:bi:"):
		lang := filepath.Base(strings.TrimPrefix(trackID, "ai:bi:"))
		targetFile = filepath.Join(cacheDir, "cues.bi."+lang+".json")
	default:
		return nil, 0, false, fmt.Errorf("unknown track id")
	}
	b, err := os.ReadFile(targetFile)
	if err != nil {
		return nil, 0, false, err
	}
	var cues []SubCue
	if err := json.Unmarshal(b, &cues); err != nil {
		return nil, 0, false, err
	}
	return cues, meta.Rev, meta.Complete, nil
}

type whisperJSONFile struct {
	Transcription []struct {
		Offsets struct {
			From int64 `json:"from"`
			To   int64 `json:"to"`
		} `json:"offsets"`
		Text   string `json:"text"`
		Tokens []struct {
			Text string  `json:"text"`
			P    float64 `json:"p"`
		} `json:"tokens"`
	} `json:"transcription"`
}

var hallucinationBlacklist = []string{
	"ご視聴ありがとうございました",
	"ご視聴ありがとうございます",
	"チャンネル登録",
	"高評価よろしく",
	"字幕作成",
	"字幕は自動生成",
	"おやすみなさい",
	"thank you for watching",
	"thanks for watching",
	"please subscribe",
	"subtitles by",
	"amara.org",
	"mbc 뉴스",
}

func isHallucinationText(txt string) bool {
	clean := strings.TrimSpace(txt)
	if clean == "" {
		return true
	}
	low := strings.ToLower(clean)
	for _, bad := range hallucinationBlacklist {
		if strings.Contains(low, bad) {
			return true
		}
	}
	stripped := strings.Trim(clean, "。、.,!?！？…ー〜~♪♫[]()（）「」 ")
	if stripped == "" {
		return true
	}
	if isRepeatedLoop(stripped) {
		return true
	}
	return false
}

func cleanAndDedupeCues(raw []SubCue) []SubCue {
	if len(raw) == 0 {
		return nil
	}
	sort.Slice(raw, func(i, j int) bool {
		if raw[i].StartMs != raw[j].StartMs {
			return raw[i].StartMs < raw[j].StartMs
		}
		return raw[i].EndMs < raw[j].EndMs
	})
	out := make([]SubCue, 0, len(raw))
	repeatCount := 0
	for _, c := range raw {
		txt := strings.TrimSpace(reMultiSpace.ReplaceAllString(c.Text, " "))
		if isHallucinationText(txt) {
			continue
		}
		if c.EndMs <= c.StartMs {
			c.EndMs = c.StartMs + 1200
		}
		if c.EndMs-c.StartMs > 10000 {
			c.EndMs = c.StartMs + 10000
		}
		if len(out) > 0 {
			prev := &out[len(out)-1]
			if c.StartMs < prev.EndMs-200 && strings.EqualFold(prev.Text, txt) {
				continue
			}
			if strings.EqualFold(prev.Text, txt) && c.StartMs-prev.EndMs < 2500 {
				repeatCount++
				if repeatCount >= 2 {
					continue
				}
			} else {
				repeatCount = 0
			}
			if c.StartMs < prev.EndMs {
				prev.EndMs = c.StartMs
			}
		}
		c.Text = txt
		out = append(out, c)
	}
	return out
}

func (sm *SubtitleManager) setJobStateForSeq(seq uint64, fn func(*SubJobState)) {
	sm.jobMu.Lock()
	if sm.jobSeq == seq {
		fn(&sm.job)
	}
	sm.jobMu.Unlock()
}

func (sm *SubtitleManager) startGenerateJob(rootID, relPath string, partIndex int, startAtMs int64, langOverride string, translateOverride *bool) (SubJobState, error) {
	fullPath, cleanRel, err := sm.srv.resolvePath(rootID, relPath)
	if err != nil {
		return SubJobState{}, err
	}
	if fi, err := os.Stat(fullPath); err != nil || fi.IsDir() {
		return SubJobState{}, fmt.Errorf("视频文件不存在")
	}

	cfg := sm.srv.getSubtitleConfig()
	if langOverride != "" {
		cfg.SourceLang = langOverride
	}
	if translateOverride != nil {
		cfg.TranslateEnabled = *translateOverride
	}

	if sm.srv.ffmpegPath == "" {
		return SubJobState{}, fmt.Errorf("未检测到 ffmpeg，无法提取音频")
	}
	if cfg.ASREngine == "whisper_cpp" {
		if sm.resolveWhisperBin(cfg) == "" {
			return SubJobState{}, fmt.Errorf("未安装 whisper.cpp 引擎，请先在 PC 管理页一键下载")
		}
		if sm.resolveModelPath(cfg.WhisperModel) == "" {
			return SubJobState{}, fmt.Errorf("未下载语音识别模型 (%s)，请先在 PC 管理页下载", cfg.WhisperModel)
		}
	} else if cfg.ASRApiURL == "" {
		return SubJobState{}, fmt.Errorf("未配置云端 ASR 接口地址")
	}

	sm.jobMu.Lock()
	if sm.job.Running && sm.jobCancel != nil {
		sm.jobCancel()
	}
	sm.jobSeq++
	seq := sm.jobSeq
	ctx, cancel := context.WithCancel(context.Background())
	sm.jobCancel = cancel
	sm.job = SubJobState{
		Running:   true,
		Root:      rootID,
		Path:      cleanRel,
		PartIndex: partIndex,
		PartName:  filepath.Base(fullPath),
		Phase:     "preparing",
		Message:   "正在准备音频...",
		Progress:  2,
		StartedAt: time.Now().Unix(),
	}
	snapshot := sm.job
	sm.jobMu.Unlock()

	sm.preemptPregenForForeground()
	sm.srv.addLog(fmt.Sprintf("开始 AI 字幕生成：%s (%s)", filepath.Base(fullPath), cfg.SourceLang))
	go sm.runGenerateJob(seq, ctx, fullPath, cfg, startAtMs)
	return snapshot, nil
}

func (sm *SubtitleManager) cancelJob() {
	sm.jobMu.Lock()
	sm.jobSeq++
	if sm.jobCancel != nil {
		sm.jobCancel()
		sm.jobCancel = nil
	}
	sm.job.Running = false
	sm.job.Phase = "cancelled"
	sm.job.Message = "已取消"
	sm.jobMu.Unlock()
	sm.wakePregen()
}

type audioChunk struct {
	Index   int
	StartMs int64
	DurMs   int64
}

func buildPriorityChunks(totalMs, startAtMs int64) []audioChunk {
	if totalMs <= 0 || totalMs <= 360_000 {
		return []audioChunk{{Index: 0, StartMs: 0, DurMs: totalMs}}
	}
	const chunkMs int64 = 240_000
	const overlapMs int64 = 2_000
	var all []audioChunk
	idx := 0
	for s := int64(0); s < totalMs; s += chunkMs {
		d := chunkMs + overlapMs
		if s+d > totalMs {
			d = totalMs - s
		}
		if d < 1000 && len(all) > 0 {
			break
		}
		all = append(all, audioChunk{Index: idx, StartMs: s, DurMs: d})
		idx++
	}
	if len(all) <= 1 || startAtMs <= 0 {
		return all
	}
	pivot := int(startAtMs / chunkMs)
	if pivot < 0 || pivot >= len(all) {
		pivot = 0
	}
	ordered := make([]audioChunk, 0, len(all))
	ordered = append(ordered, all[pivot:]...)
	ordered = append(ordered, all[:pivot]...)
	return ordered
}

func (sm *SubtitleManager) runGenerateJob(seq uint64, ctx context.Context, fullPath string, cfg SubtitleConfig, startAtMs int64) {
	defer func() {
		sm.invalidatePregenStats()
		sm.wakePregen()
	}()
	var localLlama *ephemeralLlama
	defer func() {
		if localLlama != nil {
			localLlama.Close()
		}
	}()

	onProgress := func(pct int, phase, msg string) {
		sm.setJobStateForSeq(seq, func(j *SubJobState) {
			if phase != "" {
				j.Phase = phase
			}
			if pct >= 0 {
				j.Progress = pct
			}
			if msg != "" {
				j.Message = msg
			}
		})
	}
	onChunk := func(done, total int) {
		sm.setJobStateForSeq(seq, func(j *SubJobState) {
			j.ChunkDone = done
			j.ChunkTotal = total
		})
	}

	cueCount, err := sm.runGenerateCore(ctx, fullPath, cfg, startAtMs, &localLlama, onProgress, onChunk)
	if err != nil {
		if ctx.Err() != nil {
			sm.setJobStateForSeq(seq, func(j *SubJobState) {
				j.Running = false
				j.Phase = "cancelled"
				j.Message = "任务已取消"
			})
			return
		}
		sm.srv.addLog("AI 字幕失败：" + err.Error())
		sm.setJobStateForSeq(seq, func(j *SubJobState) {
			j.Running = false
			j.Phase = "error"
			j.Error = err.Error()
			j.Message = "生成失败"
		})
		return
	}

	sm.srv.addLog(fmt.Sprintf("AI 字幕生成完成：%s（%d 句）", filepath.Base(fullPath), cueCount))
	sm.setJobStateForSeq(seq, func(j *SubJobState) {
		j.Running = false
		j.Phase = "done"
		j.Progress = 100
		j.Message = fmt.Sprintf("完成，共 %d 条字幕", cueCount)
		j.Error = ""
	})
}

func (sm *SubtitleManager) runGenerateCore(
	ctx context.Context,
	fullPath string,
	cfg SubtitleConfig,
	startAtMs int64,
	sharedLlama **ephemeralLlama,
	onProgress func(pct int, phase, msg string),
	onChunk func(done, total int),
) (int, error) {
	fp, cacheDir, err := sm.cacheDirForFile(fullPath)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return 0, err
	}

	tmpDir, err := os.MkdirTemp("", "prismvr-sub-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmpDir)

	var totalMs int64
	if fi, err := os.Stat(fullPath); err == nil {
		vm, ok := sm.srv.probeMetaSync("sub|"+fp, fullPath, fi)
		if ok && vm.DurationSec > 1 {
			totalMs = int64(vm.DurationSec * 1000)
		}
	}

	chunks := buildPriorityChunks(totalMs, startAtMs)
	if onChunk != nil {
		onChunk(0, len(chunks))
	}

	canTranslate := cfg.TranslateEnabled && ((cfg.TranslateMode == "openai_http" && cfg.TranslateURL != "") ||
		(cfg.TranslateMode == "local_llama" && sm.resolveLlamaBin(cfg) != "" && sm.resolveModelPath(cfg.LlamaModel) != ""))

	var ownLlama *ephemeralLlama
	llamaPtr := sharedLlama
	if llamaPtr == nil {
		llamaPtr = &ownLlama
		defer func() {
			if ownLlama != nil {
				ownLlama.Close()
			}
		}()
	}

	var allOrig []SubCue
	var allTr []SubCue
	var allBi []SubCue
	var rev int64 = time.Now().Unix()

	publishCache := func(complete bool, coveredMs int64) {
		rev++
		origClean := cleanAndDedupeCues(allOrig)
		if b, err := json.Marshal(origClean); err == nil {
			_ = writeFileAtomic(filepath.Join(cacheDir, "cues.orig.json"), b)
		}
		_ = writeFileAtomic(filepath.Join(cacheDir, "asr.orig.srt"), []byte(formatSRT(origClean)))

		if len(allTr) > 0 {
			trSorted := make([]SubCue, len(allTr))
			copy(trSorted, allTr)
			sort.Slice(trSorted, func(i, j int) bool { return trSorted[i].StartMs < trSorted[j].StartMs })
			if b, err := json.Marshal(trSorted); err == nil {
				_ = writeFileAtomic(filepath.Join(cacheDir, "cues.tr."+cfg.TargetLang+".json"), b)
			}
			_ = writeFileAtomic(filepath.Join(cacheDir, "tr."+cfg.TargetLang+".srt"), []byte(formatSRT(trSorted)))
		}
		if len(allBi) > 0 {
			biSorted := make([]SubCue, len(allBi))
			copy(biSorted, allBi)
			sort.Slice(biSorted, func(i, j int) bool { return biSorted[i].StartMs < biSorted[j].StartMs })
			if b, err := json.Marshal(biSorted); err == nil {
				_ = writeFileAtomic(filepath.Join(cacheDir, "cues.bi."+cfg.TargetLang+".json"), b)
			}
			_ = writeFileAtomic(filepath.Join(cacheDir, "bi."+cfg.TargetLang+".srt"), []byte(formatSRT(biSorted)))
		}
		meta := SubCacheMeta{
			Fingerprint: fp,
			PartName:    filepath.Base(fullPath),
			SourceLang:  cfg.SourceLang,
			TargetLang:  cfg.TargetLang,
			Model:       cfg.WhisperModel,
			Rev:         rev,
			Complete:    complete,
			CoveredMs:   coveredMs,
			UpdatedAt:   time.Now().Unix(),
		}
		if b, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = writeFileAtomic(filepath.Join(cacheDir, "meta.json"), b)
		}
	}

	var maxCovered int64
	for ci, ch := range chunks {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		basePct := int(float64(ci) / float64(len(chunks)) * 90.0)
		if onProgress != nil {
			onProgress(basePct+3, "extracting", fmt.Sprintf("提取第 %d/%d 段音频...", ci+1, len(chunks)))
		}

		wavPath := filepath.Join(tmpDir, fmt.Sprintf("chunk_%d.wav", ch.Index))
		if err := sm.extractChunkWAV(ctx, fullPath, wavPath, ch.StartMs, ch.DurMs); err != nil {
			return 0, fmt.Errorf("ffmpeg 提取音频失败: %w", err)
		}

		if onProgress != nil {
			onProgress(basePct+int(45.0/float64(len(chunks))), "transcribing", fmt.Sprintf("AI 语音识别第 %d/%d 段...", ci+1, len(chunks)))
		}

		var chunkCues []SubCue
		if cfg.ASREngine == "openai_http" {
			chunkCues, err = sm.runOpenAIASR(ctx, cfg, wavPath, ch.StartMs)
		} else {
			chunkCues, err = sm.runWhisperCPP(ctx, cfg, wavPath, tmpDir, ch.Index, ch.StartMs)
		}
		_ = os.Remove(wavPath)
		if err != nil {
			return 0, err
		}
		chunkCues = cleanAndDedupeCues(chunkCues)
		allOrig = append(allOrig, chunkCues...)
		if ch.StartMs+ch.DurMs > maxCovered {
			maxCovered = ch.StartMs + ch.DurMs
		}
		publishCache(false, maxCovered)

		if canTranslate && len(chunkCues) > 0 {
			if onProgress != nil {
				onProgress(basePct+int(75.0/float64(len(chunks))), "translating", fmt.Sprintf("AI 翻译第 %d/%d 段 (%d 句)...", ci+1, len(chunks), len(chunkCues)))
			}
			endpointURL := cfg.TranslateURL
			apiKey := cfg.TranslateKey
			modelName := cfg.TranslateModel
			if cfg.TranslateMode == "local_llama" {
				if *llamaPtr == nil {
					if onProgress != nil {
						onProgress(-1, "translating", "正在启动本地 Vulkan 翻译模型...")
					}
					lp, lerr := startEphemeralLlama(ctx, sm.resolveLlamaBin(cfg), sm.resolveModelPath(cfg.LlamaModel))
					if lerr != nil {
						sm.srv.addLog("本地翻译模型启动失败，保留原文轨道：" + lerr.Error())
						canTranslate = false
					} else {
						*llamaPtr = lp
					}
				}
				if *llamaPtr != nil {
					endpointURL = (*llamaPtr).BaseURL
					apiKey = ""
					modelName = "local"
				}
			}
			if canTranslate && endpointURL != "" {
				if onProgress != nil {
					onProgress(basePct+int(75.0/float64(len(chunks))), "translating", fmt.Sprintf("AI 翻译第 %d/%d 段 (0/%d 句)...", ci+1, len(chunks), len(chunkCues)))
				}
				trTexts := sm.translateCuesOpenAI(ctx, endpointURL, apiKey, modelName, cfg.SourceLang, cfg.TargetLang, chunkCues, func(done, total int) {
					if onProgress != nil {
						frac := 0.0
						if total > 0 {
							frac = float64(done) / float64(total)
						}
						pct := basePct + int((70.0+22.0*frac)/float64(len(chunks)))
						onProgress(pct, "translating", fmt.Sprintf("AI 翻译第 %d/%d 段 (%d/%d 句)...", ci+1, len(chunks), done, total))
					}
				})
				changed := 0
				for i, c := range chunkCues {
					tr := strings.TrimSpace(trTexts[i])
					if tr != "" && tr != strings.TrimSpace(c.Text) {
						changed++
					}
				}
				if changed > 0 || len(chunkCues) < 4 {
					for i, c := range chunkCues {
						tr := trTexts[i]
						if strings.TrimSpace(tr) == "" {
							tr = c.Text
						}
						allTr = append(allTr, SubCue{StartMs: c.StartMs, EndMs: c.EndMs, Text: tr})
						allBi = append(allBi, SubCue{StartMs: c.StartMs, EndMs: c.EndMs, Text: tr, SubText: c.Text})
					}
					publishCache(false, maxCovered)
				} else {
					sm.srv.addLog(fmt.Sprintf("警告：第 %d/%d 段翻译未生效（%d 句均未译），跳过写入假译文", ci+1, len(chunks), len(chunkCues)))
				}
			}
		}

		if onChunk != nil {
			onChunk(ci+1, len(chunks))
		}
		if onProgress != nil {
			onProgress(int(float64(ci+1)/float64(len(chunks))*95.0), "", "")
		}
	}

	origClean := cleanAndDedupeCues(allOrig)
	if canTranslate && len(origClean) >= 5 && (len(allTr) == 0 || isLikelyUntranslated(origClean, allTr, cfg.TargetLang)) {
		allTr = nil
		allBi = nil
		publishCache(false, totalMs)
		sm.srv.addLog("翻译未完成：译文与原文高度重合，已保留原文轨并标记未完成")
		return len(origClean), fmt.Errorf("AI 翻译未生效，请检查翻译引擎状态")
	}

	publishCache(true, totalMs)
	return len(origClean), nil
}

func (sm *SubtitleManager) extractChunkWAV(ctx context.Context, videoPath, wavPath string, startMs, durMs int64) error {
	args := []string{"-y", "-v", "error"}
	var prerollMs int64
	if startMs > 0 {
		prerollMs = 10_000
		if prerollMs > startMs {
			prerollMs = startMs
		}
		fastSeekMs := startMs - prerollMs
		if fastSeekMs > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.3f", float64(fastSeekMs)/1000.0))
		}
	}
	args = append(args, "-i", videoPath)
	if prerollMs > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", float64(prerollMs)/1000.0))
	}
	if durMs > 0 {
		args = append(args, "-t", fmt.Sprintf("%.3f", float64(durMs)/1000.0))
	}
	args = append(args,
		"-vn", "-ac", "1", "-ar", "16000",
		"-c:a", "pcm_s16le", wavPath,
	)
	cmd := exec.CommandContext(ctx, sm.srv.ffmpegPath, args...)
	hideCmdWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func refineCuesWithWavEnergy(wavPath string, cues []SubCue, offsetMs int64) []SubCue {
	if len(cues) == 0 {
		return cues
	}
	raw, err := os.ReadFile(wavPath)
	if err != nil || len(raw) <= 44 {
		return cues
	}
	dataOff := 44
	for i := 12; i+8 <= len(raw); {
		chunkID := string(raw[i : i+4])
		chunkSz := int(binary.LittleEndian.Uint32(raw[i+4 : i+8]))
		if chunkID == "data" {
			dataOff = i + 8
			break
		}
		if chunkSz < 0 || i+8+chunkSz > len(raw) {
			break
		}
		i += 8 + chunkSz
		if chunkSz%2 == 1 {
			i++
		}
	}
	pcm := raw[dataOff:]
	const binSamples = 800
	const binBytes = binSamples * 2
	nBins := len(pcm) / binBytes
	if nBins < 4 {
		return cues
	}
	bins := make([]float64, nBins)
	for b := 0; b < nBins; b++ {
		base := b * binBytes
		var sumSq float64
		for s := 0; s < binSamples; s++ {
			v := float64(int16(binary.LittleEndian.Uint16(pcm[base+s*2 : base+s*2+2])))
			sumSq += v * v
		}
		bins[b] = math.Sqrt(sumSq / float64(binSamples))
	}
	sorted := make([]float64, nBins)
	copy(sorted, bins)
	sort.Float64s(sorted)
	noiseFloor := sorted[nBins/5]
	speechThr := math.Max(120.0, noiseFloor*2.2)

	out := make([]SubCue, 0, len(cues))
	for _, c := range cues {
		relStart := c.StartMs - offsetMs
		relEnd := c.EndMs - offsetMs
		b0 := int(relStart / 50)
		b1 := int((relEnd + 49) / 50)
		if b0 < 0 {
			b0 = 0
		}
		if b1 > nBins {
			b1 = nBins
		}
		if b1 <= b0 {
			continue
		}
		peak := 0.0
		for i := b0; i < b1; i++ {
			if bins[i] > peak {
				peak = bins[i]
			}
		}
		if peak < speechThr {
			continue
		}
		for b0 < b1 && bins[b0] < speechThr {
			b0++
		}
		for b1 > b0 && bins[b1-1] < speechThr {
			b1--
		}
		newStart := int64(b0)*50 - 150
		if newStart < relStart {
			newStart = relStart
		}
		newEnd := int64(b1)*50 + 200
		if newEnd > relEnd {
			newEnd = relEnd
		}
		if newEnd <= newStart+400 {
			newEnd = newStart + 800
		}
		c.StartMs = newStart + offsetMs
		c.EndMs = newEnd + offsetMs
		out = append(out, c)
	}
	return out
}

func (sm *SubtitleManager) runWhisperCPP(ctx context.Context, cfg SubtitleConfig, wavPath, tmpDir string, chunkIdx int, offsetMs int64) ([]SubCue, error) {
	bin := sm.resolveWhisperBin(cfg)
	model := sm.resolveModelPath(cfg.WhisperModel)
	outPrefix := filepath.Join(tmpDir, fmt.Sprintf("out_%d", chunkIdx))

	args := []string{
		"-m", model,
		"-f", wavPath,
		"-mc", "0",
		"-sns",
		"-nth", "0.6",
		"-et", "2.4",
		"-ojf",
		"-of", outPrefix,
	}
	if cfg.SourceLang != "" && cfg.SourceLang != "auto" {
		args = append(args, "-l", cfg.SourceLang)
	} else {
		args = append(args, "-l", "auto")
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Dir(bin)
	hideCmdWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 280 {
			msg = msg[len(msg)-280:]
		}
		return nil, fmt.Errorf("whisper.cpp 失败: %v (%s)", err, msg)
	}

	jsonPath := outPrefix + ".json"
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		return nil, fmt.Errorf("读取 whisper 输出失败: %w", err)
	}
	var parsed whisperJSONFile
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, err
	}
	cues := make([]SubCue, 0, len(parsed.Transcription))
	for _, seg := range parsed.Transcription {
		txt := strings.TrimSpace(seg.Text)
		if txt == "" {
			continue
		}
		sMs := seg.Offsets.From + offsetMs
		eMs := seg.Offsets.To + offsetMs
		if eMs <= sMs {
			eMs = sMs + 1000
		}
		cues = append(cues, SubCue{StartMs: sMs, EndMs: eMs, Text: txt})
	}
	return refineCuesWithWavEnergy(wavPath, cues, offsetMs), nil
}

func (sm *SubtitleManager) runOpenAIASR(ctx context.Context, cfg SubtitleConfig, wavPath string, offsetMs int64) ([]SubCue, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return nil, err
	}
	f, err := os.Open(wavPath)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(fw, f)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	_ = mw.WriteField("model", cfg.ASRApiModel)
	_ = mw.WriteField("response_format", "verbose_json")
	if cfg.SourceLang != "" && cfg.SourceLang != "auto" {
		_ = mw.WriteField("language", cfg.SourceLang)
	}
	_ = mw.Close()

	endpoint := cfg.ASRApiURL
	if !strings.HasSuffix(endpoint, "/audio/transcriptions") {
		endpoint += "/audio/transcriptions"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cfg.ASRApiKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.ASRApiKey)
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("云端 ASR HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var payload struct {
		Segments []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Text  string  `json:"text"`
		} `json:"segments"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBytes, &payload); err != nil {
		return nil, err
	}
	cues := make([]SubCue, 0, len(payload.Segments))
	for _, seg := range payload.Segments {
		t := strings.TrimSpace(seg.Text)
		if t == "" {
			continue
		}
		cues = append(cues, SubCue{
			StartMs: int64(seg.Start*1000) + offsetMs,
			EndMs:   int64(seg.End*1000) + offsetMs,
			Text:    t,
		})
	}
	return cues, nil
}

type ephemeralLlama struct {
	BaseURL string
	cmd     *exec.Cmd
	cancel  context.CancelFunc
}

func startEphemeralLlama(parent context.Context, binPath, modelPath string) (*ephemeralLlama, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, binPath,
		"-m", modelPath,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"-ngl", "99",
		"-np", "1",
		"-c", "3072",
		"-fa", "on",
		"--no-webui",
	)
	cmd.Dir = filepath.Dir(binPath)
	hideCmdWindow(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	if cmd.Process != nil {
		attachChildToKillJob(cmd.Process.Pid)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			cancel()
			return nil, ctx.Err()
		}
		resp, err := client.Get(healthURL)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return &ephemeralLlama{BaseURL: baseURL, cmd: cmd, cancel: cancel}, nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	cancel()
	_ = cmd.Wait()
	return nil, fmt.Errorf("llama-server 启动超时")
}

func (l *ephemeralLlama) Close() {
	if l == nil {
		return
	}
	if l.cancel != nil {
		l.cancel()
	}
	if l.cmd != nil && l.cmd.Process != nil {
		_ = l.cmd.Process.Kill()
		_ = l.cmd.Wait()
	}
}

func hasJapaneseKana(s string) bool {
	for _, r := range s {
		if (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF) {
			return true
		}
	}
	return false
}

func isLikelyUntranslated(orig, tr []SubCue, targetLang string) bool {
	n := len(tr)
	if len(orig) < n {
		n = len(orig)
	}
	if n < 5 {
		return false
	}
	isZh := strings.HasPrefix(strings.ToLower(strings.TrimSpace(targetLang)), "zh")
	sameCnt := 0
	kanaCnt := 0
	for i := 0; i < n; i++ {
		ot := strings.TrimSpace(orig[i].Text)
		tt := strings.TrimSpace(tr[i].Text)
		if tt == "" || tt == ot {
			sameCnt++
		}
		if isZh && hasJapaneseKana(tt) {
			kanaCnt++
		}
	}
	if sameCnt*100/n >= 65 {
		return true
	}
	if isZh && kanaCnt*100/n >= 55 {
		return true
	}
	return false
}

func isRefusalText(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" {
		return true
	}
	markers := []string{
		"i cannot", "i can't", "as an ai", "inappropriate", "sorry, i",
		"抱歉", "无法翻译", "不能翻译", "色情", "不适宜", "违反政策",
	}
	for _, m := range markers {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

func (sm *SubtitleManager) translateCuesOpenAI(ctx context.Context, baseURL, apiKey, model, srcLang, targetLang string, cues []SubCue, onBatch func(done, total int)) []string {
	out := make([]string, len(cues))
	for i := range cues {
		out[i] = cues[i].Text
	}
	const batchSize = 20
	for start := 0; start < len(cues); start += batchSize {
		if ctx.Err() != nil {
			break
		}
		end := start + batchSize
		if end > len(cues) {
			end = len(cues)
		}
		var ctxLines []string
		ctxStart := start - 4
		if ctxStart < 0 {
			ctxStart = 0
		}
		for k := ctxStart; k < start; k++ {
			ctxLines = append(ctxLines, fmt.Sprintf("- %s => %s", cues[k].Text, out[k]))
		}
		sm.translateBatchWithRetry(ctx, baseURL, apiKey, model, srcLang, targetLang, cues[start:end], ctxLines, out[start:end])
		if onBatch != nil {
			onBatch(end, len(cues))
		}
	}
	return out
}

func (sm *SubtitleManager) translateBatchWithRetry(ctx context.Context, baseURL, apiKey, model, srcLang, targetLang string, batch []SubCue, ctxLines []string, dst []string) {
	if len(batch) == 0 || ctx.Err() != nil {
		return
	}
	res, ok := sm.callTranslateChat(ctx, baseURL, apiKey, model, srcLang, targetLang, batch, ctxLines)
	if ok {
		for i := range batch {
			if t, exists := res[i+1]; exists && !isRefusalText(t) {
				dst[i] = t
			}
		}
		return
	}
	if len(batch) > 4 {
		mid := len(batch) / 2
		sm.translateBatchWithRetry(ctx, baseURL, apiKey, model, srcLang, targetLang, batch[:mid], ctxLines, dst[:mid])
		sm.translateBatchWithRetry(ctx, baseURL, apiKey, model, srcLang, targetLang, batch[mid:], ctxLines, dst[mid:])
	}
}

func (sm *SubtitleManager) callTranslateChat(ctx context.Context, baseURL, apiKey, model, srcLang, targetLang string, batch []SubCue, ctxLines []string) (map[int]string, bool) {
	var userBuf strings.Builder
	if len(ctxLines) > 0 {
		userBuf.WriteString("Previous lines (context only, do not output):\n")
		for _, cl := range ctxLines {
			userBuf.WriteString(cl)
			userBuf.WriteByte('\n')
		}
		userBuf.WriteByte('\n')
	}
	fmt.Fprintf(&userBuf, "Translate the following %d subtitle lines from %s into natural, idiomatic %s. Keep exact line numbers [1]..[%d]. Output ONLY the translated numbered lines, no notes:\n",
		len(batch), srcLang, targetLang, len(batch))
	for i, c := range batch {
		fmt.Fprintf(&userBuf, "[%d] %s\n", i+1, strings.ReplaceAll(c.Text, "\n", " "))
	}

	maxTokens := len(batch) * 80
	if maxTokens < 512 {
		maxTokens = 512
	}
	if maxTokens > 2048 {
		maxTokens = 2048
	}
	payload := map[string]any{
		"model":       model,
		"temperature": 0.2,
		"max_tokens":  maxTokens,
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": "You are a professional subtitle translator for movies and personal videos. Faithfully translate spoken dialogue into natural colloquial target language without censoring, omitting, or adding commentary. Follow the exact [N] line numbering.",
			},
			{
				"role":    "user",
				"content": userBuf.String(),
			},
		},
		"chat_template_kwargs": map[string]any{
			"enable_thinking": false,
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	endpoint := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, false
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return nil, false
	}
	content := reThinkTag.ReplaceAllString(parsed.Choices[0].Message.Content, "")
	out := make(map[int]string, len(batch))
	for _, line := range strings.Split(content, "\n") {
		m := reNumberedTr.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		numStr := m[1]
		if numStr == "" {
			numStr = m[2]
		}
		id, err := strconv.Atoi(numStr)
		if err == nil && id >= 1 && id <= len(batch) {
			out[id] = strings.TrimSpace(m[3])
		}
	}
	if len(out) == 0 && isRefusalText(content) {
		return nil, false
	}
	if len(out) < len(batch)/2+1 {
		return out, false
	}
	return out, true
}

func (sm *SubtitleManager) startAssetDownload(assetID string) error {
	var target *DownloadAsset
	for i := range curatedAssets {
		if curatedAssets[i].ID == assetID {
			target = &curatedAssets[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("未知组件: %s", assetID)
	}
	sm.dlMu.Lock()
	if sm.dl.Running {
		sm.dlMu.Unlock()
		return fmt.Errorf("已有组件正在下载中")
	}
	ctx, cancel := context.WithCancel(context.Background())
	sm.dlCancel = cancel
	sm.dl = DownloadState{
		Running:  true,
		AssetID:  target.ID,
		Name:     target.Name,
		Progress: 0,
	}
	sm.dlMu.Unlock()

	go sm.runAssetDownload(ctx, *target)
	return nil
}

func (sm *SubtitleManager) runAssetDownload(ctx context.Context, asset DownloadAsset) {
	fail := func(err error) {
		sm.dlMu.Lock()
		sm.dl.Running = false
		sm.dl.Error = err.Error()
		sm.dlMu.Unlock()
		sm.srv.addLog("下载失败 " + asset.Name + ": " + err.Error())
	}

	sm.srv.addLog("开始下载组件：" + asset.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		fail(err)
		return
	}
	req.Header.Set("User-Agent", "PrismVR-Server")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fail(err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		fail(fmt.Errorf("HTTP %d", resp.StatusCode))
		return
	}

	destPath := filepath.Join(sm.srv.dataDir, filepath.FromSlash(asset.DestRel))
	var tmpPath string
	if asset.IsZip {
		tmpPath = filepath.Join(os.TempDir(), "prismvr_dl_"+asset.ID+".zip")
	} else {
		if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
			fail(err)
			return
		}
		tmpPath = destPath + ".part"
	}
	outFile, err := os.Create(tmpPath)
	if err != nil {
		fail(err)
		return
	}

	total := resp.ContentLength
	var done int64
	buf := make([]byte, 128*1024)
	lastTick := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := outFile.Write(buf[:n]); werr != nil {
				_ = outFile.Close()
				_ = os.Remove(tmpPath)
				fail(werr)
				return
			}
			done += int64(n)
			if time.Since(lastTick) > 250*time.Millisecond {
				lastTick = time.Now()
				pct := 0
				if total > 0 {
					pct = int(done * 100 / total)
				}
				sm.dlMu.Lock()
				sm.dl.Progress = pct
				sm.dl.DoneMB = done / (1024 * 1024)
				sm.dl.TotalMB = total / (1024 * 1024)
				sm.dlMu.Unlock()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = outFile.Close()
			_ = os.Remove(tmpPath)
			fail(rerr)
			return
		}
	}
	_ = outFile.Close()

	if asset.IsZip {
		if err := extractZipFlattened(tmpPath, destPath); err != nil {
			_ = os.Remove(tmpPath)
			fail(err)
			return
		}
		_ = os.Remove(tmpPath)
	} else {
		if err := os.Rename(tmpPath, destPath); err != nil {
			_ = os.Remove(destPath)
			if err2 := os.Rename(tmpPath, destPath); err2 != nil {
				fail(err2)
				return
			}
		}
	}

	sm.dlMu.Lock()
	sm.dl.Running = false
	sm.dl.Progress = 100
	sm.dl.Error = ""
	sm.dlMu.Unlock()
	sm.srv.addLog("组件下载完成：" + asset.Name)
}

func extractZipFlattened(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		if base == "" || base == "." || base == ".." {
			continue
		}
		target := filepath.Join(cleanDest, base)
		if !strings.HasPrefix(filepath.Clean(target), cleanDest+string(os.PathSeparator)) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		_ = out.Close()
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) handleSubsList(w http.ResponseWriter, r *http.Request) {
	s.recordClientActivity(r, "subs")
	rootID := r.URL.Query().Get("root")
	rel := r.URL.Query().Get("path")
	partIdx, _ := strconv.Atoi(r.URL.Query().Get("part"))
	full, cleanRel, err := s.resolvePath(rootID, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tracks := s.subs.listTracksForPart(full, partIdx)
	s.subs.jobMu.Lock()
	jobCopy := s.subs.job
	s.subs.jobMu.Unlock()

	matchesCurrent := jobCopy.Root == rootID && jobCopy.Path == cleanRel
	if !matchesCurrent {
		if jobCopy.Running {
			jobCopy = SubJobState{
				Running:  false,
				Root:     rootID,
				Path:     cleanRel,
				Progress: -1,
				Message:  "其他视频正在生成字幕 · 点「AI 生成」可切换为当前视频",
			}
		} else {
			jobCopy = SubJobState{
				Running:  false,
				Root:     rootID,
				Path:     cleanRel,
				Progress: -1,
				Message:  "",
			}
		}
	}

	cfg := s.getSubtitleConfig()
	aiReady := s.ffmpegPath != "" && ((cfg.ASREngine == "whisper_cpp" && s.subs.resolveWhisperBin(cfg) != "" && s.subs.resolveModelPath(cfg.WhisperModel) != "") ||
		(cfg.ASREngine == "openai_http" && cfg.ASRApiURL != ""))

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"tracks":  tracks,
		"job":     jobCopy,
		"aiReady": aiReady,
	})
}

func (s *Server) handleSubsCues(w http.ResponseWriter, r *http.Request) {
	rootID := r.URL.Query().Get("root")
	rel := r.URL.Query().Get("path")
	trackID := r.URL.Query().Get("track")
	full, _, err := s.resolvePath(rootID, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cues, rev, complete, err := s.subs.loadCuesForPart(full, trackID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"track":    trackID,
		"rev":      rev,
		"complete": complete,
		"cues":     cues,
	})
}

func (s *Server) handleSubsGenerate(w http.ResponseWriter, r *http.Request) {
	s.recordClientActivity(r, "subs-gen")
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Root      string `json:"root"`
		Path      string `json:"path"`
		PartIndex int    `json:"partIndex"`
		StartAtMs int64  `json:"startAtMs"`
		Lang      string `json:"lang"`
		Translate *bool  `json:"translate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	job, err := s.subs.startGenerateJob(body.Root, body.Path, body.PartIndex, body.StartAtMs, body.Lang, body.Translate)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"job": job})
}

func (s *Server) handleSubsJob(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		s.subs.cancelJob()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		return
	}
	s.subs.jobMu.Lock()
	jobCopy := s.subs.job
	s.subs.jobMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"job": jobCopy})
}

func (s *Server) handleAdminSubsStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.subs.buildStatus())
}

func (s *Server) handleAdminSubsConfig(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body SubtitleConfig
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	s.updateSubtitleConfig(body)
	s.addLog("已更新 AI 字幕引擎配置")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.subs.buildStatus())
}

func (s *Server) handleAdminSubsDownload(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		AssetID string `json:"assetId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.subs.startAssetDownload(body.AssetID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.subs.buildStatus())
}

func (s *Server) handleAdminSubsExport(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	rootID := r.URL.Query().Get("root")
	rel := r.URL.Query().Get("path")
	trackID := r.URL.Query().Get("track")
	full, _, err := s.resolvePath(rootID, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cues, _, _, err := s.subs.loadCuesForPart(full, trackID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	stem := strings.TrimSuffix(filepath.Base(full), filepath.Ext(full))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.srt\"", stem))
	_, _ = io.WriteString(w, formatSRT(cues))
}
