package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseSRTVTTASS(t *testing.T) {
	srt := "\ufeff1\r\n00:00:01,250 --> 00:00:03,500\r\nこんにちは\r\n世界\r\n\r\n2\r\n00:01:02,000 --> 00:01:05,100\r\n<i>Hello</i>\r\n"
	cues := parseSRTOrVTT(srt)
	if len(cues) != 2 {
		t.Fatalf("expected 2 srt cues, got %d", len(cues))
	}
	if cues[0].StartMs != 1250 || cues[0].EndMs != 3500 || cues[0].Text != "こんにちは\n世界" {
		t.Fatalf("unexpected cue[0]: %+v", cues[0])
	}
	if cues[1].StartMs != 62000 || cues[1].Text != "Hello" {
		t.Fatalf("unexpected cue[1]: %+v", cues[1])
	}

	vtt := "WEBVTT\n\n00:05.500 --> 00:08.000\nLine one\n"
	vc := parseSRTOrVTT(vtt)
	if len(vc) != 1 || vc[0].StartMs != 5500 || vc[0].EndMs != 8000 {
		t.Fatalf("unexpected vtt cues: %+v", vc)
	}

	ass := "[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:02.50,0:00:05.00,Default,,0,0,0,,{\\an8}First\\NSecond\n"
	ac := parseASS(ass)
	if len(ac) != 1 || ac[0].StartMs != 2500 || ac[0].EndMs != 5000 || ac[0].Text != "First\nSecond" {
		t.Fatalf("unexpected ass cues: %+v", ac)
	}
}

func TestHallucinationFilterAndPriorityChunks(t *testing.T) {
	raw := []SubCue{
		{StartMs: 0, EndMs: 2000, Text: "ご視聴ありがとうございました"},
		{StartMs: 2000, EndMs: 4000, Text: "ああああああああ"},
		{StartMs: 5000, EndMs: 6500, Text: "大丈夫？"},
		{StartMs: 6600, EndMs: 7500, Text: "大丈夫？"},
		{StartMs: 7600, EndMs: 8500, Text: "大丈夫？"},
		{StartMs: 8600, EndMs: 9500, Text: "大丈夫？"},
		{StartMs: 10000, EndMs: 25000, Text: "長い字幕"},
	}
	cleaned := cleanAndDedupeCues(raw)
	if len(cleaned) != 3 {
		t.Fatalf("expected 3 cleaned cues, got %d: %+v", len(cleaned), cleaned)
	}
	if cleaned[2].EndMs-cleaned[2].StartMs != 10000 {
		t.Fatalf("expected runaway duration clamped to 10000ms, got %d", cleaned[2].EndMs-cleaned[2].StartMs)
	}

	chunks := buildPriorityChunks(1_000_000, 500_000)
	if len(chunks) != 5 {
		t.Fatalf("expected 5 chunks for 1000s, got %d", len(chunks))
	}
	if chunks[0].Index != 2 || chunks[len(chunks)-1].Index != 1 {
		t.Fatalf("expected priority chunk order starting at 2 wrapping to 1, got %+v", chunks)
	}
}

