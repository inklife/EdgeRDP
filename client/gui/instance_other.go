//go:build !windows

package main

func superviseGUIInstances(app *App) {
}

func terminateProcessesUnderDir(dir string) error {
	return nil
}

func protectInstalledGUI() {
}

func makeFileWritable(path string) error {
	return nil
}
