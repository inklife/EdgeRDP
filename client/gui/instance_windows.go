//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type guiInstanceRecord struct {
	PID     uint32 `json:"pid"`
	Path    string `json:"path"`
	Version string `json:"version"`
	Updated int64  `json:"updated"`
}

func superviseGUIInstances(app *App) {
	for {
		action := reconcileGUIInstances()
		if action == guiInstanceExitCurrent {
			app.ExitGUIOnly()
			return
		}
		writeCurrentGUIInstance()
		time.Sleep(3 * time.Second)
	}
}

type guiInstanceAction int

const (
	guiInstanceKeep guiInstanceAction = iota
	guiInstanceExitCurrent
)

func reconcileGUIInstances() guiInstanceAction {
	current, err := os.Executable()
	if err != nil {
		return guiInstanceKeep
	}
	currentAbs, _ := filepath.Abs(current)
	currentPID := uint32(os.Getpid())
	currentRecord := guiInstanceRecord{
		PID:     currentPID,
		Path:    currentAbs,
		Version: guiVersion,
		Updated: time.Now().Unix(),
	}

	for _, instance := range liveGUIInstances() {
		if instance.PID == currentPID {
			continue
		}
		switch compareGUIInstance(instance, currentRecord) {
		case 1:
			return guiInstanceExitCurrent
		case -1:
			_ = terminateProcess(instance.PID)
			_ = removeGUIInstanceRecord(instance.PID)
		}
	}
	return guiInstanceKeep
}

func compareGUIInstance(left, right guiInstanceRecord) int {
	leftVersion := strings.TrimSpace(left.Version)
	if leftVersion == "" {
		leftVersion = "0.0.0"
	}
	rightVersion := strings.TrimSpace(right.Version)
	if rightVersion == "" {
		rightVersion = "0.0.0"
	}
	if cmp := compareVersion(leftVersion, rightVersion); cmp != 0 {
		return cmp
	}

	leftInstalled := samePath(left.Path, guiPath())
	rightInstalled := samePath(right.Path, guiPath())
	if leftInstalled && !rightInstalled {
		return 1
	}
	if !leftInstalled && rightInstalled {
		return -1
	}
	if left.Updated != right.Updated {
		if left.Updated > right.Updated {
			return 1
		}
		return -1
	}
	if left.PID < right.PID {
		return 1
	}
	if left.PID > right.PID {
		return -1
	}
	return 0
}

func writeCurrentGUIInstance() {
	current, err := os.Executable()
	if err != nil {
		return
	}
	currentAbs, _ := filepath.Abs(current)
	record := guiInstanceRecord{
		PID:     uint32(os.Getpid()),
		Path:    currentAbs,
		Version: guiVersion,
		Updated: time.Now().Unix(),
	}
	_ = os.MkdirAll(instanceDir(), 0755)
	data, err := json.Marshal(record)
	if err != nil {
		return
	}
	_ = os.WriteFile(instanceRecordPath(record.PID), data, 0600)
}

func removeCurrentGUIInstance() {
	_ = removeGUIInstanceRecord(uint32(os.Getpid()))
}

func removeGUIInstanceRecord(pid uint32) error {
	return os.Remove(instanceRecordPath(pid))
}

func liveGUIInstances() []guiInstanceRecord {
	processes := findGUIProcessMap()
	records := readGUIInstanceRecords()
	for _, process := range findGUIProcesses() {
		if _, ok := records[process.pid]; !ok {
			records[process.pid] = guiInstanceRecord{
				PID:     process.pid,
				Path:    process.path,
				Version: "0.0.0",
				Updated: 0,
			}
		}
	}
	var out []guiInstanceRecord
	now := time.Now().Unix()
	for pid, record := range records {
		processPath, alive := processes[pid]
		if !alive || now-record.Updated > 30 && record.Updated != 0 {
			_ = removeGUIInstanceRecord(pid)
			continue
		}
		if record.Path == "" {
			record.Path = processPath
		}
		out = append(out, record)
	}
	return out
}

func readGUIInstanceRecords() map[uint32]guiInstanceRecord {
	out := make(map[uint32]guiInstanceRecord)
	entries, err := os.ReadDir(instanceDir())
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(instanceDir(), entry.Name()))
		if err != nil {
			continue
		}
		var record guiInstanceRecord
		if err := json.Unmarshal(data, &record); err != nil || record.PID == 0 {
			continue
		}
		out[record.PID] = record
	}
	return out
}

func instanceDir() string {
	return filepath.Join(appDir(), "instances")
}

func instanceRecordPath(pid uint32) string {
	return filepath.Join(instanceDir(), strconv.FormatUint(uint64(pid), 10)+".json")
}

func terminateProcessesUnderDir(dir string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	absDir = strings.TrimRight(strings.ToLower(absDir), `\/`) + string(os.PathSeparator)
	currentPID := uint32(os.Getpid())
	for _, process := range findProcessesWithPaths() {
		if process.pid == currentPID {
			continue
		}
		path, err := filepath.Abs(process.path)
		if err != nil {
			continue
		}
		path = strings.ToLower(path)
		if strings.HasPrefix(path, absDir) {
			_ = terminateProcess(process.pid)
		}
	}
	return nil
}

type guiProcess struct {
	pid  uint32
	path string
}

func findGUIProcessMap() map[uint32]string {
	out := make(map[uint32]string)
	for _, process := range findGUIProcesses() {
		out[process.pid] = process.path
	}
	return out
}

func findGUIProcesses() []guiProcess {
	var out []guiProcess
	for _, process := range findProcessesWithPaths() {
		if strings.EqualFold(filepath.Base(process.path), "EdgeRDP.exe") {
			out = append(out, process)
		}
	}
	return out
}

func findProcessesWithPaths() []guiProcess {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)

	var out []guiProcess
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return nil
	}
	for {
		if path, err := processImagePath(entry.ProcessID); err == nil {
			out = append(out, guiProcess{pid: entry.ProcessID, path: path})
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return out
}

func terminateProcess(pid uint32) error {
	proc, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	return windows.TerminateProcess(proc, 0)
}

func protectInstalledGUI() {
	_ = os.Chmod(guiPath(), 0555)
}

func makeFileWritable(path string) error {
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	return os.Chmod(path, 0755)
}
