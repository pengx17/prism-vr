package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if cleaned[2].EndMs-cleaned[2].StartMs != 7500 {
		t.Fatalf("expected runaway duration clamped to 7500ms, got %d", cleaned[2].EndMs-cleaned[2].StartMs)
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
	res := sm.translateCuesOpenAI(context.Background(), mockLLM.URL+"/v1", "", "test", "ja", "zh-CN", cues)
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
