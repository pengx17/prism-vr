//go:build windows

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmUser        = 0x0400
	wmTrayIcon    = wmUser + 1
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfChecked   = 0x00000008
	mfUnchecked = 0x00000000

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	cmdOpenUI    = 1001
	cmdAutostart = 1002
	cmdRescan    = 1003
	cmdQuit      = 1004

	hkeyCurrentUser = uintptr(0x80000001)
	keyRead         = 0x20019
	keySetValue     = 0x0002
	regSZ           = 1
)

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")

	procGetModuleHandleW             = modKernel32.NewProc("GetModuleHandleW")
	procGetUserDefaultUILanguage     = modKernel32.NewProc("GetUserDefaultUILanguage")
	procCreateJobObjectW             = modKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject      = modKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject     = modKernel32.NewProc("AssignProcessToJobObject")
	procOpenProcess                  = modKernel32.NewProc("OpenProcess")
	procTerminateProcess             = modKernel32.NewProc("TerminateProcess")
	procCloseHandle                  = modKernel32.NewProc("CloseHandle")
	procCreateToolhelp32Snapshot     = modKernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW              = modKernel32.NewProc("Process32FirstW")
	procProcess32NextW               = modKernel32.NewProc("Process32NextW")
	procQueryFullProcessImageNameW   = modKernel32.NewProc("QueryFullProcessImageNameW")
	procRegisterClassExW         = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW          = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW           = modUser32.NewProc("DefWindowProcW")
	procGetMessageW              = modUser32.NewProc("GetMessageW")
	procTranslateMessage         = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW         = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage          = modUser32.NewProc("PostQuitMessage")
	procDestroyWindow            = modUser32.NewProc("DestroyWindow")
	procCreatePopupMenu          = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW              = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu           = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu              = modUser32.NewProc("DestroyMenu")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procGetCursorPos             = modUser32.NewProc("GetCursorPos")
	procPostMessageW             = modUser32.NewProc("PostMessageW")
	procCreateIconFromResourceEx = modUser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = modUser32.NewProc("DestroyIcon")

	procShellNotifyIconW             = modShell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW                = modShell32.NewProc("ShellExecuteW")
	procSHQueryUserNotificationState = modShell32.NewProc("SHQueryUserNotificationState")

	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = modAdvapi32.NewProc("RegDeleteValueW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type point struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
}

const runRegSubkey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runRegValueName = "PrismVRServer"

func autostartSupported() bool    { return true }
func browseFolderSupported() bool { return true }

func hideCmdWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}
}

type jobObjectBasicLimitInfo struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	_                       uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	_                       uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInfo
	IoInfo                [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

var (
	childJobOnce sync.Once
	childJobH    uintptr
)

func attachChildToKillJob(pid int) {
	if pid <= 0 {
		return
	}
	childJobOnce.Do(func() {
		h, _, _ := procCreateJobObjectW.Call(0, 0)
		if h == 0 {
			return
		}
		var info jobObjectExtendedLimitInfo
		info.BasicLimitInformation.LimitFlags = 0x00002000
		ok, _, _ := procSetInformationJobObject.Call(h, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
		if ok == 0 {
			_, _, _ = procCloseHandle.Call(h)
			return
		}
		childJobH = h
	})
	if childJobH == 0 {
		return
	}
	const processSetQuota = 0x0100
	const processTerminate = 0x0001
	ph, _, _ := procOpenProcess.Call(processSetQuota|processTerminate, 0, uintptr(pid))
	if ph == 0 {
		return
	}
	defer procCloseHandle.Call(ph)
	_, _, _ = procAssignProcessToJobObject.Call(childJobH, ph)
}

type processEntry32W struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

func cleanupOrphanLlamaServers(dataDir string) {
	wantExe := strings.ToLower(filepath.Clean(filepath.Join(dataDir, "engines", "llama-cpp", "llama-server.exe")))
	snap, _, _ := procCreateToolhelp32Snapshot.Call(0x00000002, 0)
	if snap == 0 || snap == ^uintptr(0) {
		return
	}
	defer procCloseHandle.Call(snap)

	var pe processEntry32W
	pe.Size = uint32(unsafe.Sizeof(pe))
	r, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	for r != 0 {
		name := strings.ToLower(syscall.UTF16ToString(pe.ExeFile[:]))
		if name == "llama-server.exe" {
			const access = 0x1000 | 0x0001
			ph, _, _ := procOpenProcess.Call(access, 0, uintptr(pe.ProcessID))
			if ph != 0 {
				var buf [1024]uint16
				sz := uint32(len(buf))
				ok, _, _ := procQueryFullProcessImageNameW.Call(ph, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))
				if ok != 0 {
					exe := strings.ToLower(filepath.Clean(syscall.UTF16ToString(buf[:sz])))
					if exe == wantExe {
						_, _, _ = procTerminateProcess.Call(ph, 1)
					}
				}
				_, _, _ = procCloseHandle.Call(ph)
			}
		}
		pe.Size = uint32(unsafe.Sizeof(pe))
		r, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	}
}

func isChineseSystemLocale() bool {
	lang, _, _ := procGetUserDefaultUILanguage.Call()
	return (lang & 0x3FF) == 0x04
}

func isUserBusyFullscreen() bool {
	var state uint32
	hr, _, _ := procSHQueryUserNotificationState.Call(uintptr(unsafe.Pointer(&state)))
	if hr != 0 {
		return false
	}
	return state == 2 || state == 3 || state == 4
}

func getAutostartEnabled() bool {
	subkey, _ := syscall.UTF16PtrFromString(runRegSubkey)
	valName, _ := syscall.UTF16PtrFromString(runRegValueName)
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(subkey)), 0, keyRead, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return false
	}
	defer procRegCloseKey.Call(hKey)
	var typ uint32
	var size uint32
	r2, _, _ := procRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(valName)), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size)))
	return r2 == 0 && size > 2
}

