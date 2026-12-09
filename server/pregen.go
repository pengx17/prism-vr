package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	fullscreenCheckFn    = isUserBusyFullscreen
	pregenPollInterval   = 2 * time.Second
	pregenAutoScanPeriod = 45 * time.Second
	pregenFileStableAge  = 15 * time.Second
	pregenFailCooldown   = 30 * time.Minute
)

func (sm *SubtitleManager) wakePregen() {
	if sm.pregenWake == nil {
		return
	}
	select {
	case sm.pregenWake <- struct{}{}:
	default:
	}
}

func (sm *SubtitleManager) invalidatePregenStats() {
	sm.pregenMu.Lock()
	sm.pregenStatsAt = time.Time{}
	sm.pregenMu.Unlock()
}

func hasExternalSubFile(fullPath string) bool {
	dir := filepath.Dir(fullPath)
	videoBase := filepath.Base(fullPath)
	stem := strings.TrimSuffix(videoBase, filepath.Ext(videoBase))
	lowerStem := strings.ToLower(stem)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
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
		if lowNoExt == lowerStem || strings.HasPrefix(lowNoExt, lowerStem+".") {
			return true
		}
	}
	return false
}

func (sm *SubtitleManager) hasAnySubtitles(fullPath string) bool {
	if hasExternalSubFile(fullPath) {
		return true
	}
	_, cacheDir, err := sm.cacheDirForFile(fullPath)
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(cacheDir, "cues.orig.json"))
	return err == nil
}

func (sm *SubtitleManager) hasCompleteSubtitles(fullPath string, cfg SubtitleConfig) bool {
	if hasExternalSubFile(fullPath) {
		return true
	}
	_, cacheDir, err := sm.cacheDirForFile(fullPath)
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(cacheDir, "meta.json"))
	if err != nil {
		return false
	}
	var meta SubCacheMeta
	if err := json.Unmarshal(b, &meta); err != nil || !meta.Complete {
		return false
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "cues.orig.json")); err != nil {
		return false
	}
	if cfg.TranslateEnabled {
		canTr := (cfg.TranslateMode == "openai_http" && cfg.TranslateURL != "") ||
			(cfg.TranslateMode == "local_llama" && sm.resolveLlamaBin(cfg) != "" && sm.resolveModelPath(cfg.LlamaModel) != "")
		if canTr {
			trPath := filepath.Join(cacheDir, "cues.tr."+cfg.TargetLang+".json")
			biPath := filepath.Join(cacheDir, "cues.bi."+cfg.TargetLang+".json")
			_, biErr := os.Stat(biPath)
			_, trErr := os.Stat(trPath)
			if biErr != nil && trErr != nil {
				return false
			}
			if trErr == nil {
				if origRaw, err1 := os.ReadFile(filepath.Join(cacheDir, "cues.orig.json")); err1 == nil {
					if trRaw, err2 := os.ReadFile(trPath); err2 == nil {
						var origCues, trCues []SubCue
						if json.Unmarshal(origRaw, &origCues) == nil && json.Unmarshal(trRaw, &trCues) == nil {
							if isLikelyUntranslated(origCues, trCues, cfg.TargetLang) {
								return false
							}
						}
					}
				}
			}
		}
	}
	return true
}

