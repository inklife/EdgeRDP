package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"gopkg.in/yaml.v3"
)

const (
	appDirName       = "EdgeRDP"
	serviceName      = "EdgeRDPAgent"
	agentReadyLimit  = 12 * time.Second
	guiVersion       = "0.2.13"
	agentVersion     = "0.1.2"
	defaultUpdateURL = "https://desk.iflysong.com/edgerdp/update/stable/windows-amd64.json"
)

//go:embed embedded/agent.exe.gz
var embeddedAgentGzip []byte

type App struct {
	ctx          context.Context
	mu           sync.Mutex
	agentCmd     *exec.Cmd
	agentStarted time.Time
	lastError    string
	autoTried    bool
	updating     bool
	quitting     bool
	guiOnlyExit  bool
}

type AppState struct {
	Config          Config `json:"config"`
	ConfigExists    bool   `json:"config_exists"`
	AppDir          string `json:"app_dir"`
	ConfigPath      string `json:"config_path"`
	AgentPath       string `json:"agent_path"`
	RDPAddress      string `json:"rdp_address"`
	Connected       bool   `json:"connected"`
	ServiceStatus   string `json:"service_status"`
	RuntimeStatus   string `json:"runtime_status"`
	LogPath         string `json:"log_path"`
	LastError       string `json:"last_error"`
	Version         string `json:"version"`
	AgentVersion    string `json:"agent_version"`
	WindowsUser     string `json:"windows_user"`
	LocalRDPReady   bool   `json:"local_rdp_ready"`
	LocalRDPMessage string `json:"local_rdp_message"`
}

type SaveConfigRequest struct {
	Config Config `json:"config"`
}

type UpdateState struct {
	CurrentVersion   string          `json:"current_version"`
	Available        bool            `json:"available"`
	Manifest         *UpdateManifest `json:"manifest,omitempty"`
	UpdateURL        string          `json:"update_url"`
	AutoCheckEnabled bool            `json:"auto_check_enabled"`
	LastCheck        string          `json:"last_check"`
	Message          string          `json:"message"`
}

type UpdateSettingsRequest struct {
	UpdateURL                string `json:"update_url"`
	UpdateFollowServerDomain bool   `json:"update_follow_server_domain"`
	AutoCheckUpdate          bool   `json:"auto_check_update"`
}

