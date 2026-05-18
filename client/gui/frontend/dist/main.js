const api = window.go.main.App;

let state = null;
let toastTimer = null;
let formDirty = false;
let pendingConfirm = null;
let editingConnection = false;

const $ = (id) => document.getElementById(id);

const fields = {
  serverDomain: $('serverDomain'),
  subdomain: $('subdomain'),
  password: $('password'),
  tunnelPort: $('tunnelPort'),
  httpFallbackPort: $('httpFallbackPort'),
  apiScheme: $('apiScheme'),
  localRdp: $('localRdp'),
  logLevel: $('logLevel'),
  poolSize: $('poolSize'),
  updateUrl: $('updateUrl'),
  updateFollowServerDomain: $('updateFollowServerDomain'),
  autoCheckUpdate: $('autoCheckUpdate')
};

function configFromUI() {
  return {
    server_domain: cleanDomain(fields.serverDomain.value),
    subdomain: cleanSubdomain(fields.subdomain.value),
    password: fields.password.value,
    tunnel_port: Number(fields.tunnelPort.value || 4389),
    api_scheme: fields.apiScheme.value || 'auto',
    http_fallback_port: Number(fields.httpFallbackPort.value || 4390),
    local_rdp: fields.localRdp.value || '127.0.0.1:3389',
    admin_address: '127.0.0.1:17777',
    log_level: fields.logLevel.value || 'INFO',
    pool_size: Number(fields.poolSize.value || 3),
    auto_start: true,
    update_url: fields.updateUrl.value.trim(),
    update_follow_server_domain: fields.updateFollowServerDomain.checked,
    auto_check_update: fields.autoCheckUpdate.checked,
    last_update_check: state?.config?.last_update_check || ''
  };
}

