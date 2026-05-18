//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	trayCallbackMessage = 0x0400 + 77
	trayMenuOpen        = 1001
	trayMenuExit        = 1002
)

var (
	trayMu     sync.Mutex
	trayWindow windows.Handle
)

//go:embed build/windows/icon.ico
var trayIconBytes []byte

type trayNotifyIconData struct {
	Size            uint32
	Wnd             windows.Handle
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            windows.Handle
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Timeout         uint32
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        windows.GUID
	BalloonIcon     windows.Handle
}

type trayWndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

func startTray(app *App) {
	go runTray(app)
}

func stopTray() {
	trayMu.Lock()
	hwnd := trayWindow
	trayMu.Unlock()
	if hwnd != 0 {
		deleteTrayIcon(hwnd)
		postMessage.Call(uintptr(hwnd), uintptr(wmClose), 0, 0)
	}
}

func runTray(app *App) {
	runtime.LockOSThread()

	instance, _, _ := getModuleHandle.Call(0)
	icon := loadTrayIcon()

	className, _ := windows.UTF16PtrFromString("EdgeRDPTrayWindow-" + safeFileToken(guiVersion) + "-" + safeFileToken(fmt.Sprint(os.Getpid())))
	wcex := trayWndClassEx{
		Size: uint32(unsafe.Sizeof(trayWndClassEx{})),
		WndProc: windows.NewCallback(func(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
			switch msg {
			case trayCallbackMessage:
				switch lParam {
				case wmLButtonUp:
					app.ShowWindow()
				case wmRButtonUp:
					showTrayMenu(hwnd)
				}
			case wmCommand:
				switch wParam & 0xffff {
				case trayMenuOpen:
					app.ShowWindow()
				case trayMenuExit:
					go app.Quit()
				}
			case wmClose:
				destroyWindow.Call(uintptr(hwnd))
			case wmDestroy:
				deleteTrayIcon(hwnd)
				postQuitMessage.Call(0)
			default:
				ret, _, _ := defWindowProc.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
				return ret
			}
			return 0
		}),
		Instance:  windows.Handle(instance),
		Icon:      windows.Handle(icon),
		ClassName: className,
		IconSm:    windows.Handle(icon),
	}
	if ret, _, _ := registerClassEx.Call(uintptr(unsafe.Pointer(&wcex))); ret == 0 {
		return
	}

	hwnd, _, _ := createWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		0,
		0,
		0, 0, 0, 0,
		0, 0,
		instance,
		0,
	)
	if hwnd == 0 {
		return
	}
	trayMu.Lock()
	trayWindow = windows.Handle(hwnd)
	trayMu.Unlock()

	addTrayIcon(windows.Handle(hwnd), windows.Handle(icon))

	var msg struct {
		Hwnd    windows.Handle
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      struct{ X, Y int32 }
	}
	for {
		ret, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	trayMu.Lock()
	if trayWindow == windows.Handle(hwnd) {
		trayWindow = 0
	}
	trayMu.Unlock()
}

func loadTrayIcon() windows.Handle {
	const (
		imageIcon      = 1
		lrLoadFromFile = 0x00000010
		lrDefaultSize  = 0x00000040
	)
	if len(trayIconBytes) > 0 {
		iconPath := filepath.Join(os.TempDir(), "edgerdp-tray.ico")
		if err := os.WriteFile(iconPath, trayIconBytes, 0600); err == nil {
			pathPtr, _ := windows.UTF16PtrFromString(iconPath)
			if icon, _, _ := loadImage.Call(0, uintptr(unsafe.Pointer(pathPtr)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize); icon != 0 {
				return windows.Handle(icon)
			}
		}
	}
	icon, _, _ := loadIcon.Call(0, uintptr(idiApplication))
	return windows.Handle(icon)
}

func showTrayMenu(hwnd windows.Handle) {
	const (
		mfString    = 0x00000000
		mfSeparator = 0x00000800
		tpmRightBtn = 0x00000002
	)
	menu, _, _ := createPopupMenu.Call()
	if menu == 0 {
		return
	}
	defer destroyMenu.Call(menu)
	openText, _ := windows.UTF16PtrFromString("打开")
	exitText, _ := windows.UTF16PtrFromString("退出")
	appendMenu.Call(menu, mfString, trayMenuOpen, uintptr(unsafe.Pointer(openText)))
	appendMenu.Call(menu, mfSeparator, 0, 0)
	appendMenu.Call(menu, mfString, trayMenuExit, uintptr(unsafe.Pointer(exitText)))

	var pt struct {
		X int32
		Y int32
	}
	getCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	setForegroundWnd.Call(uintptr(hwnd))
	trackPopupMenu.Call(menu, tpmRightBtn, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(hwnd), 0)
	postMessage.Call(uintptr(hwnd), uintptr(wmNull), 0, 0)
	time.Sleep(10 * time.Millisecond)
}

func addTrayIcon(hwnd windows.Handle, icon windows.Handle) {
	const (
		nimAdd      = 0x00000000
		nifMessage  = 0x00000001
		nifIcon     = 0x00000002
		nifTip      = 0x00000004
		maxTipChars = 128
	)
	nid := trayNotifyIconData{
		Wnd:             hwnd,
		ID:              trayIconID(),
		Flags:           nifMessage | nifIcon | nifTip,
		CallbackMessage: trayCallbackMessage,
		Icon:            icon,
	}
	nid.Size = uint32(unsafe.Sizeof(nid))
	tip, _ := windows.UTF16FromString("EdgeRDP 后台运行中")
	if len(tip) > maxTipChars {
		tip = tip[:maxTipChars]
	}
	copy(nid.Tip[:], tip)
	shellNotifyIcon.Call(uintptr(nimAdd), uintptr(unsafe.Pointer(&nid)))
}

func deleteTrayIcon(hwnd windows.Handle) {
	const nimDelete = 0x00000002
	nid := trayNotifyIconData{
		Wnd: hwnd,
		ID:  trayIconID(),
	}
	nid.Size = uint32(unsafe.Sizeof(nid))
	shellNotifyIcon.Call(uintptr(nimDelete), uintptr(unsafe.Pointer(&nid)))
}

func trayIconID() uint32 {
	return uint32(os.Getpid() & 0xffff)
}