type UpdateManifest struct {
	Version     string `json:"version"`
	Channel     string `json:"channel"`
	Platform    string `json:"platform"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Notes       string `json:"notes"`
	Signature   string `json:"signature"`
	PublishedAt string `json:"published_at"`
}

func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	_ = ensureAppDir()
	go cleanupOldGUIResidue()
	go superviseGUIInstances(a)
	startTray(a)
	go a.syncInstalledServiceAgent()
	go a.autoConnect()
	go a.autoCheckUpdate()
}

func (a *App) GetState() AppState {
	cfg, exists, err := loadAppConfig()
	svcStatus := serviceStatus()
	state := AppState{
		Config:        cfg,
		ConfigExists:  exists,
		AppDir:        appDir(),
		ConfigPath:    configPath(),
		AgentPath:     agentPath(),
		LogPath:       logPath(),
		RDPAddress:    cfg.RDPAddress(),
		ServiceStatus: svcStatus,
		RuntimeStatus: a.runtimeStatus(),
		Version:       guiVersion,
		AgentVersion:  agentVersion,
		WindowsUser:   currentUsername(),
	}
	state.LocalRDPReady, state.LocalRDPMessage = checkLocalRDPPort(cfg.LocalRDP)
	if err != nil {
		state.LastError = err.Error()
	}
	if a.lastError != "" {
		state.LastError = a.lastError
	}
	if exists && cfg.Password != "" && cfg.Subdomain != "" && cfg.ServerDomain != "" {
		apiOK, rdp, ready, err := checkConnection(&cfg)
		state.Connected = ready
		if rdp != "" {
			state.RDPAddress = rdp
		}
		if ready {
			state.RuntimeStatus = "agent_ready"
		} else if apiOK && svcStatus == "running" {
			state.RuntimeStatus = "service_running"
		} else if apiOK && a.isAgentProcessRunning() {
			state.RuntimeStatus = "agent_starting"
		}
		if err != nil && !apiOK && state.LastError == "" {
			state.LastError = err.Error()
		}
	}
	return state
}

func (a *App) Connect(req SaveConfigRequest) (AppState, error) {
	cfg := req.Config
	normalizeConfig(&cfg)
	if err := validateConnectConfig(&cfg); err != nil {
		return a.GetState(), err
	}

	oldData, oldConfigExists, oldReadErr := readConfigSnapshot()
	if oldReadErr != nil {
		return a.GetState(), oldReadErr
	}
	oldCfg, _, _ := loadAppConfig()
	wasAgentRunning := a.isAgentProcessRunning()

	if _, err := checkAPILoginOnly(&cfg); err != nil {
		err = fmt.Errorf("连接验证失败，配置未保存: %w", err)
		a.setLastError(err)
		return a.GetState(), err
	}
	if err := saveConfigFile(&cfg); err != nil {
		return a.GetState(), err
	}

	svcStatus := serviceStatus()
	if serviceExists() {
		if a.isAgentProcessRunning() {
			_ = a.stopAgentProcess()
		}
		if err := ensureAgentBinary(); err != nil {
			_ = restoreConfigSnapshot(oldData, oldConfigExists)
			a.setLastError(err)
			return a.GetState(), err
		}
		if err := ensureServiceConfiguredAndRunning(svcStatus == "running"); err != nil {
			_ = restoreConfigSnapshot(oldData, oldConfigExists)
			a.setLastError(err)
			return a.GetState(), err
		}
		state, err := a.waitForReady(agentReadyLimit)
		if err == nil {
			return state, nil
		}
		_ = restoreConfigSnapshot(oldData, oldConfigExists)
		if svcStatus == "running" {
			_ = restartRunningService()
		} else {
			_ = stopServiceIfExists()
		}
		err = fmt.Errorf("服务连接未就绪，已恢复之前配置: %w", err)
		a.setLastError(err)
		return a.GetState(), err
	}
	if a.isAgentProcessRunning() {
		if sameConfig(oldCfg, cfg) {
			if state, err := a.waitForReady(2 * time.Second); err == nil && state.Connected {
				return state, nil
			}
		}
		_ = a.stopAgentProcess()
	}
	if !a.isAgentProcessRunning() && sameConfig(oldCfg, cfg) {
		if state := a.GetState(); state.Connected {
			return state, nil
		}
	}
	if err := a.startAgentProcess(); err != nil {
		a.setLastError(err)
		return a.GetState(), err
	}
	state, err := a.waitForReady(agentReadyLimit)
	if err == nil {
		return state, nil
	}

	_ = a.stopAgentProcess()
	_ = restoreConfigSnapshot(oldData, oldConfigExists)
	if wasAgentRunning && oldConfigExists {
		_ = a.startAgentProcess()
		_, _ = a.waitForReady(5 * time.Second)
	}
	err = fmt.Errorf("连接未就绪，已恢复之前配置: %w", err)
	a.setLastError(err)
	return a.GetState(), err
}

func (a *App) SaveConfig(req SaveConfigRequest) (AppState, error) {
	cfg := req.Config
	normalizeConfig(&cfg)
	if err := validateConnectConfig(&cfg); err != nil {
		return a.GetState(), errors.New("服务器域名、设备子域名和密码/密钥不能为空")
	}
	oldCfg, exists, _ := loadAppConfig()
	if !exists || !sameLoginConfig(oldCfg, cfg) {
		if _, err := checkAPILoginOnly(&cfg); err != nil {
			err = fmt.Errorf("连接验证失败，配置未保存: %w", err)
			a.setLastError(err)
			return a.GetState(), err
		}
	}
	if err := saveConfigFile(&cfg); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func (a *App) SaveUpdateSettings(req UpdateSettingsRequest) (AppState, error) {
	cfg, exists, err := loadAppConfig()
	if err != nil {
		return a.GetState(), err
	}
	if !exists {
		normalizeConfig(&cfg)
	}
	cfg.UpdateURL = strings.TrimSpace(req.UpdateURL)
	cfg.UpdateFollowServerDomain = req.UpdateFollowServerDomain
	cfg.AutoCheckUpdate = boolPtr(req.AutoCheckUpdate)
	if err := saveConfigFile(&cfg); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func (a *App) Install() (AppState, error) {
	if err := ensureAppDir(); err != nil {
		return a.GetState(), err
	}
	if err := copySelfToAppDir(); err != nil {
		return a.GetState(), err
	}
	_ = createDesktopShortcut()
	return a.GetState(), nil
}

func (a *App) InstallService() (AppState, error) {
	if _, err := os.Stat(configPath()); err != nil {
		return a.GetState(), errors.New("请先连接一次，再开启开机自启")
	}
	if err := ensureAgentBinary(); err != nil {
		return a.GetState(), err
	}
	if runtime.GOOS != "windows" {
		return a.GetState(), errors.New("服务安装仅支持 Windows")
	}
	if !isProcessElevated() {
		if err := installServiceElevated(); err != nil {
			return a.GetState(), err
		}
		return a.GetState(), nil
	}
	if err := installServiceDirect(); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func installServiceDirect() error {
	if serviceExists() {
		if err := configureServiceBinPathDirect(); err != nil {
			return err
		}
		if serviceStatus() != "running" {
			if err := runCommand("sc", "start", serviceName); err != nil {
				return fmt.Errorf("启动开机自启服务失败: %w", err)
			}
		}
		return nil
	}
	binPath := fmt.Sprintf(`"%s" "%s"`, agentPath(), configPath())
	if err := runCommand("sc", "create", serviceName, "binPath=", binPath, "start=", "delayed-auto", "DisplayName=", "EdgeRDP Agent Service"); err != nil {
		return fmt.Errorf("开启开机自启失败: %w", err)
	}
	_ = runCommand("sc", "description", serviceName, "EdgeRDP remote desktop tunnel agent")
	if err := runCommand("sc", "start", serviceName); err != nil {
		return fmt.Errorf("启动开机自启服务失败: %w", err)
	}
	return nil
}

func ensureServiceConfiguredAndRunning(restartIfRunning bool) error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return errors.New("开机自启未开启")
	}
	if !isProcessElevated() {
		return configureAndRunServiceElevated(restartIfRunning)
	}
	if err := configureServiceBinPathDirect(); err != nil {
		return err
	}
	if restartIfRunning && serviceStatus() == "running" {
		_ = stopServiceIfExists()
		time.Sleep(1500 * time.Millisecond)
		return runCommand("sc", "start", serviceName)
	}
	if serviceStatus() != "running" {
		return runCommand("sc", "start", serviceName)
	}
	return nil
}

func (a *App) syncInstalledServiceAgent() {
	time.Sleep(700 * time.Millisecond)
	if runtime.GOOS != "windows" || !serviceExists() {
		return
	}
	if _, err := os.Stat(configPath()); err != nil {
		return
	}
	if serviceUsesCurrentAgent() {
		return
	}
	status := serviceStatus()
	if err := ensureAgentBinary(); err != nil {
		a.setLastError(fmt.Errorf("更新服务 agent 失败: %w", err))
		return
	}
	if err := ensureServiceConfiguredAndRunning(status == "running"); err != nil {
		a.setLastError(fmt.Errorf("更新开机自启服务失败: %w", err))
		return
	}
	if status == "running" {
		_, _ = a.waitForReady(agentReadyLimit)
	}
}

func serviceUsesCurrentAgent() bool {
	if runtime.GOOS != "windows" || !serviceExists() {
		return false
	}
	out, err := runCommandOutput("sc", "qc", serviceName)
	if err != nil {
		return false
	}
	current, err := filepath.Abs(agentPath())
	if err != nil {
		current = agentPath()
	}
	return strings.Contains(strings.ToLower(string(out)), strings.ToLower(current))
}

func configureServiceBinPathDirect() error {
	binPath := fmt.Sprintf(`"%s" "%s"`, agentPath(), configPath())
	if err := runCommand("sc", "config", serviceName, "binPath=", binPath, "start=", "delayed-auto"); err != nil {
		return fmt.Errorf("更新开机自启配置失败: %w", err)
	}
	return nil
}

func (a *App) StartService() (AppState, error) {
	if runtime.GOOS == "windows" && !serviceExists() {
		return a.GetState(), errors.New("开机自启未开启，请先开启开机自启")
	}
	if err := startServiceForControl(); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func (a *App) StopService() (AppState, error) {
	if runtime.GOOS == "windows" && !serviceExists() {
		return a.GetState(), errors.New("开机自启未开启")
	}
	if err := stopServiceForControl(); err != nil {
		return a.GetState(), err
	}
	time.Sleep(800 * time.Millisecond)
	if err := a.startAgentProcess(); err != nil {
		a.setLastError(err)
		return a.GetState(), err
	}
	return a.waitForReady(agentReadyLimit)
}

func (a *App) RestartService() (AppState, error) {
	if runtime.GOOS == "windows" && !serviceExists() {
		return a.GetState(), errors.New("开机自启未开启，请先开启开机自启")
	}
	if err := restartServiceForControl(); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func (a *App) UninstallService() (AppState, error) {
	if runtime.GOOS != "windows" {
		return a.GetState(), errors.New("开机自启仅支持 Windows")
	}
	if !serviceExists() {
		return a.GetState(), errors.New("开机自启未开启")
	}
	if err := removeServiceForUninstall(); err != nil {
		return a.GetState(), err
	}
	if !a.isAgentProcessRunning() {
		if _, err := os.Stat(configPath()); err == nil {
			_ = a.startAgentProcess()
		}
	}
	return a.GetState(), nil
}

func (a *App) Uninstall() (AppState, error) {
	a.setQuitting(true)
	if runtime.GOOS == "windows" {
		if err := removeServiceForUninstall(); err != nil {
			a.setQuitting(false)
			return a.GetState(), err
		}
	}
	_ = a.stopAgentProcess()
	_ = removeDesktopShortcut()
	currentExe, _ := os.Executable()
	targetDir := appDir()
	if err := validateAppDirForRemoval(targetDir); err != nil {
		a.setQuitting(false)
		return a.GetState(), err
	}
	_ = terminateProcessesUnderDir(targetDir)
	if strings.HasPrefix(strings.ToLower(currentExe), strings.ToLower(targetDir)) {
		if runtime.GOOS != "windows" {
			a.setQuitting(false)
			return a.GetState(), errors.New("当前程序正在配置目录中运行，无法删除自身目录")
		}
		if err := scheduleAppDirRemoval(targetDir); err != nil {
			a.setQuitting(false)
			return a.GetState(), err
		}
		go func() {
			time.Sleep(400 * time.Millisecond)
			wailsRuntime.Quit(a.ctx)
		}()
		return a.GetState(), nil
	}
	if err := removeAppDirWithRetry(targetDir); err != nil {
		a.setQuitting(false)
		return a.GetState(), err
	}
	go func() {
		time.Sleep(400 * time.Millisecond)
		wailsRuntime.Quit(a.ctx)
	}()
	return a.GetState(), nil
}

func (a *App) OpenConfigDir() error {
	return openPath(appDir())
}

func (a *App) OpenAdminPage() error {
	cfg, _, _ := loadAppConfig()
	if cfg.ServerDomain == "" {
		return errors.New("请先填写服务器域名")
	}
	return openPath(cfg.HTTPSBaseURL())
}

func (a *App) CopyRDPAddress() error {
	cfg, _, _ := loadAppConfig()
	rdp := cfg.RDPAddress()
	if rdp == "" {
		return errors.New("请先填写服务器域名和设备子域名")
	}
	wailsRuntime.ClipboardSetText(a.ctx, rdp)
	return nil
}

func (a *App) OpenLog() error {
	if err := ensureAppDir(); err != nil {
		return err
	}
	if _, err := os.Stat(logPath()); err != nil {
		if os.IsNotExist(err) {
			if err := os.WriteFile(logPath(), nil, 0644); err != nil {
				return err
			}
			return openLogFile(logPath())
		}
		return err
	}
	return openLogFile(logPath())
}

func (a *App) ClearLog() (AppState, error) {
	if err := ensureAppDir(); err != nil {
		return a.GetState(), err
	}
	if err := os.WriteFile(logPath(), nil, 0644); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func (a *App) StopCurrentConnection() (AppState, error) {
	if serviceStatus() == "running" {
		if err := stopServiceForControl(); err != nil {
			return a.GetState(), err
		}
		time.Sleep(800 * time.Millisecond)
		return a.GetState(), nil
	}
	if err := a.stopAgentProcess(); err != nil {
		return a.GetState(), err
	}
	return a.GetState(), nil
}

func ensureAppDir() error {
	return os.MkdirAll(appDir(), 0755)
}

func appDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		base = "."
	}
	return filepath.Join(base, appDirName)
}

func configPath() string {
	return filepath.Join(appDir(), "agent.yaml")
}

func agentPath() string {
	return versionedAgentPath(agentVersion)
}

func legacyAgentPath() string {
	return filepath.Join(appDir(), "agent.exe")
}

func agentDir() string {
	return filepath.Join(appDir(), "agent")
}

func versionedAgentPath(version string) string {
	version = safeFileToken(version)
	if version == "" {
		version = "unknown"
	}
	return filepath.Join(agentDir(), "agent-"+version+".exe")
}

func logPath() string {
	return filepath.Join(appDir(), "agent.log")
}

func guiPath() string {
	return filepath.Join(appDir(), "EdgeRDP.exe")
}

func loadAppConfig() (Config, bool, error) {
	if _, err := os.Stat(configPath()); err != nil {
		var cfg Config
		normalizeConfig(&cfg)
		return cfg, false, nil
	}
	cfg, err := loadConfig(configPath())
	if err != nil {
		var empty Config
		normalizeConfig(&empty)
		return empty, true, err
	}
	return *cfg, true, nil
}

func validateConnectConfig(cfg *Config) error {
	if cfg.ServerDomain == "" || cfg.Subdomain == "" || cfg.Password == "" {
		return errors.New("服务器域名、设备子域名和密码/密钥不能为空")
	}
	return nil
}

func saveConfigFile(cfg *Config) error {
	if err := ensureAppDir(); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(configPath(), data, 0600)
}

func readConfigSnapshot() ([]byte, bool, error) {
	data, err := os.ReadFile(configPath())
	if err == nil {
		return data, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, err
}

func restoreConfigSnapshot(data []byte, exists bool) error {
	if !exists {
		if err := os.Remove(configPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := ensureAppDir(); err != nil {
		return err
	}
	return os.WriteFile(configPath(), data, 0600)
}

func sameConfig(left, right Config) bool {
	normalizeConfig(&left)
	normalizeConfig(&right)
	return left.ServerDomain == right.ServerDomain &&
		left.Subdomain == right.Subdomain &&
		left.Password == right.Password &&
		left.TunnelPort == right.TunnelPort &&
		left.APIScheme == right.APIScheme &&
		left.HTTPFallbackPort == right.HTTPFallbackPort &&
		left.LocalRDP == right.LocalRDP &&
		left.AdminAddress == right.AdminAddress &&
		left.LogLevel == right.LogLevel &&
		left.PoolSize == right.PoolSize &&
		left.AutoStart == right.AutoStart
}

func sameLoginConfig(left, right Config) bool {
	normalizeConfig(&left)
	normalizeConfig(&right)
	return left.ServerDomain == right.ServerDomain &&
		left.Subdomain == right.Subdomain &&
		left.Password == right.Password &&
		left.APIScheme == right.APIScheme &&
		left.HTTPFallbackPort == right.HTTPFallbackPort
}

func boolPtr(value bool) *bool {
	v := value
	return &v
}

func writeAgentBinary() error {
	if len(embeddedAgentGzip) == 0 {
		return errors.New("GUI 未嵌入 agent.exe")
	}
	if err := ensureAppDir(); err != nil {
		return err
	}
	if err := os.MkdirAll(agentDir(), 0755); err != nil {
		return err
	}
	reader, err := gzip.NewReader(bytes.NewReader(embeddedAgentGzip))
	if err != nil {
		return fmt.Errorf("读取内置 agent 失败: %w", err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return fmt.Errorf("解压内置 agent 失败: %w", err)
	}
	targetPath := agentPath()
	tmpPath := filepath.Join(agentDir(), fmt.Sprintf("agent-%d.tmp", time.Now().UnixNano()))
	if err := os.WriteFile(tmpPath, data, 0755); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = cleanupOldAgents(targetPath)
	return nil
}

func ensureAgentBinary() error {
	info, err := os.Stat(agentPath())
	if err != nil {
		if os.IsNotExist(err) {
			return writeAgentBinary()
		}
		return err
	}
	if info.Size() <= 0 {
		return writeAgentBinary()
	}
	if err := writeAgentBinary(); err != nil {
		return nil
	}
	return nil
}

func cleanupOldAgents(keepPath string) error {
	entries, err := os.ReadDir(agentDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	type candidate struct {
		path string
		mod  time.Time
	}
	var list []candidate
	keepAbs, _ := filepath.Abs(keepPath)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(strings.ToLower(entry.Name()), "agent-") || !strings.HasSuffix(strings.ToLower(entry.Name()), ".exe") {
			continue
		}
		path := filepath.Join(agentDir(), entry.Name())
		abs, _ := filepath.Abs(path)
		if strings.EqualFold(abs, keepAbs) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		list = append(list, candidate{path: path, mod: info.ModTime()})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].mod.After(list[j].mod)
	})
	for i, item := range list {
		if i == 0 {
			continue
		}
		_ = os.Remove(item.path)
	}
	return nil
}

func safeFileToken(value string) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func copySelfToAppDir() error {
	if err := assertSelfIsNotOlderThanInstalled(); err != nil {
		return err
	}
	current, err := os.Executable()
	if err != nil {
		return err
	}
	if err := ensureAppDir(); err != nil {
		return err
	}
	target := guiPath()
	if samePath(current, target) {
		writeInstalledGUIVersion(guiVersion)
		protectInstalledGUI()
		return nil
	}
	if version, ok := installedGUIVersion(target); ok && compareVersion(version, guiVersion) > 0 {
		return fmt.Errorf("AppData Local 中已安装更新版本 %s，当前版本 %s 不会覆盖它", version, guiVersion)
	}
	if err := copyFileReplacingTarget(current, target, 0755); err != nil {
		return err
	}
	writeInstalledGUIVersion(guiVersion)
	protectInstalledGUI()
	return nil
}

func installedVersionPath() string {
	return filepath.Join(appDir(), "gui.version")
}

func writeInstalledGUIVersion(version string) {
	if strings.TrimSpace(version) == "" {
		return
	}
	_ = os.WriteFile(installedVersionPath(), []byte(strings.TrimSpace(version)), 0600)
}

func readInstalledGUIVersion() string {
	data, err := os.ReadFile(installedVersionPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func currentExecutableVersion(path string) string {
	if samePath(path, guiPath()) {
		if version := readInstalledGUIVersion(); version != "" {
			return version
		}
	}
	for _, record := range readGUIInstanceRecords() {
		if samePath(record.Path, path) && strings.TrimSpace(record.Version) != "" {
			return strings.TrimSpace(record.Version)
		}
	}
	return ""
}

func installedGUIVersion(path string) (string, bool) {
	if samePath(path, guiPath()) {
		if version := readInstalledGUIVersion(); version != "" {
			return version, true
		}
	}
	if version := currentExecutableVersion(path); version != "" {
		return version, true
	}
	return "", false
}

func assertSelfIsNotOlderThanInstalled() error {
	current, err := os.Executable()
	if err != nil || samePath(current, guiPath()) {
		return nil
	}
	if version, ok := installedGUIVersion(guiPath()); ok && compareVersion(version, guiVersion) > 0 {
		return fmt.Errorf("AppData Local 中已安装更新版本 %s，当前版本 %s 不会覆盖它", version, guiVersion)
	}
	return nil
}

func copyFileReplacingTarget(source, target string, perm os.FileMode) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := ensureAppDir(); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	_ = makeFileWritable(target)
	_ = os.Remove(target)
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func samePath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	return strings.EqualFold(aa, bb)
}

func validateAppDirForRemoval(targetDir string) error {
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return errors.New("无法定位 LOCALAPPDATA，已取消删除")
	}
	absLocal, err := filepath.Abs(localAppData)
	if err != nil {
		return err
	}
	if !strings.EqualFold(absTarget, filepath.Join(absLocal, appDirName)) {
		return errors.New("配置目录路径不符合预期，已取消删除")
	}
	return nil
}

func scheduleAppDirRemoval(targetDir string) error {
	if runtime.GOOS != "windows" {
		return errors.New("当前系统不支持退出后删除")
	}
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("edgerdp-uninstall-%d.ps1", time.Now().UnixNano()))
	script := fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
$target = %s
$serviceName = %s
Start-Sleep -Seconds 2
for ($i = 0; $i -lt 45; $i++) {
  sc.exe stop $serviceName | Out-Null
  sc.exe delete $serviceName | Out-Null
  attrib -R (Join-Path $target 'EdgeRDP.exe')
  Get-Process | ForEach-Object {
    $path = $null
    try { $path = $_.Path } catch {}
    if ($path -and $path.StartsWith($target, [System.StringComparison]::OrdinalIgnoreCase)) {
      Stop-Process -Id $_.Id -Force
    }
  }
  Remove-Item -LiteralPath $target -Recurse -Force
  if (-not (Test-Path -LiteralPath $target)) { break }
  Start-Sleep -Seconds 1
}
Remove-Item -LiteralPath $PSCommandPath -Force
`, quotePowerShellLiteral(absTarget), quotePowerShellLiteral(serviceName))
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return err
	}
	return launchPowerShellScript(scriptPath)
}