func (sm *SubtitleManager) scanPregenCandidates(rootFilter string, requireStable bool) (pending []pregenItem, totalParts int, cachedParts int) {
	cfg := sm.srv.getSubtitleConfig()
	roots := sm.srv.snapshotRoots()
	now := time.Now()

	sm.pregenMu.Lock()
	failedMap := make(map[string]time.Time, len(sm.pregenFailed))
	for k, v := range sm.pregenFailed {
		failedMap[k] = v
	}
	sm.pregenMu.Unlock()

	for _, rd := range roots {
		if rootFilter != "" && rd.ID != rootFilter {
			continue
		}
		if fi, err := os.Stat(rd.Dir); err != nil || !fi.IsDir() {
			continue
		}
		var found []pregenItem
		_ = filepath.WalkDir(rd.Dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if path != rd.Dir && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$")) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(name, ".") || !isVideoFile(name) {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() <= 0 {
				return nil
			}
			rel, err := filepath.Rel(rd.Dir, path)
			if err != nil {
				return nil
			}
			totalParts++
			if sm.hasCompleteSubtitles(path, cfg) {
				cachedParts++
				return nil
			}
			if requireStable && pregenFileStableAge > 0 && now.Sub(info.ModTime()) < pregenFileStableAge {
				return nil
			}
			if t, ok := failedMap[path]; ok && now.Sub(t) < pregenFailCooldown {
				return nil
			}
			found = append(found, pregenItem{
				RootID:   rd.ID,
				RelPath:  filepath.ToSlash(rel),
				FullPath: path,
				BaseName: name,
			})
			return nil
		})
		sort.Slice(found, func(i, j int) bool {
			return strings.ToLower(found[i].RelPath) < strings.ToLower(found[j].RelPath)
		})
		pending = append(pending, found...)
	}
	return pending, totalParts, cachedParts
}

func (sm *SubtitleManager) refreshPregenStatsLocked(force bool) {
	if !force && !sm.pregenStatsAt.IsZero() && time.Since(sm.pregenStatsAt) < 12*time.Second {
		return
	}
	sm.pregenStatsAt = time.Now()
	go func() {
		_, total, cached := sm.scanPregenCandidates("", false)
		sm.pregenMu.Lock()
		sm.pregenTotalParts = total
		sm.pregenCachedParts = cached
		sm.pregenStatsAt = time.Now()
		sm.pregenMu.Unlock()
	}()
}

func (sm *SubtitleManager) snapshotPregenStatus() SubPregenState {
	cfg := sm.srv.getSubtitleConfig()
	sm.pregenMu.Lock()
	sm.refreshPregenStatsLocked(false)
	st := sm.pregen
	st.AutoEnabled = cfg.autoPregenEnabled()
	st.TotalParts = sm.pregenTotalParts
	st.CachedParts = sm.pregenCachedParts
	st.QueuedCount = len(sm.pregenQueue)
	sm.pregenMu.Unlock()
	return st
}

func (sm *SubtitleManager) checkPregenEngineReady(cfg SubtitleConfig) error {
	if sm.pregenRunner != nil {
		return nil
	}
	if sm.srv.ffmpegPath == "" {
		return fmt.Errorf("未检测到 ffmpeg，无法提取音频")
	}
	if cfg.ASREngine == "whisper_cpp" {
		if sm.resolveWhisperBin(cfg) == "" {
			return fmt.Errorf("未安装 whisper.cpp 引擎，请先在 PC 管理页一键下载")
		}
		if sm.resolveModelPath(cfg.WhisperModel) == "" {
			return fmt.Errorf("未下载语音识别模型 (%s)", cfg.WhisperModel)
		}
	} else if cfg.ASRApiURL == "" {
		return fmt.Errorf("未配置云端 ASR 接口地址")
	}
	return nil
}

