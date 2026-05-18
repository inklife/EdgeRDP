//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func cleanupOldGUIResidue() {
	time.Sleep(1200 * time.Millisecond)
	current, err := os.Executable()
	if err != nil {
		return
	}
	oldPath := current + ".old"
	_ = terminateProcessByImagePath(oldPath)
	for i := 0; i < 12; i++ {
		if err := os.Remove(oldPath); err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func terminateProcessByImagePath(targetPath string) error {
	targetAbs, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return err
	}
	currentPID := uint32(os.Getpid())
	for {
		pid := entry.ProcessID
		if pid != 0 && pid != currentPID {
			if path, err := processImagePath(pid); err == nil && samePath(path, targetAbs) {
				if proc, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); err == nil {
					_ = windows.TerminateProcess(proc, 0)
					_ = windows.CloseHandle(proc)
				}
			}
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return nil
}

func processImagePath(pid uint32) (string, error) {
	const processQueryLimitedInformation = 0x1000
	proc, err := windows.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(proc)

	buf := make([]uint16, windows.MAX_PATH*4)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(proc, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return strings.TrimRight(windows.UTF16ToString(buf[:size]), "\x00"), nil
}