func TestExternalSubtitlesAndFingerprintStability(t *testing.T) {
	tmp := t.TempDir()
	vidDir := filepath.Join(tmp, "videos")
	if err := os.MkdirAll(vidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	vidPath := filepath.Join(vidDir, "clip_part1.mp4")
	payload := strings.Repeat("0123456789abcdef", 1024)
	if err := os.WriteFile(vidPath, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	srtPath := filepath.Join(vidDir, "clip_part1.zh.srt")
	if err := os.WriteFile(srtPath, []byte("1\n00:00:01,000 --> 00:00:03,000\n测试外挂字幕\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		dataDir:  filepath.Join(tmp, "data"),
		thumbDir: filepath.Join(tmp, "data", "thumbs"),
		roots:    []RootDef{{ID: "r1", Label: "Videos", Dir: vidDir}},
		rootMap:  map[string]RootDef{"r1": {ID: "r1", Label: "Videos", Dir: vidDir}},
		meta:     make(map[string]VideoMeta),
		state:    make(map[string]VideoState),
	}
	srv.subs = newSubtitleManager(srv)

	fp1, err := computeFileFingerprint(vidPath)
	if err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(vidDir, "clip_renamed.mp4")
	if err := os.Rename(vidPath, renamed); err != nil {
		t.Fatal(err)
	}
	fp2, err := computeFileFingerprint(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if fp1 != fp2 {
		t.Fatalf("fingerprint changed across rename: %s vs %s", fp1, fp2)
	}
	if err := os.Rename(renamed, vidPath); err != nil {
		t.Fatal(err)
	}

	mux := srv.routes()
	req := httptest.NewRequest(http.MethodGet, "/api/subs?root=r1&path=clip_part1.mp4&part=0", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/subs status %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Tracks []SubTrackInfo `json:"tracks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Tracks) != 1 || listResp.Tracks[0].ID != "ext:clip_part1.zh.srt" {
		t.Fatalf("unexpected tracks: %+v", listResp.Tracks)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/subs/cues?root=r1&path=clip_part1.mp4&track=ext:clip_part1.zh.srt", nil)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("/api/subs/cues status %d", rec2.Code)
	}
	var cueResp struct {
		Cues []SubCue `json:"cues"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &cueResp); err != nil {
		t.Fatal(err)
	}
	if len(cueResp.Cues) != 1 || cueResp.Cues[0].Text != "测试外挂字幕" {
		t.Fatalf("unexpected cues: %+v", cueResp.Cues)
	}
}

func TestTranslateBatchRefusalFallback(t *testing.T) {
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"content": "<think>ignored</think>[1] 你好吗\n[2] 抱歉，无法翻译\n[3] 晚安",
					},
				},
			},
		})
	}))
	defer mockLLM.Close()

	srv := &Server{dataDir: t.TempDir()}
	sm := newSubtitleManager(srv)
	cues := []SubCue{
		{StartMs: 0, EndMs: 1000, Text: "元気？"},
		{StartMs: 1000, EndMs: 2000, Text: "秘密のセリフ"},
		{StartMs: 2000, EndMs: 3000, Text: "おやすみ"},
	}
	res := sm.translateCuesOpenAI(context.Background(), mockLLM.URL+"/v1", "", "test", "ja", "zh-CN", cues, nil)
	if res[0] != "你好吗" || res[1] != "秘密のセリフ" || res[2] != "晚安" {
		t.Fatalf("unexpected translation fallback result: %+v", res)
	}
}

func TestNetworkSourcesCRUDAndSync(t *testing.T) {
	srv := &Server{
		dataDir:  t.TempDir(),
		thumbDir: t.TempDir(),
		meta:     make(map[string]VideoMeta),
		state:    make(map[string]VideoState),
	}
	srv.subs = newSubtitleManager(srv)
	mux := srv.routes()

	body := `{"kind":"webdav","label":"Alist","host":"http://192.168.1.50:5244/dav","username":"admin","password":"secret"}`
	req := httptest.NewRequest(http.MethodPost, "/api/admin/network-sources", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("add net source status %d: %s", rec.Code, rec.Body.String())
	}

	reqSync := httptest.NewRequest(http.MethodGet, "/api/network-sources", nil)
	recSync := httptest.NewRecorder()
	mux.ServeHTTP(recSync, reqSync)
	if recSync.Code != http.StatusOK {
		t.Fatalf("sync status %d", recSync.Code)
	}
	var syncResp struct {
		Sources []NetworkSource `json:"sources"`
	}
	if err := json.Unmarshal(recSync.Body.Bytes(), &syncResp); err != nil {
		t.Fatal(err)
	}
	if len(syncResp.Sources) != 1 || syncResp.Sources[0].Kind != "webdav" || syncResp.Sources[0].Label != "Alist" {
		t.Fatalf("unexpected synced sources: %+v", syncResp.Sources)
	}

	reqDel := httptest.NewRequest(http.MethodDelete, "/api/admin/network-sources?id="+syncResp.Sources[0].ID, nil)
	reqDel.RemoteAddr = "127.0.0.1:54321"
	recDel := httptest.NewRecorder()
	mux.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK || len(srv.snapshotNetworkSources()) != 0 {
		t.Fatalf("delete failed: code=%d remaining=%d", recDel.Code, len(srv.snapshotNetworkSources()))
	}
}