func (sm *SubtitleManager) startPregen(rootFilter string, autoTriggered bool) (SubPregenState, error) {
	cfg := sm.srv.getSubtitleConfig()
	if err := sm.checkPregenEngineReady(cfg); err != nil {
		return sm.snapshotPregenStatus(), err
	}

	pending, total, cached := sm.scanPregenCandidates(rootFilter, autoTriggered)

	sm.pregenMu.Lock()
	sm.pregenTotalParts = total
	sm.pregenCachedParts = cached
	sm.pregenStatsAt = time.Now()

	if len(pending) == 0 {
		if !sm.pregen.Running {
			sm.pregen.Message = "全部视频已有字幕"
			sm.pregen.Paused = false
			sm.pregen.PauseReason = ""
		}
		st := sm.pregen
		st.AutoEnabled = cfg.autoPregenEnabled()
		st.TotalParts = total
		st.CachedParts = cached
		st.QueuedCount = len(sm.pregenQueue)
		sm.pregenMu.Unlock()
		return st, nil
	}

	if sm.pregen.Running {
		seen := make(map[string]bool, len(sm.pregenQueue)+1)
		for _, it := range sm.pregenQueue {
			seen[it.FullPath] = true
		}
		added := 0
		for _, it := range pending {
			if !seen[it.FullPath] {
				sm.pregenQueue = append(sm.pregenQueue, it)
				seen[it.FullPath] = true
				added++
			}
		}
		if !autoTriggered && sm.pregen.Paused && sm.pregen.PauseReason == "user" {
			sm.pregen.Paused = false
			sm.pregen.PauseReason = ""
		}
		st := sm.pregen
		st.AutoEnabled = cfg.autoPregenEnabled()
		st.TotalParts = total
		st.CachedParts = cached
		st.QueuedCount = len(sm.pregenQueue)
		sm.pregenMu.Unlock()
		if added > 0 {
			sm.wakePregen()
		}
		return st, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	sm.pregenCancel = cancel
	sm.pregenQueue = pending
	sm.pregen = SubPregenState{
		Running:     true,
		Paused:      false,
		PauseReason: "",
		AutoEnabled: cfg.autoPregenEnabled(),
		RootFilter:  rootFilter,
		TotalParts:  total,
		CachedParts: cached,
		QueuedCount: len(pending),
		DoneCount:   0,
		FailedCount: 0,
		Message:     fmt.Sprintf("已加入队列，共 %d 个视频待预生成", len(pending)),
	}
	st := sm.pregen
	sm.pregenMu.Unlock()

	if autoTriggered {
		sm.srv.addLog(fmt.Sprintf("后台自动发现 %d 个新视频，开始预生成字幕", len(pending)))
	} else {
		sm.srv.addLog(fmt.Sprintf("开始后台批量预生成字幕：共 %d 个视频", len(pending)))
	}
	go sm.runPregenLoop(ctx)
	return st, nil
}

func (sm *SubtitleManager) pausePregen() SubPregenState {
	sm.pregenMu.Lock()
	if sm.pregen.Running {
		sm.pregen.Paused = true
		sm.pregen.PauseReason = "user"
		sm.pregen.Message = "已手动暂停（显存已释放）"
		if sm.pregenItemCancel != nil {
			sm.pregenItemCancel()
		}
	}
	sm.pregenMu.Unlock()
	sm.wakePregen()
	return sm.snapshotPregenStatus()
}

func (sm *SubtitleManager) resumePregen() SubPregenState {
	sm.pregenMu.Lock()
	if sm.pregen.Running && sm.pregen.Paused {
		sm.pregen.Paused = false
		sm.pregen.PauseReason = ""
		sm.pregen.Message = "恢复预生成..."
	}
	sm.pregenMu.Unlock()
	sm.wakePregen()
	return sm.snapshotPregenStatus()
}

func (sm *SubtitleManager) cancelPregen() SubPregenState {
	sm.pregenMu.Lock()
	if sm.pregenItemCancel != nil {
		sm.pregenItemCancel()
		sm.pregenItemCancel = nil
	}
	if sm.pregenCancel != nil {
		sm.pregenCancel()
		sm.pregenCancel = nil
	}
	sm.pregenQueue = nil
	sm.pregen.Running = false
	sm.pregen.Paused = false
	sm.pregen.PauseReason = ""
	sm.pregen.CurrentFile = ""
	sm.pregen.CurrentRoot = ""
	sm.pregen.CurrentPct = 0
	sm.pregen.QueuedCount = 0
	sm.pregen.Message = "已停止预生成"
	sm.pregenMu.Unlock()
	sm.wakePregen()
	sm.srv.addLog("已停止后台预生成字幕队列")
	return sm.snapshotPregenStatus()
}

func (sm *SubtitleManager) preemptPregenForForeground() {
	sm.pregenMu.Lock()
	if sm.pregen.Running && sm.pregenItemCancel != nil {
		sm.pregenItemCancel()
	}
	sm.pregenMu.Unlock()
	sm.wakePregen()
}

func (sm *SubtitleManager) isForegroundJobRunning() bool {
	sm.jobMu.Lock()
	r := sm.job.Running
	sm.jobMu.Unlock()
	return r
}

func (sm *SubtitleManager) runPregenLoop(ctx context.Context) {
	var sharedLlama *ephemeralLlama
	closeLlama := func() {
		if sharedLlama != nil {
			sharedLlama.Close()
			sharedLlama = nil
		}
	}
	defer closeLlama()

	waitTick := func() bool {
		t := time.NewTimer(pregenPollInterval)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-sm.pregenWake:
			return true
		case <-t.C:
			return true
		}
	}

	for {
		if ctx.Err() != nil {
			return
		}

		cfg := sm.srv.getSubtitleConfig()

		sm.pregenMu.Lock()
		userPaused := sm.pregen.Paused && sm.pregen.PauseReason == "user"
		sm.pregenMu.Unlock()

		if userPaused {
			closeLlama()
			if !waitTick() {
				return
			}
			continue
		}

		if sm.isForegroundJobRunning() {
			closeLlama()
			sm.pregenMu.Lock()
			sm.pregen.Paused = true
			sm.pregen.PauseReason = "foreground"
			sm.pregen.Message = "Quest 端正在优先生成字幕，后台队列已让路"
			sm.pregenMu.Unlock()
			if !waitTick() {
				return
			}
			continue
		}

		if cfg.pauseOnFullscreenEnabled() && fullscreenCheckFn() {
			closeLlama()
			sm.pregenMu.Lock()
			sm.pregen.Paused = true
			sm.pregen.PauseReason = "fullscreen"
			sm.pregen.Message = "检测到全屏游戏/应用，已自动暂停释放 GPU"
			sm.pregenMu.Unlock()
			if !waitTick() {
				return
			}
			continue
		}

		sm.pregenMu.Lock()
		if sm.pregen.Paused && sm.pregen.PauseReason != "user" {
			sm.pregen.Paused = false
			sm.pregen.PauseReason = ""
		}
		if len(sm.pregenQueue) == 0 {
			doneCount := sm.pregen.DoneCount
			failCount := sm.pregen.FailedCount
			sm.pregen.Running = false
			sm.pregen.Paused = false
			sm.pregen.PauseReason = ""
			sm.pregen.CurrentFile = ""
			sm.pregen.CurrentRoot = ""
			sm.pregen.CurrentPct = 0
			sm.pregen.Message = fmt.Sprintf("预生成完成：成功 %d，跳过/失败 %d", doneCount, failCount)
			sm.pregenCancel = nil
			sm.pregenMu.Unlock()
			closeLlama()
			sm.invalidatePregenStats()
			sm.srv.addLog(fmt.Sprintf("后台预生成字幕全部完成（成功 %d，失败 %d），显存已释放", doneCount, failCount))
			return
		}
		item := sm.pregenQueue[0]
		sm.pregenQueue = sm.pregenQueue[1:]
		sm.pregenMu.Unlock()

		if sm.hasCompleteSubtitles(item.FullPath, cfg) {
			sm.invalidatePregenStats()
			continue
		}

		itemCtx, itemCancel := context.WithCancel(ctx)
		sm.pregenMu.Lock()
		sm.pregenItemCancel = itemCancel
		sm.pregen.CurrentFile = item.BaseName
		sm.pregen.CurrentRoot = item.RootID
		sm.pregen.CurrentPct = 2
		sm.pregen.Message = fmt.Sprintf("正在预生成：%s", item.BaseName)
		sm.pregenMu.Unlock()

		monitorDone := make(chan struct{})
		go func() {
			t := time.NewTicker(pregenPollInterval)
			defer t.Stop()
			for {
				select {
				case <-monitorDone:
					return
				case <-itemCtx.Done():
					return
				case <-t.C:
					curCfg := sm.srv.getSubtitleConfig()
					if sm.isForegroundJobRunning() || (curCfg.pauseOnFullscreenEnabled() && fullscreenCheckFn()) {
						itemCancel()
						return
					}
				}
			}
		}()

		onProgress := func(pct int, _ string, msg string) {
			sm.pregenMu.Lock()
			if pct >= 0 {
				sm.pregen.CurrentPct = pct
			}
			if msg != "" {
				sm.pregen.Message = item.BaseName + " · " + msg
			}
			sm.pregenMu.Unlock()
		}

		var err error
		if sm.pregenRunner != nil {
			_, err = sm.pregenRunner(itemCtx, item.FullPath, cfg, &sharedLlama, onProgress)
		} else {
			_, err = sm.runGenerateCore(itemCtx, item.FullPath, cfg, 0, &sharedLlama, onProgress, nil)
		}

		close(monitorDone)
		itemCancel()
		sm.pregenMu.Lock()
		sm.pregenItemCancel = nil
		sm.pregenMu.Unlock()

		if ctx.Err() != nil {
			return
		}

		if err != nil && itemCtx.Err() != nil {
			closeLlama()
			sm.pregenMu.Lock()
			sm.pregenQueue = append([]pregenItem{item}, sm.pregenQueue...)
			sm.pregen.CurrentFile = ""
			sm.pregen.CurrentPct = 0
			sm.pregenMu.Unlock()
			continue
		}

		if err != nil {
			sm.pregenMu.Lock()
			sm.pregen.FailedCount++
			sm.pregenFailed[item.FullPath] = time.Now()
			sm.pregen.CurrentFile = ""
			sm.pregen.CurrentPct = 0
			sm.pregenMu.Unlock()
			sm.srv.addLog(fmt.Sprintf("预生成字幕跳过 %s：%v", item.BaseName, err))
			continue
		}

		sm.pregenMu.Lock()
		sm.pregen.DoneCount++
		sm.pregen.CachedParts++
		sm.pregen.CurrentFile = ""
		sm.pregen.CurrentPct = 100
		sm.pregenMu.Unlock()
		sm.invalidatePregenStats()
	}
}