func setAutostartEnabled(enable bool) error {
	subkey, _ := syscall.UTF16PtrFromString(runRegSubkey)
	valName, _ := syscall.UTF16PtrFromString(runRegValueName)
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(subkey)), 0, keySetValue, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return fmt.Errorf("registry open failed (%d)", r)
	}
	defer procRegCloseKey.Call(hKey)
	if !enable {
		procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(valName)))
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := fmt.Sprintf(`"%s"`, exe)
	data, _ := syscall.UTF16FromString(cmd)
	r2, _, _ := procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(valName)),
		0,
		regSZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if r2 != 0 {
		return fmt.Errorf("registry write failed (%d)", r2)
	}
	return nil
}

func openURLInBrowser(target string) {
	verb, _ := syscall.UTF16PtrFromString("open")
	urlPtr, _ := syscall.UTF16PtrFromString(target)
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(urlPtr)), 0, 0, 1)
}

func openFolderInOS(dir string) {
	verb, _ := syscall.UTF16PtrFromString("open")
	dirPtr, _ := syscall.UTF16PtrFromString(dir)
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(dirPtr)), 0, 0, 1)
}

func pickFolderDialog() (string, error) {
	script := `
Add-Type -AssemblyName System.Windows.Forms
$dlg = New-Object System.Windows.Forms.FolderBrowserDialog
$dlg.Description = '选择要添加到 PrismVR 的视频目录'
$dlg.UseDescriptionForTitle = $true
$dlg.AutoUpgradeEnabled = $true
$dlg.ShowNewFolderButton = $false
$top = New-Object System.Windows.Forms.Form
$top.TopMost = $true
if ($dlg.ShowDialog($top) -eq [System.Windows.Forms.DialogResult]::OK) {
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  Write-Output $dlg.SelectedPath
}
$top.Dispose()
`
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-WindowStyle", "Hidden", "-Command", script)
	hideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func createPrismTrayIcon() uintptr {
	const sz = 32
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			fx := float64(x) + 0.5
			fy := float64(y) + 0.5
			cx := math.Abs(fx-16.0) - 10.0
			cy := math.Abs(fy-16.0) - 10.0
			sd := math.Hypot(math.Max(cx, 0), math.Max(cy, 0)) + math.Min(math.Max(cx, cy), 0) - 5.5
			if sd <= 0.5 {
				alpha := uint8(255)
				if sd > -0.5 {
					alpha = uint8(math.Round((0.5 - sd) * 255))
				}
				bgR := uint8(16 + (y * 10 / sz))
				bgG := uint8(20 + (y * 10 / sz))
				bgB := uint8(34 + (x * 16 / sz))
				if sd > -1.4 {
					bgR = 72
					bgG = 82
					bgB = 112
				}
				img.SetNRGBA(x, y, color.NRGBA{R: bgR, G: bgG, B: bgB, A: alpha})
			}
		}
	}

	drawSeg := func(x0, y0, x1, y1, width float64, c color.NRGBA) {
		dx := x1 - x0
		dy := y1 - y0
		l2 := dx*dx + dy*dy
		if l2 < 1e-6 {
			return
		}
		for y := 0; y < sz; y++ {
			for x := 0; x < sz; x++ {
				px := float64(x) + 0.5
				py := float64(y) + 0.5
				t := ((px-x0)*dx + (py-y0)*dy) / l2
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
				dist := math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
				if dist < width+0.8 {
					a := 1.0
					if dist > width-0.4 {
						a = math.Max(0, math.Min(1, (width+0.8-dist)/1.2))
					}
					dst := img.NRGBAAt(x, y)
					blend := a * (float64(c.A) / 255.0)
					nr := uint8(math.Round(float64(dst.R)*(1-blend) + float64(c.R)*blend))
					ng := uint8(math.Round(float64(dst.G)*(1-blend) + float64(c.G)*blend))
					nb := uint8(math.Round(float64(dst.B)*(1-blend) + float64(c.B)*blend))
					img.SetNRGBA(x, y, color.NRGBA{R: nr, G: ng, B: nb, A: dst.A})
				}
			}
		}
	}

	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	drawSeg(14, 7, 22, 23, 1.35, white)
	drawSeg(22, 23, 6, 23, 1.35, white)
	drawSeg(6, 23, 14, 7, 1.35, white)
	drawSeg(2, 16, 10, 14.5, 1.1, color.NRGBA{R: 220, G: 235, B: 255, A: 235})
	drawSeg(18.5, 14, 29, 10.5, 1.1, color.NRGBA{R: 110, G: 220, B: 255, A: 245})
	drawSeg(19.2, 16, 29, 16, 1.1, color.NRGBA{R: 160, G: 185, B: 255, A: 245})
	drawSeg(20.0, 18, 29, 21.5, 1.1, color.NRGBA{R: 220, G: 145, B: 255, A: 245})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return 0
	}
	b := buf.Bytes()
	hIcon, _, _ := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&b[0])),
		uintptr(len(b)),
		1,
		0x00030000,
		sz,
		sz,
		0,
	)
	return hIcon
}

