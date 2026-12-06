package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ServerVersion     = "0.5.0"
	UpdateManifestURL = "https://prismvr.pages.dev/dl/latest.json"
)

type UpdateStatus struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
	State           string `json:"state"`
	Progress        int    `json:"progress"`
	DownloadURL     string `json:"downloadUrl,omitempty"`
	Size            int64  `json:"size,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	Error           string `json:"error,omitempty"`
	CheckedAt       int64  `json:"checkedAt,omitempty"`
}

type releaseManifest struct {
	Version string `json:"version"`
	Server  struct {
		Filename string `json:"filename"`
		URL      string `json:"url"`
		Size     int64  `json:"size"`
		SHA256   string `json:"sha256"`
	} `json:"server"`
}

type Updater struct {
	srv         *Server
	manifestURL string
	mu          sync.RWMutex
	st          UpdateStatus
	busy        bool
}

func newUpdater(srv *Server) *Updater {
	return &Updater{
		srv:         srv,
		manifestURL: UpdateManifestURL,
		st: UpdateStatus{
			CurrentVersion: ServerVersion,
			State:          "idle",
		},
	}
}

func cleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	_ = os.Remove(exe + ".old")
	_ = os.Remove(exe + ".new")
}

func compareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(s string) [3]int {
	s = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(s), "v"))
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

func (u *Updater) status() UpdateStatus {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.st
}

func (u *Updater) startBackgroundLoop() {
	go func() {
		time.Sleep(8 * time.Second)
		_, _ = u.check(context.Background())
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			_, _ = u.check(context.Background())
		}
	}()
}

func (u *Updater) check(ctx context.Context) (UpdateStatus, error) {
	u.mu.Lock()
	if u.busy {
		st := u.st
		u.mu.Unlock()
		return st, nil
	}
	u.st.State = "checking"
	u.st.Error = ""
	u.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.manifestURL, nil)
	if err != nil {
		return u.failCheck(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return u.failCheck(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return u.failCheck(fmt.Errorf("http %d", resp.StatusCode))
	}
	var m releaseManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&m); err != nil {
		return u.failCheck(err)
	}

	avail := m.Version != "" && compareSemver(m.Version, ServerVersion) > 0 && m.Server.URL != ""
	u.mu.Lock()
	u.st.CurrentVersion = ServerVersion
	u.st.LatestVersion = m.Version
	u.st.UpdateAvailable = avail
	u.st.DownloadURL = m.Server.URL
	u.st.Size = m.Server.Size
	u.st.SHA256 = strings.ToLower(strings.TrimSpace(m.Server.SHA256))
	u.st.Error = ""
	u.st.Progress = 0
	u.st.CheckedAt = time.Now().Unix()
	if avail {
		u.st.State = "available"
	} else {
		u.st.State = "up_to_date"
	}
	out := u.st
	u.mu.Unlock()
	return out, nil
}

func (u *Updater) failCheck(err error) (UpdateStatus, error) {
	u.mu.Lock()
	u.st.State = "error"
	u.st.Error = err.Error()
	u.st.CheckedAt = time.Now().Unix()
	out := u.st
	u.mu.Unlock()
	return out, err
}

func (u *Updater) downloadAndVerify(ctx context.Context, dstPath string) error {
	u.mu.RLock()
	dlURL := u.st.DownloadURL
	wantHash := u.st.SHA256
	wantSize := u.st.Size
	u.mu.RUnlock()

	if dlURL == "" || wantHash == "" {
		return fmt.Errorf("missing update metadata")
	}

	cctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download http %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = wantSize
	}

	tmp := dstPath + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	buf := make([]byte, 32*1024)
	var written int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				_ = os.Remove(tmp)
				return werr
			}
			_, _ = h.Write(buf[:n])
			written += int64(n)
			if total > 0 {
				pct := int(written * 100 / total)
				if pct > 99 {
					pct = 99
				}
				u.mu.Lock()
				u.st.Progress = pct
				u.mu.Unlock()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	u.mu.Lock()
	u.st.State = "verifying"
	u.st.Progress = 100
	u.mu.Unlock()

	gotHash := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotHash, wantHash) {
		_ = os.Remove(tmp)
		return fmt.Errorf("sha256 mismatch: got %s, want %s", gotHash[:12], wantHash[:12])
	}
	return os.Rename(tmp, dstPath)
}

func (u *Updater) startApply() (UpdateStatus, error) {
	u.mu.Lock()
	if u.busy {
		st := u.st
		u.mu.Unlock()
		return st, nil
	}
	if !u.st.UpdateAvailable || u.st.DownloadURL == "" || u.st.SHA256 == "" {
		st := u.st
		u.mu.Unlock()
		return st, fmt.Errorf("no update available")
	}
	u.busy = true
	u.st.State = "downloading"
	u.st.Progress = 0
	u.st.Error = ""
	latest := u.st.LatestVersion
	st := u.st
	u.mu.Unlock()

	go func() {
		defer func() {
			u.mu.Lock()
			u.busy = false
			u.mu.Unlock()
		}()
		exe, err := os.Executable()
		if err != nil {
			u.failApply(err)
			return
		}
		newPath := exe + ".new"
		if err := u.downloadAndVerify(context.Background(), newPath); err != nil {
			u.failApply(err)
			return
		}
		oldPath := exe + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(exe, oldPath); err != nil {
			_ = os.Remove(newPath)
			u.failApply(err)
			return
		}
		if err := os.Rename(newPath, exe); err != nil {
			_ = os.Rename(oldPath, exe)
			u.failApply(err)
			return
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(exe, 0o755)
		}
		u.mu.Lock()
		u.st.State = "restarting"
		u.mu.Unlock()
		if u.srv != nil {
			u.srv.addLog(fmt.Sprintf("已更新到 v%s，正在重启服务", latest))
		}
		time.Sleep(500 * time.Millisecond)
		cmd := exec.Command(exe)
		hideCmdWindow(cmd)
		_ = cmd.Start()
		os.Exit(0)
	}()

	return st, nil
}

func (u *Updater) failApply(err error) {
	u.mu.Lock()
	u.st.State = "error"
	u.st.Error = err.Error()
	u.mu.Unlock()
}

func (s *Server) handleAdminUpdate(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "localhost only", http.StatusForbidden)
		return
	}
	if s.updater == nil {
		s.updater = newUpdater(s)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(s.updater.status())
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Action == "apply" {
		st, err := s.updater.startApply()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(st)
		return
	}
	st, _ := s.updater.check(r.Context())
	_ = json.NewEncoder(w).Encode(st)
}