func removeAppDirWithRetry(targetDir string) error {
	var lastErr error
	for i := 0; i < 45; i++ {
		_ = terminateProcessesUnderDir(targetDir)
		_ = makeFileWritable(guiPath())
		if err := os.RemoveAll(targetDir); err != nil {
			lastErr = err
		} else if _, err := os.Stat(targetDir); os.IsNotExist(err) {
			return nil
		}
		time.Sleep(time.Second)
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("删除目录失败: %s", targetDir)
}

func (a *App) autoConnect() {
	time.Sleep(500 * time.Millisecond)
	a.mu.Lock()
	if a.autoTried {
		a.mu.Unlock()
		return
	}
	a.autoTried = true
	a.mu.Unlock()

	cfg, exists, err := loadAppConfig()
	if err != nil || !exists || cfg.ServerDomain == "" || cfg.Subdomain == "" || cfg.Password == "" {
		return
	}
	if serviceExists() {
		return
	}
	if ready, _, _ := checkAdminReady(&cfg); ready {
		return
	}
	if err := a.startAgentProcess(); err != nil {
		a.setLastError(err)
		return
	}
	state, err := a.waitForReady(agentReadyLimit)
	if err != nil {
		a.setLastError(err)
		return
	}
	if state.Connected && a.ctx != nil {
		time.Sleep(3 * time.Second)
		state = a.GetState()
		if !state.Connected {
			return
		}
		wailsRuntime.WindowHide(a.ctx)
	}
}

func (a *App) TryAutoHide() (AppState, error) {
	state := a.GetState()
	if state.Connected && a.ctx != nil {
		wailsRuntime.WindowHide(a.ctx)
	}
	return state, nil
}

func (a *App) startAgentProcess() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if serviceStatus() == "running" {
		return nil
	}
	if a.agentCmd != nil && a.agentCmd.Process != nil {
		if a.agentCmd.ProcessState == nil {
			a.lastError = ""
			return nil
		}
		a.agentCmd = nil
	}
	if err := ensureAgentBinary(); err != nil {
		return err
	}
	if _, err := os.Stat(configPath()); err != nil {
		return errors.New("请先填写并保存连接配置")
	}
	cmd := exec.Command(agentPath(), configPath())
	hideCommandWindow(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动本次连接失败: %w", err)
	}
	a.agentCmd = cmd
	a.agentStarted = time.Now()
	a.lastError = ""
	go func() {
		_ = cmd.Wait()
		a.mu.Lock()
		if a.agentCmd == cmd {
			a.agentCmd = nil
		}
		a.mu.Unlock()
	}()
	return nil
}