func makeTestPregenServer(t *testing.T) (*Server, string) {
	t.Helper()
	tmp := t.TempDir()
	mediaDir := filepath.Join(tmp, "media")
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		dataDir:  dataDir,
		thumbDir: filepath.Join(dataDir, "thumbs"),
		roots:    []RootDef{{ID: "r1", Label: "Test", Dir: mediaDir}},
		rootMap:  map[string]RootDef{"r1": {ID: "r1", Label: "Test", Dir: mediaDir}},
		meta:     make(map[string]VideoMeta),
		state:    make(map[string]VideoState),
		subCfg:   defaultSubtitleConfig(),
	}
	srv.subCfg.TranslateEnabled = false
	srv.subs = newSubtitleManager(srv)
	return srv, mediaDir
}

func writeFakeCache(t *testing.T, sm *SubtitleManager, videoPath string) {
	t.Helper()
	fp, cacheDir, err := sm.cacheDirForFile(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(cacheDir, "cues.orig.json"), []byte(`[{"s":1000,"e":2000,"t":"hi"}]`), 0o644)
	metaBytes, _ := json.Marshal(SubCacheMeta{Fingerprint: fp, Complete: true, Rev: 1})
	_ = os.WriteFile(filepath.Join(cacheDir, "meta.json"), metaBytes, 0o644)
}