func (sm *SubtitleManager) startPregenWatcher() {
	go func() {
		time.Sleep(8 * time.Second)
		sm.pregenMu.Lock()
		sm.refreshPregenStatsLocked(true)
		sm.pregenMu.Unlock()

		t := time.NewTicker(pregenAutoScanPeriod)
		defer t.Stop()
		for range t.C {
			cfg := sm.srv.getSubtitleConfig()
			if !cfg.autoPregenEnabled() {
				continue
			}
			if cfg.pauseOnFullscreenEnabled() && fullscreenCheckFn() {
				continue
			}
			if sm.isForegroundJobRunning() {
				continue
			}
			sm.pregenMu.Lock()
			pausedByUser := sm.pregen.Paused && sm.pregen.PauseReason == "user"
			sm.pregenMu.Unlock()
			if pausedByUser {
				continue
			}
			_, _ = sm.startPregen("", true)
		}
	}()
}

func (s *Server) handleAdminSubsPregen(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Action string `json:"action"`
		RootID string `json:"rootId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	switch strings.ToLower(strings.TrimSpace(body.Action)) {
	case "start":
		if _, err := s.subs.startPregen(strings.TrimSpace(body.RootID), false); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "pause":
		s.subs.pausePregen()
	case "resume":
		s.subs.resumePregen()
	case "cancel":
		s.subs.cancelPregen()
	case "scan":
		s.subs.pregenMu.Lock()
		s.subs.refreshPregenStatsLocked(true)
		s.subs.pregenMu.Unlock()
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.subs.buildStatus())
}