func (a *App) stopAgentProcess() error {
	a.mu.Lock()
	cmd := a.agentCmd
	a.agentCmd = nil
	a.lastError = ""
	a.mu.Unlock()
	cfg, exists, _ := loadAppConfig()
	if exists {
		if err := requestAgentShutdown(&cfg); err == nil {
			return nil
		}
	}
	if cmd == nil || cmd.Process == nil || cmd.ProcessState != nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !strings.Contains(strings.ToLower(err.Error()), "finished") {
		return err
	}
	return nil
}

func (a *App) isAgentProcessRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.agentCmd != nil && a.agentCmd.Process != nil && a.agentCmd.ProcessState == nil
}

func (a *App) runtimeStatus() string {
	if serviceStatus() == "running" {
		return "service_running"
	}
	if a.isAgentProcessRunning() {
		return "agent_starting"
	}
	return "idle"
}

func isServiceStartingOrRunning(status string) bool {
	return status == "running" || status == "installed"
}

func (a *App) waitForReady(limit time.Duration) (AppState, error) {
	deadline := time.Now().Add(limit)
	var lastState AppState
	var lastErr error
	for {
		lastState = a.GetState()
		if lastState.Connected {
			a.setLastError(nil)
			return lastState, nil
		}
		svcStatus := serviceStatus()
		if !a.isAgentProcessRunning() && !isServiceStartingOrRunning(svcStatus) {
			if lastState.LastError != "" {
				lastErr = errors.New(lastState.LastError)
			} else {
				lastErr = errors.New("agent 启动后已退出，请打开日志查看原因")
			}
			a.setLastError(lastErr)
			return a.GetState(), lastErr
		}
		if time.Now().After(deadline) {
			if lastState.LastError != "" {
				lastErr = errors.New(lastState.LastError)
			} else {
				lastErr = errors.New("连接已启动，但还未就绪，请稍后刷新或查看日志")
			}
			a.setLastError(lastErr)
			return a.GetState(), lastErr
		}
		time.Sleep(700 * time.Millisecond)
	}
}