func runPlatformTray(srv *Server, openOnStart bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	dashURL := fmt.Sprintf("http://127.0.0.1:%d/", srv.port)
	hInst, _, _ := procGetModuleHandleW.Call(0)
	hIcon := createPrismTrayIcon()
	defer func() {
		if hIcon != 0 {
			procDestroyIcon.Call(hIcon)
		}
	}()

	var hwnd uintptr
	showMenu := func() {
		menu, _, _ := procCreatePopupMenu.Call()
		if menu == 0 {
			return
		}
		defer procDestroyMenu.Call(menu)

		addItem := func(flags uintptr, id uintptr, text string) {
			if text == "" {
				procAppendMenuW.Call(menu, flags, id, 0)
				return
			}
			p, _ := syscall.UTF16PtrFromString(text)
			procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
		}

		zh := isChineseSystemLocale()
		lblOpen := "Open PrismVR Dashboard"
		lblAuto := "Start with Windows"
		lblScan := "Rescan Media Library"
		lblQuit := "Quit PrismVR Server"
		if zh {
			lblOpen = "打开 PrismVR 管理界面"
			lblAuto = "开机自动启动"
			lblScan = "重新扫描媒体库"
			lblQuit = "退出 PrismVR Server"
		}
		addItem(mfString, cmdOpenUI, lblOpen)
		autoFlags := uintptr(mfString | mfUnchecked)
		if getAutostartEnabled() {
			autoFlags = mfString | mfChecked
		}
		addItem(autoFlags, cmdAutostart, lblAuto)
		addItem(mfString, cmdRescan, lblScan)
		addItem(mfSeparator, 0, "")
		addItem(mfString, cmdQuit, lblQuit)

		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		procSetForegroundWindow.Call(hwnd)
		procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
		procPostMessageW.Call(hwnd, 0, 0, 0)
	}

	wndProc := syscall.NewCallback(func(h uintptr, msg uint32, wParam, lParam uintptr) uintptr {
		switch msg {
		case wmTrayIcon:
			switch uint32(lParam) {
			case wmLButtonUp, wmLButtonDbl:
				openURLInBrowser(dashURL)
			case wmRButtonUp, wmContextMenu:
				showMenu()
			}
			return 0
		case wmCommand:
			switch wParam & 0xFFFF {
			case cmdOpenUI:
				openURLInBrowser(dashURL)
			case cmdAutostart:
				next := !getAutostartEnabled()
				if err := setAutostartEnabled(next); err == nil {
					if next {
						srv.addLog("已开启 Windows 开机自启")
					} else {
						srv.addLog("已关闭 Windows 开机自启")
					}
				}
			case cmdRescan:
				srv.addLog("从托盘触发媒体库扫描")
				go srv.prewarmRoots()
			case cmdQuit:
				procDestroyWindow.Call(hwnd)
			}
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		}
		ret, _, _ := procDefWindowProcW.Call(h, uintptr(msg), wParam, lParam)
		return ret
	})

	clsName, _ := syscall.UTF16PtrFromString("PrismVRTrayWindowClass")
	wndTitle, _ := syscall.UTF16PtrFromString("PrismVR Server")
	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProc,
		hInstance:     hInst,
		hIcon:         hIcon,
		lpszClassName: clsName,
		hIconSm:       hIcon,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(wndTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayIcon
	nid.hIcon = hIcon
	tip := fmt.Sprintf("PrismVR Server · :%d", srv.port)
	if tipUTF16, err := syscall.UTF16FromString(tip); err == nil {
		copy(nid.szTip[:], tipUTF16)
	}
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	defer procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))

	if openOnStart {
		openURLInBrowser(dashURL)
	}

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}
