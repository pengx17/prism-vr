//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

func autostartSupported() bool          { return false }
func browseFolderSupported() bool       { return false }
func getAutostartEnabled() bool         { return false }
func setAutostartEnabled(bool) error    { return nil }
func hideCmdWindow(*exec.Cmd)        {}
func attachChildToKillJob(int)       {}
func cleanupOrphanLlamaServers(string) {}
func isUserBusyFullscreen() bool     { return false }
func pickFolderDialog() (string, error) { return "", fmt.Errorf("unsupported on %s", runtime.GOOS) }

func openURLInBrowser(target string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", target).Start()
	} else {
		_ = exec.Command("xdg-open", target).Start()
	}
}

func openFolderInOS(dir string) {
	openURLInBrowser(dir)
}

func runPlatformTray(srv *Server, openOnStart bool) {
	if openOnStart {
		openURLInBrowser(fmt.Sprintf("http://127.0.0.1:%d/", srv.port))
	}
	select {}
}
