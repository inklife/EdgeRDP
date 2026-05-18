package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const updateCheckInterval = 24 * time.Hour

func (a *App) CheckForUpdates(manual bool) (UpdateState, error) {
	cfg, exists, err := loadAppConfig()
	if err != nil {
		return UpdateState{CurrentVersion: guiVersion, Message: err.Error()}, err
	}
	if !exists {
		normalizeConfig(&cfg)
	}
	state := UpdateState{
		CurrentVersion:   guiVersion,
		UpdateURL:        effectiveUpdateURL(&cfg),
		AutoCheckEnabled: cfg.AutoCheckUpdateEnabled(),
		LastCheck:        cfg.LastUpdateCheck,
	}
	if state.UpdateURL == "" {
		state.Message = "未配置更新地址"
		return state, errors.New(state.Message)
	}
	if !manual && !shouldCheckUpdate(cfg.LastUpdateCheck) {
		state.Message = "今日已检查过更新"
		return state, nil
	}

	manifest, err := fetchUpdateManifest(state.UpdateURL)
	now := time.Now().Format(time.RFC3339)
	cfg.LastUpdateCheck = now
	_ = saveConfigFile(&cfg)
	state.LastCheck = now
	if err != nil {
		state.Message = err.Error()
		return state, err
	}
	state.Manifest = manifest
	state.Available = compareVersion(manifest.Version, guiVersion) > 0
	if state.Available {
		state.Message = "发现新版本 " + manifest.Version
	} else {
		state.Message = "当前已是最新版本"
	}
	return state, nil
}

func (a *App) InstallUpdate() error {
	if runtime.GOOS != "windows" {
		return errors.New("自动更新当前仅支持 Windows")
	}
	state, err := a.CheckForUpdates(true)
	if err != nil {
		return err
	}
	if !state.Available || state.Manifest == nil {
		return errors.New("当前没有可安装的新版本")
	}
	manifest := state.Manifest
	if manifest.URL == "" {
		return errors.New("更新包下载地址为空")
	}
	updateDir := filepath.Join(appDir(), "updates")
	if err := os.MkdirAll(updateDir, 0755); err != nil {
		return err
	}
	targetPath, err := os.Executable()
	if err != nil {
		return err
	}
	newPath := filepath.Join(updateDir, "EdgeRDP-"+safeFileToken(manifest.Version)+".exe.new")
	if err := downloadUpdateFile(manifest, newPath); err != nil {
		return err
	}
	if err := scheduleGUIUpdate(targetPath, newPath, os.Getpid()); err != nil {
		return err
	}
	a.setUpdating(true)
	stopTray()
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
	return nil
}

func (a *App) autoCheckUpdate() {
	time.Sleep(4 * time.Second)
	if a.isQuitting() {
		return
	}
	cfg, exists, err := loadAppConfig()
	if err != nil || !exists || !cfg.AutoCheckUpdateEnabled() {
		return
	}
	if !shouldCheckUpdate(cfg.LastUpdateCheck) {
		return
	}
	_, _ = a.CheckForUpdates(false)
}

func effectiveUpdateURL(cfg *Config) string {
	if cfg.UpdateFollowServerDomain && cfg.ServerDomain != "" {
		return "https://" + cfg.ServerDomain + "/edgerdp/update/stable/windows-amd64.json"
	}
	if strings.TrimSpace(cfg.UpdateURL) != "" {
		return strings.TrimSpace(cfg.UpdateURL)
	}
	return defaultUpdateURL
}

func shouldCheckUpdate(last string) bool {
	if strings.TrimSpace(last) == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, last)
	if err != nil {
		return true
	}
	return time.Since(t) >= updateCheckInterval
}

func fetchUpdateManifest(url string) (*UpdateManifest, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("服务器尚未发布更新")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("检查更新失败: HTTP %d", resp.StatusCode)
	}
	var manifest UpdateManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&manifest); err != nil {
		return nil, err
	}
	if manifest.Version == "" {
		return nil, errors.New("更新清单缺少版本号")
	}
	if manifest.Platform != "" && manifest.Platform != "windows-amd64" {
		return nil, fmt.Errorf("更新平台不匹配: %s", manifest.Platform)
	}
	return &manifest, nil
}

