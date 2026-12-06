package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

//go:embed ui.html
var dashboardHTML []byte

type AdminRootInfo struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Dir        string `json:"dir"`
	Exists     bool   `json:"exists"`
	VideoCount int    `json:"videoCount"`
}

type AdminClientInfo struct {
	IP         string `json:"ip"`
	SeenAgoSec int64  `json:"seenAgoSec"`
	Connected  bool   `json:"connected"`
}

type AdminNetworkSource struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Host        string `json:"host"`
	Share       string `json:"share,omitempty"`
	Path        string `json:"path,omitempty"`
	Username    string `json:"username,omitempty"`
	HasPassword bool   `json:"hasPassword"`
	HasApiKey   bool   `json:"hasApiKey"`
}

type AdminStatus struct {
	HostName           string               `json:"hostName"`
	Port               int                  `json:"port"`
	DiscoveryPort      int                  `json:"discoveryPort"`
	LanURLs            []string             `json:"lanUrls"`
	FFmpegReady        bool                 `json:"ffmpegReady"`
	FFprobeReady       bool                 `json:"ffprobeReady"`
	TotalVideos        int                  `json:"totalVideos"`
	Roots              []AdminRootInfo      `json:"roots"`
	NetworkSources     []AdminNetworkSource `json:"networkSources"`
	Autostart          bool                 `json:"autostart"`
	AutostartSupported bool                 `json:"autostartSupported"`
	BrowseSupported    bool                 `json:"browseSupported"`
	Client             AdminClientInfo      `json:"client"`
	Logs               []LogEntry           `json:"logs"`
	Subtitles          SubtitleEngineStatus `json:"subtitles"`
	Update             UpdateStatus         `json:"update"`
}

func (s *Server) buildAdminStatus() AdminStatus {
	roots := s.snapshotRoots()
	adminRoots := make([]AdminRootInfo, len(roots))
	total := 0
	for i, r := range roots {
		fi, err := os.Stat(r.Dir)
		exists := err == nil && fi.IsDir()
		vc := 0
		if exists {
			vc = s.cachedCountVideosRecursive(r.Dir)
		}
		total += vc
		adminRoots[i] = AdminRootInfo{
			ID:         r.ID,
			Label:      r.Label,
			Dir:        r.Dir,
			Exists:     exists,
			VideoCount: vc,
		}
	}

	ips := getLocalLANIPs()
	lanURLs := make([]string, 0, len(ips))
	for _, ip := range ips {
		lanURLs = append(lanURLs, fmt.Sprintf("http://%s:%d", ip, s.port))
	}
	if len(lanURLs) == 0 {
		lanURLs = append(lanURLs, fmt.Sprintf("http://127.0.0.1:%d", s.port))
	}

	s.clientMu.RLock()
	cIP := s.lastClientIP
	cSeen := s.lastClientSeen
	s.clientMu.RUnlock()
	var cInfo AdminClientInfo
	if cIP != "" && !cSeen.IsZero() {
		ago := int64(time.Since(cSeen).Seconds())
		if ago < 0 {
			ago = 0
		}
		cInfo = AdminClientInfo{
			IP:         cIP,
			SeenAgoSec: ago,
			Connected:  ago <= 300,
		}
	}

	var subStatus SubtitleEngineStatus
	if s.subs != nil {
		subStatus = s.subs.buildStatus()
	}

	rawNets := s.snapshotNetworkSources()
	adminNets := make([]AdminNetworkSource, len(rawNets))
	for i, n := range rawNets {
		adminNets[i] = AdminNetworkSource{
			ID:          n.ID,
			Kind:        n.Kind,
			Label:       n.Label,
			Host:        n.Host,
			Share:       n.Share,
			Path:        n.Path,
			Username:    n.Username,
			HasPassword: n.Password != "",
			HasApiKey:   n.ApiKey != "",
		}
	}

	var updStatus UpdateStatus
	if s.updater != nil {
		updStatus = s.updater.status()
	} else {
		updStatus = UpdateStatus{CurrentVersion: ServerVersion, State: "idle"}
	}

	return AdminStatus{
		HostName:           s.getHostName(),
		Port:               s.port,
		DiscoveryPort:      13399,
		LanURLs:            lanURLs,
		FFmpegReady:        s.ffmpegPath != "",
		FFprobeReady:       s.ffprobe != "",
		TotalVideos:        total,
		Roots:              adminRoots,
		NetworkSources:     adminNets,
		Autostart:          getAutostartEnabled(),
		AutostartSupported: autostartSupported(),
		BrowseSupported:    browseFolderSupported(),
		Client:             cInfo,
		Logs:               s.snapshotLogs(),
		Subtitles:          subStatus,
		Update:             updStatus,
	}
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(dashboardHTML)
}

func (s *Server) handleAdminStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
}

func (s *Server) handleAdminRoots(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPost:
		var body struct {
			Label string `json:"label"`
			Dir   string `json:"dir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "请求格式错误", http.StatusBadRequest)
			return
		}
		if _, err := s.addRootFolder(body.Label, body.Dir); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" || !s.removeRootFolder(id) {
			http.Error(w, "未找到该目录", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		HostName  *string `json:"hostName"`
		Autostart *bool   `json:"autostart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "请求格式错误", http.StatusBadRequest)
		return
	}
	if body.HostName != nil {
		name := strings.TrimSpace(*body.HostName)
		if name != "" {
			s.rootsMu.Lock()
			s.hostName = name
			s.rootsMu.Unlock()
			s.saveConfig()
			s.addLog("已更新服务端名称为「" + name + "」")
		}
	}
	if body.Autostart != nil && autostartSupported() {
		if err := setAutostartEnabled(*body.Autostart); err != nil {
			http.Error(w, "设置开机自启失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if *body.Autostart {
			s.addLog("已开启 Windows 开机自启")
		} else {
			s.addLog("已关闭 Windows 开机自启")
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
}

func (s *Server) handleAdminBrowse(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	dir, err := pickFolderDialog()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"path": dir})
}

func (s *Server) handleAdminOpenFolder(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	rd, ok := s.getRoot(body.ID)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	openFolderInOS(rd.Dir)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleAdminRescan(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	s.invalidateDirCountCache()
	s.addLog("手动触发媒体库元信息扫描")
	go s.prewarmRoots()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
}

func (s *Server) handleNetworkSources(w http.ResponseWriter, r *http.Request) {
	s.recordClientActivity(r, "net-sources")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"sources": s.snapshotNetworkSources(),
	})
}

func (s *Server) handleAdminNetworkSources(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPost:
		var body NetworkSource
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if _, err := s.addNetworkSource(body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" || !s.removeNetworkSource(id) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.buildAdminStatus())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