func (a *App) setLastError(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil {
		a.lastError = ""
		return
	}
	a.lastError = err.Error()
}

func (a *App) beforeClose(ctx context.Context) bool {
	if a.isUpdating() || a.isQuitting() || a.isGUIOnlyExit() {
		return false
	}
	state := a.GetState()
	if state.Connected || a.isAgentProcessRunning() || state.ServiceStatus == "running" {
		wailsRuntime.WindowHide(ctx)
		return true
	}
	_ = a.stopAgentProcess()
	return false
}

func (a *App) ShowWindow() {
	if a.ctx != nil {
		wailsRuntime.WindowShow(a.ctx)
	}
}

func (a *App) Quit() {
	a.setQuitting(true)
	if serviceStatus() != "running" && !a.isUpdating() {
		_ = a.stopAgentProcess()
	}
	stopTray()
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
}

func (a *App) shutdown(ctx context.Context) {
	if serviceStatus() != "running" && !a.isUpdating() && !a.isGUIOnlyExit() {
		_ = a.stopAgentProcess()
	}
	removeCurrentGUIInstance()
	stopTray()
}

func (a *App) ExitGUIOnly() {
	a.setGUIOnlyExit(true)
	a.setQuitting(true)
	stopTray()
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
}

func (a *App) setUpdating(value bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.updating = value
}