func downloadUpdateFile(manifest *UpdateManifest, target string) error {
	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Get(manifest.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载更新失败: HTTP %d", resp.StatusCode)
	}
	tmp := target + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	size, copyErr := io.Copy(file, io.TeeReader(resp.Body, hasher))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if manifest.Size > 0 && size != manifest.Size {
		_ = os.Remove(tmp)
		return fmt.Errorf("更新包大小不匹配: got %d want %d", size, manifest.Size)
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	if manifest.SHA256 != "" && !strings.EqualFold(sum, manifest.SHA256) {
		_ = os.Remove(tmp)
		return errors.New("更新包 SHA256 校验失败")
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func scheduleGUIUpdate(targetPath, newPath string, oldPID int) error {
	if runtime.GOOS != "windows" {
		return errors.New("自动更新当前仅支持 Windows")
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	absNew, err := filepath.Abs(newPath)
	if err != nil {
		return err
	}
	backupPath := absTarget + ".old"
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("edgerdp-update-%d.ps1", time.Now().UnixNano()))
	script := fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
$target = %s
$new = %s
$backup = %s
$oldPID = %d
$updateDir = %s
$appGui = %s
$installedVersionPath = %s
$guiVersion = %s
Start-Sleep -Seconds 1
for ($i = 0; $i -lt 8; $i++) {
  if (-not (Get-Process -Id $oldPID)) { break }
  Start-Sleep -Seconds 1
}
if (Get-Process -Id $oldPID) {
  Stop-Process -Id $oldPID -Force
  Start-Sleep -Seconds 1
}
$movedOld = $false
for ($i = 0; $i -lt 20; $i++) {
  if (Test-Path -LiteralPath $target) {
    attrib -R $target
    Move-Item -LiteralPath $target -Destination $backup -Force
  }
  if (-not (Test-Path -LiteralPath $target)) {
    $movedOld = $true
    break
  }
  Start-Sleep -Seconds 1
}
if ($movedOld) {
  Move-Item -LiteralPath $new -Destination $target -Force
  if (Test-Path -LiteralPath $target) {
    if ([System.String]::Equals($target, $appGui, [System.StringComparison]::OrdinalIgnoreCase)) {
      Set-Content -LiteralPath $installedVersionPath -Value $guiVersion -Encoding UTF8
      attrib +R $target
    }
    Start-Process -FilePath $target -WorkingDirectory (Split-Path -Parent $target)
    for ($i = 0; $i -lt 15; $i++) {
      Remove-Item -LiteralPath $backup -Force
      if (-not (Test-Path -LiteralPath $backup)) { break }
      Start-Sleep -Seconds 1
    }
    Remove-Item -LiteralPath $updateDir -Recurse -Force
    Remove-Item -LiteralPath $PSCommandPath -Force
    exit 0
  }
}
if ((-not (Test-Path -LiteralPath $target)) -and (Test-Path -LiteralPath $backup)) {
  attrib -R $backup
  Move-Item -LiteralPath $backup -Destination $target -Force
}
Remove-Item -LiteralPath $PSCommandPath -Force
`, quotePowerShellLiteral(absTarget), quotePowerShellLiteral(absNew), quotePowerShellLiteral(backupPath), oldPID, quotePowerShellLiteral(filepath.Dir(absNew)), quotePowerShellLiteral(guiPath()), quotePowerShellLiteral(installedVersionPath()), quotePowerShellLiteral(guiVersion))
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return err
	}
	return launchPowerShellScript(scriptPath)
}

func compareVersion(left, right string) int {
	la := splitVersion(left)
	ra := splitVersion(right)
	max := len(la)
	if len(ra) > max {
		max = len(ra)
	}
	for i := 0; i < max; i++ {
		lv, rv := 0, 0
		if i < len(la) {
			lv = la[i]
		}
		if i < len(ra) {
			rv = ra[i]
		}
		if lv > rv {
			return 1
		}
		if lv < rv {
			return -1
		}
	}
	return 0
}

func splitVersion(value string) []int {
	value = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(value)), "v")
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
	var out []int
	for _, field := range fields {
		n, err := strconv.Atoi(field)
		if err != nil {
			out = append(out, 0)
			continue
		}
		out = append(out, n)
	}
	return out
}
