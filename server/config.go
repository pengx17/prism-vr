package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type FolderConfig struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Dir   string `json:"dir"`
}

type SubtitleConfig struct {
	ASREngine        string `json:"asrEngine"`
	WhisperBin       string `json:"whisperBin,omitempty"`
	WhisperModel     string `json:"whisperModel"`
	VADModel         string `json:"vadModel"`
	SourceLang       string `json:"sourceLang"`
	ASRApiURL        string `json:"asrApiUrl,omitempty"`
	ASRApiKey        string `json:"asrApiKey,omitempty"`
	ASRApiModel      string `json:"asrApiModel,omitempty"`
	TranslateEnabled bool   `json:"translateEnabled"`
	TranslateMode    string `json:"translateMode"`
	LlamaBin         string `json:"llamaBin,omitempty"`
	LlamaModel       string `json:"llamaModel"`
	TranslateURL     string `json:"translateUrl,omitempty"`
	TranslateKey     string `json:"translateKey,omitempty"`
	TranslateModel    string `json:"translateModel,omitempty"`
	TargetLang        string `json:"targetLang"`
	AutoPregen        *bool  `json:"autoPregen,omitempty"`
	PauseOnFullscreen *bool  `json:"pauseOnFullscreen,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func (c SubtitleConfig) autoPregenEnabled() bool {
	return c.AutoPregen != nil && *c.AutoPregen
}

func (c SubtitleConfig) pauseOnFullscreenEnabled() bool {
	if c.PauseOnFullscreen == nil {
		return true
	}
	return *c.PauseOnFullscreen
}

func defaultSubtitleConfig() SubtitleConfig {
	return SubtitleConfig{
		ASREngine:         "whisper_cpp",
		WhisperModel:      "ggml-large-v3-q5_0.bin",
		VADModel:          "ggml-silero-v6.2.0.bin",
		SourceLang:        "ja",
		ASRApiModel:       "whisper-1",
		TranslateEnabled:  true,
		TranslateMode:     "local_llama",
		LlamaModel:        "Qwen3-8B-Q4_K_M.gguf",
		TargetLang:        "zh-CN",
		AutoPregen:        boolPtr(false),
		PauseOnFullscreen: boolPtr(true),
	}
}

func normalizeSubtitleConfig(c SubtitleConfig) SubtitleConfig {
	def := defaultSubtitleConfig()
	if c.ASREngine != "whisper_cpp" && c.ASREngine != "openai_http" {
		c.ASREngine = def.ASREngine
	}
	if strings.TrimSpace(c.WhisperModel) == "" {
		c.WhisperModel = def.WhisperModel
	}
	if strings.TrimSpace(c.VADModel) == "" {
		c.VADModel = def.VADModel
	}
	if strings.TrimSpace(c.SourceLang) == "" {
		c.SourceLang = def.SourceLang
	}
	if strings.TrimSpace(c.ASRApiModel) == "" {
		c.ASRApiModel = def.ASRApiModel
	}
	if c.TranslateMode != "local_llama" && c.TranslateMode != "openai_http" {
		c.TranslateMode = def.TranslateMode
	}
	if strings.TrimSpace(c.LlamaModel) == "" {
		c.LlamaModel = def.LlamaModel
	}
	if strings.TrimSpace(c.TargetLang) == "" {
		c.TargetLang = def.TargetLang
	}
	c.WhisperBin = strings.TrimSpace(c.WhisperBin)
	c.LlamaBin = strings.TrimSpace(c.LlamaBin)
	c.ASRApiURL = strings.TrimRight(strings.TrimSpace(c.ASRApiURL), "/")
	c.ASRApiKey = strings.TrimSpace(c.ASRApiKey)
	c.TranslateURL = strings.TrimRight(strings.TrimSpace(c.TranslateURL), "/")
	c.TranslateKey = strings.TrimSpace(c.TranslateKey)
	c.TranslateModel = strings.TrimSpace(c.TranslateModel)
	if c.AutoPregen == nil {
		c.AutoPregen = boolPtr(false)
	}
	if c.PauseOnFullscreen == nil {
		c.PauseOnFullscreen = boolPtr(true)
	}
	return c
}

type NetworkSource struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Host     string `json:"host"`
	Share    string `json:"share,omitempty"`
	Path     string `json:"path,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	ApiKey   string `json:"apiKey,omitempty"`
}