function cleanDomain(value) {
  return value.trim().replace(/^https?:\/\//, '').replace(/\/$/, '');
}

function cleanSubdomain(value) {
  return value.trim().toLowerCase().replace(/^\.+|\.+$/g, '');
}

function predictedRdp() {
  const domain = cleanDomain(fields.serverDomain.value);
  const sub = cleanSubdomain(fields.subdomain.value);
  return domain && sub ? `${sub}.${domain}` : '-';
}

function fillConfig(cfg) {
  fields.serverDomain.value = cfg.server_domain || '';
  fields.subdomain.value = cfg.subdomain || '';
  fields.password.value = cfg.password || '';
  fields.tunnelPort.value = cfg.tunnel_port || 4389;
  fields.httpFallbackPort.value = cfg.http_fallback_port || 4390;
  fields.apiScheme.value = cfg.api_scheme || 'auto';
  fields.localRdp.value = cfg.local_rdp || '127.0.0.1:3389';
  fields.logLevel.value = cfg.log_level || 'INFO';
  fields.poolSize.value = cfg.pool_size || 3;
  fields.updateUrl.value = cfg.update_url || '';
  fields.updateFollowServerDomain.checked = !!cfg.update_follow_server_domain;
  fields.autoCheckUpdate.checked = cfg.auto_check_update !== false;
}

function render(nextState, options = {}) {
  state = nextState;
  if (!state.connected) {
    editingConnection = false;
  }
  const canFill = options.forceFill || !formDirty;
  if (canFill) {
    fillConfig(state.config || {});
    formDirty = false;
  }

  $('appDir').textContent = state.app_dir || '-';
  $('currentVersion').textContent = state.version || '-';
  $('lastUpdateCheck').textContent = state.config?.last_update_check || '-';
  $('rdpAddress').textContent = state.rdp_address || predictedRdp();
  $('windowsUser').textContent = state.windows_user || '-';
  $('serviceStatus').textContent = serviceText(state.service_status);
  const showConfigForm = !state.connected || editingConnection;
  $('connectedPanel').classList.toggle('hidden', !state.connected || showConfigForm);
  $('configForm').classList.toggle('hidden', !showConfigForm);
  $('backInfoBtn').classList.toggle('hidden', !state.connected);
  $('rdpWarning').classList.toggle('hidden', !!state.local_rdp_ready);
  $('rdpWarningText').textContent = state.local_rdp_message || '请打开远程桌面并设置账户密码';

  const dot = $('statusDot');
  dot.className = 'dot';
  if (state.connected) {
    dot.classList.add('ok');
    $('statusText').textContent = '已连接';
    $('statusSub').textContent = state.rdp_address || predictedRdp();
  } else if (state.runtime_status === 'agent_starting' || state.runtime_status === 'service_running') {
    $('statusText').textContent = '连接中';
    $('statusSub').textContent = state.last_error || '正在等待 agent 建立 tunnel';
  } else if (state.config_exists) {
    dot.classList.add('bad');
    $('statusText').textContent = '未连接';
    $('statusSub').textContent = state.last_error || '检查域名、子域名和密码/密钥';
  } else {
    $('statusText').textContent = '等待配置';
    $('statusSub').textContent = '填写三个核心信息后连接';
  }
}

function serviceText(value) {
  return ({
    running: '开机自启运行中',
    stopped: '开机自启已暂停',
    installed: '开机自启已激活',
    not_installed: '未激活开机自启',
    unsupported: '系统不支持'
  })[value] || value || '-';
}

async function refresh(options = {}) {
  try {
    render(await api.GetState(), options);
  } catch (err) {
    showToast(String(err), true);
  }
}

async function saveConfig() {
  const next = configFromUI();
  try {
    render(await api.SaveConfig({ config: next }), { forceFill: true });
    showToast('配置已保存');
  } catch (err) {
    showToast(String(err), true);
  }
}

async function saveUpdateSettings() {
  try {
    render(await api.SaveUpdateSettings({
      update_url: fields.updateUrl.value.trim(),
      update_follow_server_domain: fields.updateFollowServerDomain.checked,
      auto_check_update: fields.autoCheckUpdate.checked
    }), { forceFill: true });
    showToast('更新设置已保存');
  } catch (err) {
    showToast(String(err), true);
  }
}

function renderUpdateState(data) {
  $('currentVersion').textContent = data.current_version || state?.version || '-';
  $('availableVersion').textContent = data.manifest?.version || (data.available ? '有新版本' : '-');
  $('lastUpdateCheck').textContent = data.last_check || state?.config?.last_update_check || '-';
  $('updateNotes').textContent = data.manifest?.notes || data.message || '-';
  $('installUpdateBtn').disabled = !data.available;
}

async function checkUpdateNow() {
  const btn = $('checkUpdateBtn');
  const oldText = btn.textContent;
  btn.disabled = true;
  btn.textContent = '检查中...';
  try {
    const result = await api.CheckForUpdates(true);
    renderUpdateState(result);
    await refresh({ forceFill: false });
    showToast(result.message || '检查完成', !result.available && result.message?.includes('失败'));
  } catch (err) {
    showToast(String(err), true);
  } finally {
    btn.disabled = false;
    btn.textContent = oldText;
  }
}

async function installUpdateNow() {
  showToast('正在下载更新');
  try {
    await api.InstallUpdate();
  } catch (err) {
    showToast(String(err), true);
  }
}

async function connectNow() {
  const next = configFromUI();
  const btn = $('connectBtn');
  const oldText = btn.textContent;
  btn.disabled = true;
  btn.textContent = '连接中...';
  showToast('正在启动本次连接');
  try {
    const nextState = await api.Connect({ config: next });
    if (nextState.connected) {
      editingConnection = false;
    }
    render(nextState, { forceFill: true });
    if (state.connected) {
      showToast('本次连接已建立');
    } else {
      showToast('已启动连接，请稍后刷新状态');
    }
  } catch (err) {
    await refresh({ forceFill: false });
    showToast(String(err), true);
  } finally {
    btn.disabled = false;
    btn.textContent = oldText;
  }
}

async function callAction(fn, okText) {
  try {
    const result = await fn();
    if (result) render(result, { forceFill: !formDirty });
    showToast(okText);
  } catch (err) {
    showToast(String(err), true);
  }
}

function showToast(text, error = false) {
  const el = $('toast');
  el.textContent = text;
  el.className = error ? 'toast error' : 'toast';
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add('hidden'), error ? 5200 : 3000);
}

function showConfirm({ title, message, okText, onConfirm }) {
  pendingConfirm = onConfirm;
  $('confirmTitle').textContent = title;
  $('confirmMessage').textContent = message;
  $('confirmOk').textContent = okText || '确认';
  $('confirmOverlay').classList.remove('hidden');
}

function closeConfirm() {
  pendingConfirm = null;
  $('confirmOverlay').classList.add('hidden');
}

function switchTab(name) {
  document.querySelectorAll('.menu-item').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.tab === name);
  });
  document.querySelectorAll('.tab').forEach((tab) => tab.classList.remove('active'));
  $(`tab-${name}`).classList.add('active');
  $('menu').classList.add('hidden');
}

