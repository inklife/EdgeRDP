//go:build !windows

package main

import "errors"

func isProcessElevated() bool {
	return false
}

func installServiceElevated() error {
	return errors.New("服务安装仅支持 Windows")
}

func removeServiceElevated() error {
	return errors.New("服务卸载仅支持 Windows")
}

func controlServiceElevated(action string) error {
	return errors.New("服务控制仅支持 Windows")
}

func configureAndRunServiceElevated(restartIfRunning bool) error {
	return errors.New("服务配置仅支持 Windows")
}
