//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func isProcessElevated() bool {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

func installServiceElevated() error {
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("edgerdp-install-service-%d.ps1", time.Now().UnixNano()))
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$serviceName = %q
$agentPath = %q
$configPath = %q
$binPath = '"' + $agentPath + '" "' + $configPath + '"'
if (Get-Service -Name $serviceName -ErrorAction SilentlyContinue) {
  sc.exe config $serviceName binPath= $binPath start= delayed-auto | Out-Null
  $svc = Get-Service -Name $serviceName -ErrorAction Stop
  if ($svc.Status -ne 'Running') {
    sc.exe start $serviceName | Out-Null
  }
  exit 0
}
sc.exe create $serviceName binPath= $binPath start= delayed-auto DisplayName= "EdgeRDP Agent Service" | Out-Null
sc.exe description $serviceName "EdgeRDP remote desktop tunnel agent" | Out-Null
sc.exe start $serviceName | Out-Null
`, serviceName, agentPath(), configPath())
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return err
	}
	defer os.Remove(scriptPath)

	launcher := fmt.Sprintf(`
$script = %s
$arg = '-NoProfile -ExecutionPolicy Bypass -File "' + $script + '"'
$p = Start-Process -FilePath 'powershell.exe' -ArgumentList $arg -Verb RunAs -Wait -PassThru -WindowStyle Hidden
if ($null -eq $p) { throw 'UAC was cancelled' }
if ($p.ExitCode -ne 0) { throw ('Elevated installer failed: ' + $p.ExitCode) }
`, quotePowerShellArg(scriptPath))
	if err := runPowerShell(launcher); err != nil {
		return fmt.Errorf("用户取消或提权失败: %w", err)
	}
	time.Sleep(1500 * time.Millisecond)
	return nil
}

func removeServiceElevated() error {
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("edgerdp-remove-service-%d.ps1", time.Now().UnixNano()))
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$serviceName = %q
if (Get-Service -Name $serviceName -ErrorAction SilentlyContinue) {
  sc.exe stop $serviceName | Out-Null 2>$null
  Start-Sleep -Milliseconds 1500
  sc.exe delete $serviceName | Out-Null
}
`, serviceName)
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return err
	}
	defer os.Remove(scriptPath)

	launcher := fmt.Sprintf(`
$script = %s
$arg = '-NoProfile -ExecutionPolicy Bypass -File "' + $script + '"'
$p = Start-Process -FilePath 'powershell.exe' -ArgumentList $arg -Verb RunAs -Wait -PassThru -WindowStyle Hidden
if ($null -eq $p) { throw 'UAC was cancelled' }
if ($p.ExitCode -ne 0) { throw ('Elevated remover failed: ' + $p.ExitCode) }
`, quotePowerShellArg(scriptPath))
	if err := runPowerShell(launcher); err != nil {
		return fmt.Errorf("用户取消或提权失败: %w", err)
	}
	time.Sleep(1500 * time.Millisecond)
	return nil
}

func controlServiceElevated(action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported service action: %s", action)
	}
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("edgerdp-service-%s-%d.ps1", action, time.Now().UnixNano()))
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$serviceName = %q
$action = %q
if (-not (Get-Service -Name $serviceName -ErrorAction SilentlyContinue)) {
  throw 'service not installed'
}
if ($action -eq 'stop' -or $action -eq 'restart') {
  sc.exe stop $serviceName | Out-Null 2>$null
  Start-Sleep -Milliseconds 1500
}
if ($action -eq 'start' -or $action -eq 'restart') {
  sc.exe start $serviceName | Out-Null
}
`, serviceName, action)
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return err
	}
	defer os.Remove(scriptPath)

	launcher := fmt.Sprintf(`
$script = %s
$arg = '-NoProfile -ExecutionPolicy Bypass -File "' + $script + '"'
$p = Start-Process -FilePath 'powershell.exe' -ArgumentList $arg -Verb RunAs -Wait -PassThru -WindowStyle Hidden
if ($null -eq $p) { throw 'UAC was cancelled' }
if ($p.ExitCode -ne 0) { throw ('Elevated service action failed: ' + $p.ExitCode) }
`, quotePowerShellArg(scriptPath))
	if err := runPowerShell(launcher); err != nil {
		return fmt.Errorf("用户取消或提权失败: %w", err)
	}
	time.Sleep(800 * time.Millisecond)
	return nil
}

func configureAndRunServiceElevated(restartIfRunning bool) error {
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("edgerdp-configure-service-%d.ps1", time.Now().UnixNano()))
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$serviceName = %q
$agentPath = %q
$configPath = %q
$restartIfRunning = $%t
$binPath = '"' + $agentPath + '" "' + $configPath + '"'
$svc = Get-Service -Name $serviceName -ErrorAction Stop
sc.exe config $serviceName binPath= $binPath start= delayed-auto | Out-Null
if ($restartIfRunning -and $svc.Status -eq 'Running') {
  sc.exe stop $serviceName | Out-Null 2>$null
  Start-Sleep -Milliseconds 1500
  sc.exe start $serviceName | Out-Null
  exit 0
}
if ($svc.Status -ne 'Running') {
  sc.exe start $serviceName | Out-Null
}
`, serviceName, agentPath(), configPath(), restartIfRunning)
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return err
	}
	defer os.Remove(scriptPath)

	launcher := fmt.Sprintf(`
$script = %s
$arg = '-NoProfile -ExecutionPolicy Bypass -File "' + $script + '"'
$p = Start-Process -FilePath 'powershell.exe' -ArgumentList $arg -Verb RunAs -Wait -PassThru -WindowStyle Hidden
if ($null -eq $p) { throw 'UAC was cancelled' }
if ($p.ExitCode -ne 0) { throw ('Elevated service configure failed: ' + $p.ExitCode) }
`, quotePowerShellArg(scriptPath))
	if err := runPowerShell(launcher); err != nil {
		return fmt.Errorf("用户取消或提权失败: %w", err)
	}
	time.Sleep(1500 * time.Millisecond)
	return nil
}

func quotePowerShellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