for (const input of [fields.serverDomain, fields.subdomain, fields.password]) {
  input.addEventListener('input', () => {
    formDirty = true;
    if (state?.connected) {
      editingConnection = true;
    }
    $('rdpAddress').textContent = predictedRdp();
  });
}

for (const input of [fields.tunnelPort, fields.httpFallbackPort, fields.apiScheme, fields.localRdp, fields.logLevel, fields.poolSize, fields.updateUrl]) {
  input.addEventListener('input', () => {
    formDirty = true;
  });
  input.addEventListener('change', () => {
    formDirty = true;
  });
}

for (const input of [fields.updateFollowServerDomain, fields.autoCheckUpdate]) {
  input.addEventListener('change', () => {
    formDirty = true;
  });
}

document.querySelectorAll('.menu-item').forEach((btn) => {
  btn.addEventListener('click', () => switchTab(btn.dataset.tab));
});

$('menuBtn').addEventListener('click', () => {
  $('menu').classList.toggle('hidden');
});

document.addEventListener('click', (event) => {
  if (!$('menu').contains(event.target) && !$('menuBtn').contains(event.target)) {
    $('menu').classList.add('hidden');
  }
});

$('configForm').addEventListener('submit', (event) => {
  event.preventDefault();
  connectNow();
});

$('advancedForm').addEventListener('submit', (event) => {
  event.preventDefault();
  saveConfig();
});

$('refreshBtn').addEventListener('click', () => refresh({ forceFill: true }));
$('copyBtn').addEventListener('click', () => callAction(api.CopyRDPAddress, '已复制 RDP 地址'));
$('editConfigBtn').addEventListener('click', () => {
  editingConnection = true;
  render(state, { forceFill: false });
});
$('backInfoBtn').addEventListener('click', () => {
  editingConnection = false;
  render(state, { forceFill: false });
});
$('openDirBtn').addEventListener('click', () => callAction(api.OpenConfigDir, '已打开配置目录'));
$('openAdminBtn').addEventListener('click', () => callAction(api.OpenAdminPage, '已打开管理员页面'));
$('openLogBtn').addEventListener('click', () => callAction(api.OpenLog, '已打开日志'));
$('clearLogBtn').addEventListener('click', () => callAction(api.ClearLog, '日志已清空'));
$('quitBtn').addEventListener('click', () => api.Quit());
$('saveUpdateSettingsBtn').addEventListener('click', () => saveUpdateSettings());
$('checkUpdateBtn').addEventListener('click', () => checkUpdateNow());
$('installUpdateBtn').addEventListener('click', () => {
  showConfirm({
    title: '安装更新',
    message: '程序会下载新版本，退出当前 GUI 后原地替换并重新启动。当前隧道会尽量保留；开机自启服务不会被停止。',
    okText: '安装',
    onConfirm: installUpdateNow
  });
});
$('installBtn').addEventListener('click', () => callAction(api.Install, '已移动并创建桌面入口'));
$('installServiceBtn').addEventListener('click', () => callAction(api.InstallService, '已激活开机自启'));
$('stopServiceBtn').addEventListener('click', () => callAction(api.StopService, '本次服务已暂停，已切换为本次连接'));
$('restartServiceBtn').addEventListener('click', () => callAction(api.RestartService, '本次服务已重启'));
$('uninstallServiceBtn').addEventListener('click', () => callAction(api.UninstallService, '已关闭开机自启'));
$('stopCurrentBtn').addEventListener('click', () => callAction(api.StopCurrentConnection, '本次连接已断开'));
$('uninstallBtn').addEventListener('click', () => {
  showConfirm({
    title: '卸载 EdgeRDP',
    message: '将停止本次连接，关闭开机自启，删除桌面入口和 AppData Local 配置目录。若当前程序从 AppData 启动，会自动退出后继续删除。',
    okText: '确认卸载',
    onConfirm: () => callAction(api.Uninstall, '已开始卸载')
  });
});
$('confirmCancel').addEventListener('click', closeConfirm);
$('confirmOverlay').addEventListener('click', (event) => {
  if (event.target === $('confirmOverlay')) closeConfirm();
});
$('confirmOk').addEventListener('click', () => {
  const action = pendingConfirm;
  closeConfirm();
  if (action) action();
});

refresh({ forceFill: true });
$('installUpdateBtn').disabled = true;
setInterval(() => refresh(), 8000);