type ServerConfig struct {
	HostName       string          `json:"hostName"`
	Roots          []FolderConfig  `json:"roots"`
	Subtitles      *SubtitleConfig `json:"subtitles,omitempty"`
	NetworkSources []NetworkSource `json:"networkSources,omitempty"`
}

type LogEntry struct {
	Time string `json:"time"`
	Msg  string `json:"msg"`
}

func defaultFolderConfigs() []FolderConfig {
	home, _ := os.UserHomeDir()
	candidates := []FolderConfig{
		{ID: "downloads", Label: "Downloads", Dir: filepath.Join(home, "Downloads")},
		{ID: "videos", Label: "Videos", Dir: filepath.Join(home, "Videos")},
		{ID: "movies", Label: "Movies", Dir: filepath.Join(home, "Movies")},
	}
	var out []FolderConfig
	seen := make(map[string]bool)
	for _, c := range candidates {
		cleanDir := filepath.Clean(c.Dir)
		key := strings.ToLower(cleanDir)
		if seen[key] {
			continue
		}
		if fi, err := os.Stat(cleanDir); err == nil && fi.IsDir() {
			c.Dir = cleanDir
			out = append(out, c)
			seen[key] = true
		}
	}
	return out
}

func (s *Server) configPath() string {
	return filepath.Join(s.dataDir, "config.json")
}

func (s *Server) loadOrInitConfig(flagName string) {
	defaultName := flagName
	if defaultName == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			defaultName = hn
		} else {
			defaultName = "PrismVR-PC"
		}
	}

	var cfg ServerConfig
	if b, err := os.ReadFile(s.configPath()); err == nil {
		if json.Unmarshal(b, &cfg) == nil && len(cfg.Roots) > 0 {
			if cfg.HostName == "" {
				cfg.HostName = defaultName
			}
			if cfg.Subtitles == nil {
				def := defaultSubtitleConfig()
				cfg.Subtitles = &def
			}
			s.applyConfig(cfg, false)
			return
		}
	}

	defSubs := defaultSubtitleConfig()
	cfg = ServerConfig{
		HostName:  defaultName,
		Roots:     defaultFolderConfigs(),
		Subtitles: &defSubs,
	}
	s.applyConfig(cfg, true)
}

func (s *Server) applyConfig(cfg ServerConfig, save bool) {
	roots := make([]RootDef, 0, len(cfg.Roots))
	rootMap := make(map[string]RootDef, len(cfg.Roots))
	for _, fc := range cfg.Roots {
		id := strings.TrimSpace(fc.ID)
		dir := filepath.Clean(strings.TrimSpace(fc.Dir))
		if id == "" || dir == "" || dir == "." {
			continue
		}
		label := strings.TrimSpace(fc.Label)
		if label == "" {
			label = filepath.Base(dir)
		}
		rd := RootDef{ID: id, Label: label, Dir: dir}
		roots = append(roots, rd)
		rootMap[id] = rd
	}

	subCfg := defaultSubtitleConfig()
	if cfg.Subtitles != nil {
		subCfg = normalizeSubtitleConfig(*cfg.Subtitles)
	}

	s.rootsMu.Lock()
	if strings.TrimSpace(cfg.HostName) != "" {
		s.hostName = strings.TrimSpace(cfg.HostName)
	}
	s.roots = roots
	s.rootMap = rootMap
	s.subCfg = subCfg
	s.netSources = make([]NetworkSource, len(cfg.NetworkSources))
	copy(s.netSources, cfg.NetworkSources)
	s.rootsMu.Unlock()

	if save {
		s.saveConfig()
	}
}

func (s *Server) saveConfig() {
	s.rootsMu.RLock()
	subCopy := s.subCfg
	netCopy := make([]NetworkSource, len(s.netSources))
	copy(netCopy, s.netSources)
	cfg := ServerConfig{
		HostName:       s.hostName,
		Roots:          make([]FolderConfig, len(s.roots)),
		Subtitles:      &subCopy,
		NetworkSources: netCopy,
	}
	for i, r := range s.roots {
		cfg.Roots[i] = FolderConfig{ID: r.ID, Label: r.Label, Dir: r.Dir}
	}
	s.rootsMu.RUnlock()

	if b, err := json.MarshalIndent(cfg, "", "  "); err == nil {
		_ = os.WriteFile(s.configPath(), b, 0o644)
	}
}