func (a *App) isUpdating() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.updating
}

func (a *App) setQuitting(value bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.quitting = value
}

func (a *App) isQuitting() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.quitting
}

func (a *App) setGUIOnlyExit(value bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.guiOnlyExit = value
}

func (a *App) isGUIOnlyExit() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.guiOnlyExit
}

func checkConnection(cfg *Config) (bool, string, bool, error) {
	body, _ := json.Marshal(map[string]string{"password": cfg.Password, "subdomain": cfg.Subdomain})
	client := &http.Client{Timeout: 8 * time.Second}
	ready := false
	if adminReady, rdp, err := checkAdminReady(cfg); err == nil && adminReady {
		ready = true
		if rdp != "" {
			return true, rdp, true, nil
		}
	}
	var lastErr error
	for _, baseURL := range cfg.APIBaseCandidates() {
		resp, err := client.Post(baseURL+"/api/agent/login", "application/json", bytes.NewReader(body))
		if err != nil {
			lastErr = err
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("登录失败: %s", string(data))
			continue
		}
		var result map[string]any
		_ = json.Unmarshal(data, &result)
		if rdp, ok := result["rdp_address"].(string); ok && rdp != "" {
			return true, rdp, ready, nil
		}
		return true, cfg.RDPAddress(), ready, nil
	}
	return false, cfg.RDPAddress(), ready, lastErr
}

