package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanDisplayName(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"[8K-VR180]_[SBS]_Kyoto_Night_Walk_60fps_HEVC.mp4", "Kyoto Night Walk"},
		{"【高清VR】东京铁塔_180_LR_8K_10bit.mkv", "东京铁塔"},
		{"Swiss.Alps.Drone.2160p.WEB-DL.x265.mp4", "Swiss Alps Drone"},
		{"VR180_8K_SBS.mp4", "VR180 8K SBS"},
		{"Demo-Movie_Part1_180_SBS.mp4", "Demo-Movie Part1"},
	}
	for _, tc := range cases {
		got := cleanDisplayName(tc.raw)
		if got != tc.want {
			t.Errorf("cleanDisplayName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestListMergesMultiPartAndSingleVideoFolders(t *testing.T) {
	rootDir := t.TempDir()
	mustWrite := func(rel string) {
		full := filepath.Join(rootDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fake"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("Iceland_Trip_8K_180_SBS/Iceland_Part2.mp4")
	mustWrite("Iceland_Trip_8K_180_SBS/Iceland_Part1.mp4")
	mustWrite("Iceland_Trip_8K_180_SBS/Iceland_Part3.mp4")
	mustWrite("Nordic_8K/Nordic-101_1_8K.mp4")
	mustWrite("Nordic_8K/Nordic-101_2_8K.mp4")
	mustWrite("Single_Wrapper/Alps_VR180_8K_SBS.mp4")
	mustWrite("Mixed_Collection/Alpha_180_SBS.mp4")
	mustWrite("Mixed_Collection/Beta_180_SBS.mp4")

	srv := &Server{
		roots:    []RootDef{{ID: "r", Label: "R", Dir: rootDir}},
		rootMap:  map[string]RootDef{"r": {ID: "r", Label: "R", Dir: rootDir}},
		dataDir:  t.TempDir(),
		thumbDir: t.TempDir(),
		meta:     make(map[string]VideoMeta),
		state:    make(map[string]VideoState),
		thumbSem: make(chan struct{}, 1),
		probeSem: make(chan struct{}, 1),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/list?root=r", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	byRel := make(map[string]Entry)
	for _, e := range resp.Entries {
		byRel[e.RelPath] = e
	}

	mp, ok := byRel["Iceland_Trip_8K_180_SBS/Iceland_Part1.mp4"]
	if !ok {
		t.Fatalf("multi-part folder did not merge: %+v", resp.Entries)
	}
	if mp.IsDir || mp.Parts != 3 || mp.Name != "Iceland Trip" {
		t.Errorf("multi-part entry = %+v, want non-dir Parts=3 Name='Iceland Trip'", mp)
	}
	if len(mp.PartPaths) != 3 ||
		mp.PartPaths[0] != "Iceland_Trip_8K_180_SBS/Iceland_Part1.mp4" ||
		mp.PartPaths[1] != "Iceland_Trip_8K_180_SBS/Iceland_Part2.mp4" ||
		mp.PartPaths[2] != "Iceland_Trip_8K_180_SBS/Iceland_Part3.mp4" {
		t.Errorf("partPaths order = %v", mp.PartPaths)
	}
	if mp.Projection != "vr180_sbs" {
		t.Errorf("multi-part projection = %q, want vr180_sbs", mp.Projection)
	}

	sv, ok := byRel["Single_Wrapper/Alps_VR180_8K_SBS.mp4"]
	if !ok || sv.IsDir || sv.Parts != 1 {
		t.Errorf("single-video folder did not unwrap cleanly: %+v", sv)
	}

	nd, ok := byRel["Nordic_8K/Nordic-101_1_8K.mp4"]
	if !ok || nd.IsDir || nd.Parts != 2 {
		t.Errorf("trailing-quality multi-part folder did not merge: %+v", nd)
	}

	col, ok := byRel["Mixed_Collection"]
	if !ok || !col.IsDir {
		t.Errorf("unrelated collection folder should remain a directory: %+v", col)
	}
}

func TestRecentFiltersAndOrdersAcrossRoots(t *testing.T) {
	r1 := t.TempDir()
	r2 := t.TempDir()
	mustTouch := func(dir, rel string) {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustTouch(r1, "A_180_SBS.mp4")
	mustTouch(r1, "TooShort.mp4")
	mustTouch(r1, "Finished.mp4")
	mustTouch(r2, "Series/Ep1.mp4")
	mustTouch(r2, "Series/Ep2.mp4")
	mustTouch(r2, "Older.mp4")

	srv := &Server{
		roots: []RootDef{
			{ID: "r1", Label: "R1", Dir: r1},
			{ID: "r2", Label: "R2", Dir: r2},
		},
		rootMap: map[string]RootDef{
			"r1": {ID: "r1", Label: "R1", Dir: r1},
			"r2": {ID: "r2", Label: "R2", Dir: r2},
		},
		dataDir:  t.TempDir(),
		thumbDir: t.TempDir(),
		meta:     make(map[string]VideoMeta),
		state: map[string]VideoState{
			"r1/A_180_SBS.mp4": {ProgressMs: 600_000, DurationMs: 3_600_000, UpdatedAt: 200},
			"r1/TooShort.mp4":  {ProgressMs: 5_000, DurationMs: 3_600_000, UpdatedAt: 999},
			"r1/Finished.mp4":  {ProgressMs: 3_500_000, DurationMs: 3_600_000, UpdatedAt: 998},
			"r1/Deleted.mp4":   {ProgressMs: 300_000, DurationMs: 3_600_000, UpdatedAt: 997},
			"r2/Series/Ep1.mp4": {ProgressMs: 120_000, DurationMs: 1_800_000, UpdatedAt: 300},
			"r2/Older.mp4":      {ProgressMs: 180_000, DurationMs: 1_800_000, UpdatedAt: 100},
		},
		thumbSem: make(chan struct{}, 1),
		probeSem: make(chan struct{}, 1),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/recent?limit=3", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp struct {
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Entries) != 3 {
		t.Fatalf("len(recent) = %d, want 3: %+v", len(resp.Entries), resp.Entries)
	}
	if resp.Entries[0].RootID != "r2" || resp.Entries[0].Parts != 2 || !strings.HasSuffix(resp.Entries[0].RelPath, "Series/Ep1.mp4") {
		t.Errorf("recent[0] = %+v, want r2 Series 2 parts", resp.Entries[0])
	}
	if resp.Entries[1].RootID != "r1" || resp.Entries[1].RelPath != "A_180_SBS.mp4" {
		t.Errorf("recent[1] = %+v, want r1 A_180_SBS.mp4", resp.Entries[1])
	}
	if resp.Entries[2].RootID != "r2" || resp.Entries[2].RelPath != "Older.mp4" {
		t.Errorf("recent[2] = %+v, want r2 Older.mp4", resp.Entries[2])
	}
}

func TestFlatListAllRootsAndNonEmptyFolderCounts(t *testing.T) {
	r1 := t.TempDir()
	r2 := t.TempDir()
	mustWrite := func(root, rel string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("v"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(r1, "Top_180_SBS.mp4")
	mustWrite(r1, "Pack/SubA/Film1_180_SBS.mp4")
	mustWrite(r1, "Pack/SubA/Film2_180_SBS.mp4")
	mustWrite(r1, "Pack/MultiPart/Clip_Part1.mp4")
	mustWrite(r1, "Pack/MultiPart/Clip_Part2.mp4")
	if err := os.MkdirAll(filepath.Join(r1, "EmptyDir", "NestedEmpty"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(r1, "DocsOnly/readme.txt")
	mustWrite(r2, "Movie_2D.mkv")

	srv := &Server{
		roots: []RootDef{
			{ID: "r1", Label: "R1", Dir: r1},
			{ID: "r2", Label: "R2", Dir: r2},
		},
		rootMap: map[string]RootDef{
			"r1": {ID: "r1", Label: "R1", Dir: r1},
			"r2": {ID: "r2", Label: "R2", Dir: r2},
		},
		dataDir:  t.TempDir(),
		thumbDir: t.TempDir(),
		meta:     make(map[string]VideoMeta),
		state:    make(map[string]VideoState),
		thumbSem: make(chan struct{}, 1),
		probeSem: make(chan struct{}, 1),
	}

	recPing := httptest.NewRecorder()
	srv.routes().ServeHTTP(recPing, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	var pingResp struct {
		Roots []RootDef `json:"roots"`
	}
	if err := json.Unmarshal(recPing.Body.Bytes(), &pingResp); err != nil {
		t.Fatal(err)
	}
	if len(pingResp.Roots) != 2 || pingResp.Roots[0].VideoCount != 4 || pingResp.Roots[1].VideoCount != 1 {
		t.Fatalf("ping counts = %+v, want [4, 1]", pingResp.Roots)
	}

	recFolder := httptest.NewRecorder()
	srv.routes().ServeHTTP(recFolder, httptest.NewRequest(http.MethodGet, "/api/list?root=r1&mode=folder", nil))
	var folderResp struct {
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(recFolder.Body.Bytes(), &folderResp); err != nil {
		t.Fatal(err)
	}
	if len(folderResp.Entries) != 2 {
		t.Fatalf("folder entries = %d (%+v), want 2 (Pack + Top, empty dirs filtered)", len(folderResp.Entries), folderResp.Entries)
	}
	if !folderResp.Entries[0].IsDir || folderResp.Entries[0].Name != "Pack" || folderResp.Entries[0].VideoCount != 3 {
		t.Errorf("folder[0] = %+v, want Pack dir with VideoCount=3", folderResp.Entries[0])
	}

	recAll := httptest.NewRecorder()
	srv.routes().ServeHTTP(recAll, httptest.NewRequest(http.MethodGet, "/api/list?root=all&mode=flat", nil))
	var allResp struct {
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(recAll.Body.Bytes(), &allResp); err != nil {
		t.Fatal(err)
	}
	if len(allResp.Entries) != 5 {
		t.Fatalf("all flat entries = %d, want 5: %+v", len(allResp.Entries), allResp.Entries)
	}
	for _, e := range allResp.Entries {
		if e.IsDir {
			t.Errorf("flat mode returned directory: %+v", e)
		}
	}
}

func TestAdminDashboardAndRootManagement(t *testing.T) {
	extraDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(extraDir, "Demo_180_SBS.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		roots:    []RootDef{},
		rootMap:  map[string]RootDef{},
		dataDir:  t.TempDir(),
		thumbDir: t.TempDir(),
		hostName: "TestPC",
		port:     1339,
		meta:     make(map[string]VideoMeta),
		state:    make(map[string]VideoState),
		thumbSem: make(chan struct{}, 1),
		probeSem: make(chan struct{}, 1),
	}

	reqRemote := httptest.NewRequest(http.MethodGet, "/api/admin/status", nil)
	reqRemote.RemoteAddr = "192.168.1.99:51234"
	recRemote := httptest.NewRecorder()
	srv.routes().ServeHTTP(recRemote, reqRemote)
	if recRemote.Code != http.StatusForbidden {
		t.Fatalf("remote admin status = %d, want 403", recRemote.Code)
	}

	body, _ := json.Marshal(map[string]string{"label": "VR Pack", "dir": extraDir})
	reqAdd := httptest.NewRequest(http.MethodPost, "/api/admin/roots", strings.NewReader(string(body)))
	reqAdd.RemoteAddr = "127.0.0.1:54321"
	recAdd := httptest.NewRecorder()
	srv.routes().ServeHTTP(recAdd, reqAdd)
	if recAdd.Code != http.StatusOK {
		t.Fatalf("add root status = %d, body = %s", recAdd.Code, recAdd.Body.String())
	}
	var st AdminStatus
	if err := json.Unmarshal(recAdd.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Roots) != 1 || st.Roots[0].VideoCount != 1 || st.TotalVideos != 1 {
		t.Fatalf("unexpected admin status after add: %+v", st)
	}

	reqDel := httptest.NewRequest(http.MethodDelete, "/api/admin/roots?id="+st.Roots[0].ID, nil)
	reqDel.RemoteAddr = "127.0.0.1:54321"
	recDel := httptest.NewRecorder()
	srv.routes().ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("del root status = %d", recDel.Code)
	}
	if len(srv.snapshotRoots()) != 0 {
		t.Fatalf("expected 0 roots after delete")
	}

	reqHome := httptest.NewRequest(http.MethodGet, "/", nil)
	recHome := httptest.NewRecorder()
	srv.routes().ServeHTTP(recHome, reqHome)
	if recHome.Code != http.StatusOK || !strings.Contains(recHome.Body.String(), "PrismVR Server") {
		t.Fatalf("dashboard HTML failed: code=%d", recHome.Code)
	}
}