func (s *Server) snapshotNetworkSources() []NetworkSource {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	out := make([]NetworkSource, len(s.netSources))
	copy(out, s.netSources)
	return out
}

func (s *Server) addNetworkSource(ns NetworkSource) (NetworkSource, error) {
	ns.Kind = strings.ToLower(strings.TrimSpace(ns.Kind))
	if ns.Kind != "smb" && ns.Kind != "webdav" && ns.Kind != "jellyfin" && ns.Kind != "emby" {
		return NetworkSource{}, fmt.Errorf("unsupported protocol: %s", ns.Kind)
	}
	ns.Host = strings.TrimSpace(ns.Host)
	if ns.Host == "" {
		return NetworkSource{}, fmt.Errorf("host or URL is required")
	}
	ns.Share = strings.Trim(strings.TrimSpace(ns.Share), `/\`)
	ns.Path = strings.Trim(strings.TrimSpace(ns.Path), `/\`)
	ns.Label = strings.TrimSpace(ns.Label)
	if ns.Label == "" {
		if ns.Kind == "smb" && ns.Share != "" {
			ns.Label = ns.Host + "/" + ns.Share
		} else {
			ns.Label = strings.ToUpper(ns.Kind) + " · " + ns.Host
		}
	}
	ns.ID = fmt.Sprintf("net_%s_%d", ns.Kind, time.Now().UnixNano()%1_000_000)

	s.rootsMu.Lock()
	s.netSources = append(s.netSources, ns)
	s.rootsMu.Unlock()
	s.saveConfig()
	s.addLog(fmt.Sprintf("已添加网络源 [%s] %s", strings.ToUpper(ns.Kind), ns.Label))
	return ns, nil
}

func (s *Server) removeNetworkSource(id string) bool {
	s.rootsMu.Lock()
	idx := -1
	var removed NetworkSource
	for i, n := range s.netSources {
		if n.ID == id {
			idx = i
			removed = n
			break
		}
	}
	if idx < 0 {
		s.rootsMu.Unlock()
		return false
	}
	s.netSources = append(s.netSources[:idx], s.netSources[idx+1:]...)
	s.rootsMu.Unlock()
	s.saveConfig()
	s.addLog(fmt.Sprintf("已移除网络源 [%s] %s", strings.ToUpper(removed.Kind), removed.Label))
	return true
}

func (s *Server) getSubtitleConfig() SubtitleConfig {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	return normalizeSubtitleConfig(s.subCfg)
}

func (s *Server) updateSubtitleConfig(next SubtitleConfig) SubtitleConfig {
	s.rootsMu.Lock()
	cur := normalizeSubtitleConfig(s.subCfg)
	if next.ASRApiKey == "" {
		next.ASRApiKey = cur.ASRApiKey
	} else if next.ASRApiKey == "__CLEAR__" {
		next.ASRApiKey = ""
	}
	if next.TranslateKey == "" {
		next.TranslateKey = cur.TranslateKey
	} else if next.TranslateKey == "__CLEAR__" {
		next.TranslateKey = ""
	}
	if next.AutoPregen == nil {
		next.AutoPregen = cur.AutoPregen
	}
	if next.PauseOnFullscreen == nil {
		next.PauseOnFullscreen = cur.PauseOnFullscreen
	}
	norm := normalizeSubtitleConfig(next)
	s.subCfg = norm
	s.rootsMu.Unlock()
	s.saveConfig()
	return norm
}

func (s *Server) snapshotRoots() []RootDef {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	out := make([]RootDef, len(s.roots))
	copy(out, s.roots)
	return out
}

func (s *Server) getRoot(id string) (RootDef, bool) {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	rd, ok := s.rootMap[id]
	return rd, ok
}

func (s *Server) getHostName() string {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	return s.hostName
}

func (s *Server) makeUniqueRootID(label string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '_' {
			if b.Len() > 0 && b.String()[b.Len()-1] != '_' {
				b.WriteByte('_')
			}
		}
	}
	base := strings.Trim(b.String(), "_")
	if base == "" || base == "all" || base == "recent" || base == "local" {
		base = "folder"
	}
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	if _, exists := s.rootMap[base]; !exists {
		return base
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if _, exists := s.rootMap[cand]; !exists {
			return cand
		}
	}
	return fmt.Sprintf("folder_%d", time.Now().Unix())
}

func (s *Server) addRootFolder(label, dir string) (RootDef, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return RootDef{}, fmt.Errorf("目录路径不能为空")
	}
	fi, err := os.Stat(cleanDir)
	if err != nil || !fi.IsDir() {
		return RootDef{}, fmt.Errorf("目录不存在或无法访问")
	}
	if strings.TrimSpace(label) == "" {
		label = filepath.Base(cleanDir)
		if label == "" || label == "." || label == string(filepath.Separator) {
			label = cleanDir
		}
	}

	s.rootsMu.RLock()
	for _, r := range s.roots {
		if strings.EqualFold(filepath.Clean(r.Dir), cleanDir) {
			s.rootsMu.RUnlock()
			return RootDef{}, fmt.Errorf("该目录已经在媒体库中")
		}
	}
	s.rootsMu.RUnlock()

	id := s.makeUniqueRootID(label)
	rd := RootDef{ID: id, Label: strings.TrimSpace(label), Dir: cleanDir}

	s.rootsMu.Lock()
	s.roots = append(s.roots, rd)
	s.rootMap[id] = rd
	s.rootsMu.Unlock()

	s.saveConfig()
	s.addLog(fmt.Sprintf("已添加目录「%s」(%s)", rd.Label, rd.Dir))
	go s.prewarmRoots()
	return rd, nil
}

func (s *Server) removeRootFolder(id string) bool {
	s.rootsMu.Lock()
	idx := -1
	var removed RootDef
	for i, r := range s.roots {
		if r.ID == id {
			idx = i
			removed = r
			break
		}
	}
	if idx < 0 {
		s.rootsMu.Unlock()
		return false
	}
	s.roots = append(s.roots[:idx], s.roots[idx+1:]...)
	delete(s.rootMap, id)
	s.rootsMu.Unlock()

	s.saveConfig()
	s.addLog(fmt.Sprintf("已移除目录「%s」", removed.Label))
	return true
}

func (s *Server) recordClientActivity(r *http.Request, action string) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if isLoopbackIP(host) {
		return
	}
	now := time.Now()
	s.clientMu.Lock()
	firstOrNew := s.lastClientIP != host || now.Sub(s.lastClientSeen) > 5*time.Minute
	s.lastClientIP = host
	s.lastClientSeen = now
	s.clientMu.Unlock()
	if firstOrNew {
		s.addLog(fmt.Sprintf("Quest 头显已连接 (%s · %s)", host, action))
	}
}

func (s *Server) addLog(msg string) {
	entry := LogEntry{
		Time: time.Now().Format("15:04:05"),
		Msg:  msg,
	}
	s.logMu.Lock()
	s.logs = append(s.logs, entry)
	if len(s.logs) > 60 {
		s.logs = s.logs[len(s.logs)-60:]
	}
	s.logMu.Unlock()
}

func (s *Server) snapshotLogs() []LogEntry {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	out := make([]LogEntry, len(s.logs))
	copy(out, s.logs)
	return out
}

func isLoopbackIP(host string) bool {
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return isLoopbackIP(host)
}

func getLocalLANIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	type cand struct {
		ip   string
		prio int
	}
	var cands []cand
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		lname := strings.ToLower(iface.Name)
		isVirtual := strings.Contains(lname, "wsl") ||
			strings.Contains(lname, "vethernet") ||
			strings.Contains(lname, "docker") ||
			strings.Contains(lname, "hyper-v") ||
			strings.Contains(lname, "tailscale") ||
			strings.Contains(lname, "zerotier") ||
			strings.Contains(lname, "vmware") ||
			strings.Contains(lname, "virtualbox")
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			prio := 2
			if ip4[0] == 192 && ip4[1] == 168 {
				prio = 0
			} else if ip4[0] == 10 {
				prio = 1
			}
			if isVirtual {
				prio += 10
			}
			cands = append(cands, cand{ip: ip4.String(), prio: prio})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].prio != cands[j].prio {
			return cands[i].prio < cands[j].prio
		}
		return cands[i].ip < cands[j].ip
	})
	seen := make(map[string]bool)
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		if !seen[c.ip] {
			seen[c.ip] = true
			out = append(out, c.ip)
		}
	}
	return out
}