func checkAPILoginOnly(cfg *Config) (string, error) {
	body, _ := json.Marshal(map[string]string{"password": cfg.Password, "subdomain": cfg.Subdomain})
	client := &http.Client{Timeout: 8 * time.Second}
	var lastErr error
	for _, baseURL := range cfg.APIBaseCandidates() {
		resp, err := client.Post(baseURL+"/api/agent/login", "application/json", bytes.NewReader(body))
		if err != nil {
			lastErr = err
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("登录失败: %s", strings.TrimSpace(string(data)))
			continue
		}
		var result map[string]any
		_ = json.Unmarshal(data, &result)
		if rdp, ok := result["rdp_address"].(string); ok && rdp != "" {
			return rdp, nil
		}
		return cfg.RDPAddress(), nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的 API 地址")
	}
	return cfg.RDPAddress(), lastErr
}

func checkAdminReady(cfg *Config) (bool, string, error) {
	if cfg.AdminAddress == "" {
		return false, "", nil
	}
	client := &http.Client{Timeout: 900 * time.Millisecond}
	resp, err := client.Get("http://" + cfg.AdminAddress + "/api/status")
	if err != nil {
		return false, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, "", fmt.Errorf("admin status %d", resp.StatusCode)
	}
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, "", err
	}
	if serverDomain, _ := result["server_domain"].(string); !strings.EqualFold(serverDomain, cfg.ServerDomain) {
		return false, "", nil
	}
	if ready, _ := result["ready"].(bool); ready {
		if rdp, _ := result["rdp_address"].(string); rdp != "" {
			if cfg.RDPAddress() != "" && !strings.EqualFold(rdp, cfg.RDPAddress()) {
				return false, "", nil
			}
			return true, rdp, nil
		}
		return true, cfg.RDPAddress(), nil
	}
	return false, "", nil
}

func checkLocalRDPPort(addr string) (bool, string) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1:3389"
	}
	conn, err := net.DialTimeout("tcp", addr, 600*time.Millisecond)
	if err != nil {
		return false, "本地远程桌面端口未响应，请在 Windows 设置中打开远程桌面，并给当前账户设置密码"
	}
	_ = conn.Close()
	return true, "本地远程桌面端口可访问"
}