func TestPregenSkipsExternalAndCachedAndProcessesPending(t *testing.T) {
	srv, mediaDir := makeTestPregenServer(t)
	vidA := filepath.Join(mediaDir, "a_ext.mp4")
	vidB := filepath.Join(mediaDir, "b_cached.mp4")
	vidC := filepath.Join(mediaDir, "c_pending.mp4")
	vidD := filepath.Join(mediaDir, "d_pending.mp4")
	for _, p := range []string{vidA, vidB, vidC, vidD} {
		_ = os.WriteFile(p, []byte("video-data-"+filepath.Base(p)), 0o644)
	}
	_ = os.WriteFile(filepath.Join(mediaDir, "a_ext.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n"), 0o644)
	writeFakeCache(t, srv.subs, vidB)

	var processed []string
	srv.subs.pregenRunner = func(ctx context.Context, fullPath string, cfg SubtitleConfig, _ **ephemeralLlama, _ func(int, string, string)) (int, error) {
		processed = append(processed, filepath.Base(fullPath))
		writeFakeCache(t, srv.subs, fullPath)
		return 1, nil
	}

	oldPoll := pregenPollInterval
	pregenPollInterval = 15 * time.Millisecond
	defer func() { pregenPollInterval = oldPoll }()

	oldFs := fullscreenCheckFn
	fullscreenCheckFn = func() bool { return false }
	defer func() { fullscreenCheckFn = oldFs }()

	st, err := srv.subs.startPregen("", false)
	if err != nil {
		t.Fatalf("startPregen failed: %v", err)
	}
	if st.TotalParts != 4 || st.CachedParts != 2 || st.QueuedCount != 2 {
		t.Fatalf("unexpected initial stats: %+v", st)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := srv.subs.snapshotPregenStatus()
		if !cur.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(processed) != 2 || processed[0] != "c_pending.mp4" || processed[1] != "d_pending.mp4" {
		t.Fatalf("expected [c_pending.mp4 d_pending.mp4], got %v", processed)
	}
	pending, total, cached := srv.subs.scanPregenCandidates("", false)
	if len(pending) != 0 || total != 4 || cached != 4 {
		t.Fatalf("expected 4/4 cached, got pending=%d total=%d cached=%d", len(pending), total, cached)
	}
}

func TestPregenPausesOnFullscreenAndResumesOnDesktop(t *testing.T) {
	srv, mediaDir := makeTestPregenServer(t)
	vid := filepath.Join(mediaDir, "game_test.mp4")
	_ = os.WriteFile(vid, []byte("video-data-game"), 0o644)

	var isFs atomic.Bool
	oldFs := fullscreenCheckFn
	fullscreenCheckFn = func() bool { return isFs.Load() }
	defer func() { fullscreenCheckFn = oldFs }()

	oldPoll := pregenPollInterval
	pregenPollInterval = 15 * time.Millisecond
	defer func() { pregenPollInterval = oldPoll }()

	started := make(chan struct{}, 2)
	var attempts atomic.Int32
	srv.subs.pregenRunner = func(ctx context.Context, fullPath string, cfg SubtitleConfig, _ **ephemeralLlama, _ func(int, string, string)) (int, error) {
		n := attempts.Add(1)
		started <- struct{}{}
		if n == 1 {
			<-ctx.Done()
			return 0, ctx.Err()
		}
		writeFakeCache(t, srv.subs, fullPath)
		return 1, nil
	}

	if _, err := srv.subs.startPregen("", false); err != nil {
		t.Fatal(err)
	}
	<-started
	isFs.Store(true)

	deadline := time.Now().Add(2 * time.Second)
	sawFsPause := false
	for time.Now().Before(deadline) {
		st := srv.subs.snapshotPregenStatus()
		if st.Paused && st.PauseReason == "fullscreen" {
			sawFsPause = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawFsPause {
		t.Fatalf("expected fullscreen auto-pause, got %+v", srv.subs.snapshotPregenStatus())
	}

	isFs.Store(false)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !srv.subs.snapshotPregenStatus().Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if attempts.Load() < 2 || !srv.subs.hasCompleteSubtitles(vid, srv.getSubtitleConfig()) {
		t.Fatalf("expected resume and completion after exiting fullscreen, attempts=%d", attempts.Load())
	}
}

func TestPregenSkipsFreshlyModifiedFileOnAutoScan(t *testing.T) {
	srv, mediaDir := makeTestPregenServer(t)
	fresh := filepath.Join(mediaDir, "downloading.mp4")
	stable := filepath.Join(mediaDir, "ready.mp4")
	_ = os.WriteFile(fresh, []byte("downloading"), 0o644)
	_ = os.WriteFile(stable, []byte("ready"), 0o644)
	oldTime := time.Now().Add(-2 * time.Minute)
	_ = os.Chtimes(stable, oldTime, oldTime)

	autoPending, total, _ := srv.subs.scanPregenCandidates("", true)
	if total != 2 || len(autoPending) != 1 || autoPending[0].BaseName != "ready.mp4" {
		t.Fatalf("auto scan should skip fresh file: total=%d pending=%+v", total, autoPending)
	}
	manualPending, _, _ := srv.subs.scanPregenCandidates("", false)
	if len(manualPending) != 2 {
		t.Fatalf("manual scan should include both files, got %d", len(manualPending))
	}
}

func TestRefineCuesWithWavEnergy(t *testing.T) {
	tmp := t.TempDir()
	wavPath := filepath.Join(tmp, "sample.wav")
	const sr = 16000
	const totalSec = 10
	pcm := make([]byte, 44+sr*totalSec*2)
	copy(pcm[0:4], "RIFF")
	binary.LittleEndian.PutUint32(pcm[4:8], uint32(len(pcm)-8))
	copy(pcm[8:12], "WAVE")
	copy(pcm[12:16], "fmt ")
	binary.LittleEndian.PutUint32(pcm[16:20], 16)
	binary.LittleEndian.PutUint16(pcm[20:22], 1)
	binary.LittleEndian.PutUint16(pcm[22:24], 1)
	binary.LittleEndian.PutUint32(pcm[24:28], sr)
	binary.LittleEndian.PutUint32(pcm[28:32], sr*2)
	binary.LittleEndian.PutUint16(pcm[32:34], 2)
	binary.LittleEndian.PutUint16(pcm[34:36], 16)
	copy(pcm[36:40], "data")
	binary.LittleEndian.PutUint32(pcm[40:44], uint32(sr*totalSec*2))

	// Put strong speech energy ONLY between 4.0s and 6.0s
	for i := 4 * sr; i < 6*sr; i++ {
		v := int16(4000)
		if i%2 == 1 {
			v = -4000
		}
		binary.LittleEndian.PutUint16(pcm[44+i*2:44+i*2+2], uint16(v))
	}
	if err := os.WriteFile(wavPath, pcm, 0o644); err != nil {
		t.Fatal(err)
	}

	raw := []SubCue{
		{StartMs: 240_500, EndMs: 242_500, Text: "silence hallucination"},
		{StartMs: 241_000, EndMs: 249_000, Text: "actual speech"},
	}
	got := refineCuesWithWavEnergy(wavPath, raw, 240_000)
	if len(got) != 1 || got[0].Text != "actual speech" {
		t.Fatalf("expected silence hallucination dropped, got %+v", got)
	}
	if got[0].StartMs < 243_700 || got[0].StartMs > 244_000 {
		t.Fatalf("expected trimmed StartMs near 243850, got %d", got[0].StartMs)
	}
	if got[0].EndMs < 246_000 || got[0].EndMs > 246_300 {
		t.Fatalf("expected trimmed EndMs near 246200, got %d", got[0].EndMs)
	}
}

func TestHandleSubsListScopesJobToCurrentVideo(t *testing.T) {
	srv, mediaDir := makeTestPregenServer(t)
	vidA := filepath.Join(mediaDir, "video_a.mp4")
	vidB := filepath.Join(mediaDir, "video_b.mp4")
	_ = os.WriteFile(vidA, []byte("a"), 0o644)
	_ = os.WriteFile(vidB, []byte("b"), 0o644)

	srv.subs.jobMu.Lock()
	srv.subs.job = SubJobState{
		Running:  true,
		Root:     "r1",
		Path:     "video_a.mp4",
		Progress: 42,
		Message:  "AI 翻译第 3/9 段...",
	}
	srv.subs.jobMu.Unlock()

	reqA := httptest.NewRequest(http.MethodGet, "/api/subs?root=r1&path=video_a.mp4&part=0", nil)
	recA := httptest.NewRecorder()
	srv.routes().ServeHTTP(recA, reqA)
	if recA.Code != http.StatusOK {
		t.Fatalf("status A = %d: %s", recA.Code, recA.Body.String())
	}
	var respA struct {
		Job SubJobState `json:"job"`
	}
	if err := json.Unmarshal(recA.Body.Bytes(), &respA); err != nil {
		t.Fatal(err)
	}
	if !respA.Job.Running || respA.Job.Progress != 42 {
		t.Fatalf("matching video should see live job progress, got %+v", respA.Job)
	}

	reqB := httptest.NewRequest(http.MethodGet, "/api/subs?root=r1&path=video_b.mp4&part=0", nil)
	recB := httptest.NewRecorder()
	srv.routes().ServeHTTP(recB, reqB)
	if recB.Code != http.StatusOK {
		t.Fatalf("status B = %d: %s", recB.Code, recB.Body.String())
	}
	var respB struct {
		Job SubJobState `json:"job"`
	}
	if err := json.Unmarshal(recB.Body.Bytes(), &respB); err != nil {
		t.Fatal(err)
	}
	if respB.Job.Running || respB.Job.Progress != -1 {
		t.Fatalf("other video must not inherit running job progress, got %+v", respB.Job)
	}
	if respB.Job.Root != "r1" || respB.Job.Path != "video_b.mp4" {
		t.Fatalf("scoped job should carry queried root/path, got %+v", respB.Job)
	}
}