func currentUsername() string {
	if runtime.GOOS == "windows" {
		if v := strings.TrimSpace(os.Getenv("USERNAME")); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(os.Getenv("USER")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("USERNAME"))
}

func requestAgentShutdown(cfg *Config) error {
	if cfg.AdminAddress == "" {
		return errors.New("agent admin address is empty")
	}
	client := &http.Client{Timeout: 900 * time.Millisecond}
	resp, err := client.Post("http://"+cfg.AdminAddress+"/api/shutdown", "application/json", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("agent shutdown status %d", resp.StatusCode)
	}
	return nil
}

func serviceStatus() string {
	if runtime.GOOS != "windows" {
		return "unsupported"
	}
	out, err := runCommandOutput("sc", "query", serviceName)
	if err != nil {
		return "not_installed"
	}
	text := string(out)
	switch {
	case strings.Contains(text, "RUNNING"):
		return "running"
	case strings.Contains(text, "STOPPED"):
		return "stopped"
	default:
		return "installed"
	}
}

func serviceExists() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return runCommand("sc", "query", serviceName) == nil
}

func stopServiceIfExists() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	err := runCommand("sc", "stop", serviceName)
	if err != nil && strings.Contains(err.Error(), "服务没有启动") {
		return nil
	}
	return err
}

func deleteServiceIfExists() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	return runCommand("sc", "delete", serviceName)
}

func restartRunningService() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	return restartServiceForControl()
}

func startServiceForControl() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	if isProcessElevated() {
		return runCommand("sc", "start", serviceName)
	}
	return controlServiceElevated("start")
}

func stopServiceForControl() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	if isProcessElevated() {
		return stopServiceIfExists()
	}
	return controlServiceElevated("stop")
}

func restartServiceForControl() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	if isProcessElevated() {
		_ = stopServiceIfExists()
		time.Sleep(1500 * time.Millisecond)
		return runCommand("sc", "start", serviceName)
	}
	return controlServiceElevated("restart")
}

func removeServiceForUninstall() error {
	if runtime.GOOS != "windows" || !serviceExists() {
		return nil
	}
	if !isProcessElevated() {
		return removeServiceElevated()
	}
	if err := stopServiceIfExists(); err != nil {
		return err
	}
	time.Sleep(1500 * time.Millisecond)
	return deleteServiceIfExists()
}

func runCommand(name string, args ...string) error {
	out, err := runCommandOutput(name, args...)
	if err != nil {
		return friendlyCommandError(name, args, out, err)
	}
	return nil
}

func runCommandOutput(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	hideCommandWindow(cmd)
	out, err := cmd.CombinedOutput()
	return out, err
}

func friendlyCommandError(name string, args []string, out []byte, err error) error {
	if strings.EqualFold(name, "sc") {
		action := ""
		if len(args) > 0 {
			action = strings.ToLower(args[0])
		}
		switch action {
		case "create":
			return errors.New("开启开机自启失败")
		case "config":
			return errors.New("更新开机自启配置失败")
		case "start":
			if strings.Contains(string(out), "已经启动") || strings.Contains(strings.ToLower(string(out)), "already running") {
				return nil
			}
			return errors.New("启动开机自启服务失败")
		case "stop":
			if strings.Contains(string(out), "服务没有启动") || strings.Contains(strings.ToLower(string(out)), "has not been started") {
				return nil
			}
			return errors.New("停止开机自启服务失败")
		case "delete":
			return errors.New("关闭开机自启失败")
		}
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		if err != nil {
			text = err.Error()
		}
	}
	if text == "" {
		text = "命令执行失败"
	}
	return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), text)
}

func openPath(path string) error {
	if path == "" {
		return nil
	}
	var cmd *exec.Cmd
	visible := false
	if runtime.GOOS == "windows" {
		visible = true
		if strings.HasPrefix(strings.ToLower(path), "http://") || strings.HasPrefix(strings.ToLower(path), "https://") {
			cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
		} else {
			cmd = exec.Command("explorer.exe", path)
		}
	} else if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", path)
	} else {
		cmd = exec.Command("xdg-open", path)
	}
	if !visible {
		hideCommandWindow(cmd)
	}
	return cmd.Start()
}

func openLogFile(path string) error {
	if runtime.GOOS == "windows" {
		cmd := exec.Command("notepad.exe", path)
		return cmd.Start()
	}
	return openPath(path)
}

func desktopShortcutPath() string {
	desktop := filepath.Join(os.Getenv("USERPROFILE"), "Desktop")
	if desktop == "" {
		return ""
	}
	return filepath.Join(desktop, "EdgeRDP.lnk")
}

func createDesktopShortcut() error {
	if runtime.GOOS != "windows" {
		return nil
	}
	shortcut := desktopShortcutPath()
	if shortcut == "" {
		return nil
	}
	script := fmt.Sprintf(`
$w = New-Object -ComObject WScript.Shell
$s = $w.CreateShortcut(%q)
$s.TargetPath = %q
$s.WorkingDirectory = %q
$s.IconLocation = %q
$s.Save()
`, shortcut, guiPath(), appDir(), guiPath())
	return runPowerShell(script)
}

func removeDesktopShortcut() error {
	path := desktopShortcutPath()
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func runPowerShell(script string) error {
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script)
	hideCommandWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func launchPowerShellScript(scriptPath string) error {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", scriptPath)
	hideCommandWindow(cmd)
	return cmd.Start()
}

func quotePowerShellLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
