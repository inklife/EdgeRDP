import React, { useCallback, useEffect, useMemo, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  Activity,
  Clipboard,
  Eye,
  LayoutDashboard,
  LogOut,
  Monitor,
  RefreshCw,
  Save,
  Search,
  Settings,
  ShieldCheck,
  Upload,
  UserRound
} from "lucide-react";
import { ApiError, qs, request } from "./api";
import type {
  AuditLog,
  ConnectionSession,
  Device,
  DevicePage,
  Page,
  PublicConfig,
  Status,
  UpdateInfo,
  User
} from "./types";
import "./style.css";

type Tab = "dashboard" | "devices" | "sessions" | "audit" | "updates" | "settings" | "account";
type RouteParams = Record<string, string | number | boolean | undefined | null>;

const pageSize = 20;
const validTabs: Tab[] = ["dashboard", "devices", "sessions", "audit", "updates", "settings", "account"];
const tabAliases: Record<string, Tab> = { dashbroad: "dashboard" };

function parseTab(value: string): Tab | null {
  const key = value.replace(/^#\/?/, "").split(/[/?#]/)[0];
  if (validTabs.includes(key as Tab)) return key as Tab;
  return tabAliases[key] || null;
}

function tabFromLocation(): Tab {
  return parseTab(window.location.hash) || parseTab(window.location.pathname.split("/").filter(Boolean)[0] || "") || "dashboard";
}

function tabURL(tab: Tab, params?: RouteParams) {
  const query = params ? qs(params) : "";
  return `/#/${tab}${query ? `?${query}` : ""}`;
}

function routeQuery() {
  const hashQueryStart = window.location.hash.indexOf("?");
  if (hashQueryStart >= 0) return window.location.hash.slice(hashQueryStart);
  return window.location.search;
}

function routeParams() {
  const query = routeQuery();
  return new URLSearchParams(query.startsWith("?") ? query.slice(1) : query);
}

function canonicalizeURL(tab = tabFromLocation()) {
  const query = routeQuery();
  const nextURL = `/#/${tab}${query}`;
  if (`${window.location.pathname}${window.location.search}${window.location.hash}` !== nextURL) {
    window.history.replaceState(null, "", nextURL);
  }
  return tab;
}

function fmtTime(value?: string | null) {
  if (!value) return "-";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "-" : d.toLocaleString();
}

function errText(error: unknown) {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error) return error.message;
  return "请求失败";
}

function Badge({ value }: { value: string }) {
  const cls = value === "success" ? "good" : value === "failed" ? "bad" : value === "started" ? "warn" : "muted";
  const text: Record<string, string> = { success: "成功", failed: "失败", started: "进行中" };
  return <span className={`badge ${cls}`}>{text[value] || value || "-"}</span>;
}

function BoolBadge({ value, yes, no }: { value: boolean; yes: string; no: string }) {
  return <span className={`badge ${value ? "good" : "muted"}`}>{value ? yes : no}</span>;
}

function Pager({ page, pageSize, total, onPage }: { page: number; pageSize: number; total: number; onPage: (page: number) => void }) {
  const pages = Math.max(1, Math.ceil(total / pageSize));
  return (
    <div className="pager">
      <span className="muted">第 {page} / {pages} 页，共 {total} 条</span>
      <button className="small" disabled={page <= 1} onClick={() => onPage(page - 1)}>上一页</button>
      <button className="small" disabled={page >= pages} onClick={() => onPage(page + 1)}>下一页</button>
    </div>
  );
}

function App() {
  const [token, setToken] = useState(() => localStorage.getItem("token") || "");
  const [user, setUser] = useState<User | null>(null);
  const [config, setConfig] = useState<PublicConfig>({});
  const [tab, setTabState] = useState<Tab>(() => canonicalizeURL());
  const [login, setLogin] = useState({ username: "", password: "", captcha_answer: "" });
  const [captcha, setCaptcha] = useState<{ id: string; imageURL: string; nonce: number } | null>(null);
  const [loginError, setLoginError] = useState("");
  const [drawer, setDrawer] = useState<{ title: string; body: React.ReactNode } | null>(null);

  const api = useCallback(<T,>(path: string, init?: RequestInit) => request<T>(path, token, init), [token]);

  const setTab = useCallback((next: Tab, params?: RouteParams) => {
    setTabState(next);
    const nextURL = tabURL(next, params);
    if (`${window.location.pathname}${window.location.search}${window.location.hash}` !== nextURL) {
      window.history.pushState(null, "", nextURL);
      window.dispatchEvent(new Event("hashchange"));
    }
  }, []);

  useEffect(() => {
    request<PublicConfig>("/api/public/config", "").then(setConfig).catch(() => {});
  }, []);

  useEffect(() => {
    const syncTab = () => setTabState(canonicalizeURL());
    window.addEventListener("popstate", syncTab);
    window.addEventListener("hashchange", syncTab);
    syncTab();
    return () => {
      window.removeEventListener("popstate", syncTab);
      window.removeEventListener("hashchange", syncTab);
    };
  }, []);

  useEffect(() => {
    if (!token) return;
    api<User>("/api/me")
      .then(setUser)
      .catch(() => {
        localStorage.removeItem("token");
        setToken("");
      });
  }, [api, token]);

  async function doLogin() {
    setLoginError("");
    try {
      const data = await request<{ token: string; user: User }>("/api/login", "", {
        method: "POST",
        body: JSON.stringify({ ...login, captcha_id: captcha?.id || "" })
      });
      localStorage.setItem("token", data.token);
      setToken(data.token);
      setUser(data.user);
      setCaptcha(null);
      if (data.user.must_change_password) setTab("account");
    } catch (error) {
      const data = error instanceof ApiError ? error.data as { error?: string; requires_captcha?: boolean; captcha_id?: string; captcha_image_url?: string } : {};
      setLoginError(data.error || errText(error));
      if (data.requires_captcha && data.captcha_id && data.captcha_image_url) {
        setCaptcha({ id: data.captcha_id, imageURL: data.captcha_image_url, nonce: Date.now() });
        setLogin((prev) => ({ ...prev, captcha_answer: "" }));
      } else if (!data.requires_captcha) {
        setCaptcha(null);
      }
    }
  }

  function submitLogin(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void doLogin();
  }

  function refreshCaptchaImage() {
    setCaptcha((prev) => prev ? { ...prev, nonce: Date.now() } : prev);
  }

  async function logout() {
    await api("/api/logout", { method: "POST" }).catch(() => {});
    localStorage.removeItem("token");
    setToken("");
    setUser(null);
  }

  const captchaSrc = captcha ? `${captcha.imageURL}${captcha.imageURL.includes("?") ? "&" : "?"}t=${captcha.nonce}` : "";

  if (!token || !user) {
    return (
      <div className="login">
        <h1>EdgeRDP 管理后台</h1>
        <p>登录后管理设备、凭据、连接日志与客户端发布。</p>
        <form className="stack" onSubmit={submitLogin}>
          <input autoComplete="username" placeholder="用户名" value={login.username} onChange={(e) => setLogin({ ...login, username: e.target.value })} />
          <input type="password" autoComplete="current-password" placeholder="密码" value={login.password} onChange={(e) => setLogin({ ...login, password: e.target.value })} />
          {captcha && (
            <div className="stack">
              <div className="captcha-row">
                <img className="captcha-img" src={captchaSrc} alt="验证码" />
                <button className="small icon-btn" type="button" title="刷新验证码" onClick={refreshCaptchaImage}><RefreshCw size={14} /></button>
              </div>
              <input inputMode="numeric" placeholder="验证码答案" value={login.captcha_answer} onChange={(e) => setLogin({ ...login, captcha_answer: e.target.value })} />
            </div>
          )}
          <button className="primary" type="submit">登录</button>
          <div className="error">{loginError}</div>
        </form>
      </div>
    );
  }

  const nav = [
    ["dashboard", LayoutDashboard, "仪表盘"],
    ["devices", Monitor, "设备管理"],
    ["sessions", Activity, "连接日志"],
    ["audit", ShieldCheck, "审计日志"],
    ["updates", Upload, "客户端更新"],
    ["settings", Settings, "服务配置"],
    ["account", UserRound, "账号设置"]
  ] as const;
  const titles: Record<Tab, [string, string]> = {
    dashboard: ["仪表盘", "运营状态总览"],
    devices: ["设备管理", "搜索、分页、启停设备与管理凭据"],
    sessions: ["连接日志", "RDP 入口连接、路由与失败阶段"],
    audit: ["审计日志", "管理员登录、账号与设备操作记录"],
    updates: ["客户端更新", "发布 Windows GUI 更新包"],
    settings: ["服务配置", "当前公开地址与 Agent 配置示例"],
    account: ["账号设置", "修改管理员用户名和密码"]
  };

  return (
    <div className="shell">
      <aside className="side">
        <div className="brand">EdgeRDP</div>
        <nav className="nav">
          {nav.map(([key, Icon, label]) => (
            <a key={key} className={tab === key ? "active" : ""} href={tabURL(key)} onClick={(event) => { event.preventDefault(); setTab(key); }}>
              <Icon size={16} /> {label}
            </a>
          ))}
          <button onClick={logout}><LogOut size={16} /> 退出登录</button>
        </nav>
      </aside>
      <main className="main">
        <div className="topbar">
          <div>
            <h2>{titles[tab][0]}</h2>
            <div className="muted">{titles[tab][1]}</div>
          </div>
          <div className="muted">{user.username}</div>
        </div>
        {tab === "dashboard" && <Dashboard api={api} setTab={setTab} />}
        {tab === "devices" && <Devices api={api} config={config} openDrawer={setDrawer} />}
        {tab === "sessions" && <Sessions api={api} openDrawer={setDrawer} />}
        {tab === "audit" && <Audit api={api} />}
        {tab === "updates" && <Updates api={api} />}
        {tab === "settings" && <SettingsView config={config} />}
        {tab === "account" && <Account api={api} user={user} setUser={setUser} />}
      </main>
      {drawer && (
        <div className="drawer" onClick={() => setDrawer(null)}>
          <div className="drawer-card" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head"><h3>{drawer.title}</h3><button onClick={() => setDrawer(null)}>关闭</button></div>
            {drawer.body}
          </div>
        </div>
      )}
    </div>
  );
}

function Dashboard({ api, setTab }: { api: <T>(path: string, init?: RequestInit) => Promise<T>; setTab: (tab: Tab, params?: RouteParams) => void }) {
  const [status, setStatus] = useState<Status | null>(null);
  const [sessions, setSessions] = useState<ConnectionSession[]>([]);

  useEffect(() => {
    api<Status>("/api/status").then(setStatus).catch(() => {});
    api<Page<ConnectionSession>>("/api/sessions?page=1&page_size=8").then((data) => setSessions(data.items || [])).catch(() => {});
  }, [api]);

  return (
    <section className="grid">
      <div className="stats">
        <a className="stat" href={tabURL("devices")} onClick={(event) => { event.preventDefault(); setTab("devices"); }} aria-label="查看全部设备">
          <b>{status?.total_devices ?? "-"}</b><span className="muted">总设备</span>
        </a>
        <a className="stat" href={tabURL("devices", { online: true })} onClick={(event) => { event.preventDefault(); setTab("devices", { online: true }); }} aria-label="查看在线设备">
          <b>{status?.online_devices ?? "-"}</b><span className="muted">在线设备</span>
        </a>
        <a className="stat" href={tabURL("sessions")} onClick={(event) => { event.preventDefault(); setTab("sessions"); }} aria-label="查看连接日志">
          <b>{status?.total_sessions ?? "-"}</b><span className="muted">连接日志</span>
        </a>
        <a className="stat" href={tabURL("sessions", { status: "failed" })} onClick={(event) => { event.preventDefault(); setTab("sessions", { status: "failed" }); }} aria-label="查看失败连接">
          <b>{status?.failed_sessions ?? "-"}</b><span className="muted">失败连接</span>
        </a>
      </div>
      <div className="panel">
        <div className="panel-head"><h3>最近连接</h3><button className="small" onClick={() => setTab("sessions")}>查看全部</button></div>
        <div className="panel-body">
          <table><thead><tr><th>时间</th><th>设备</th><th>SNI</th><th>客户端</th><th>状态</th></tr></thead>
            <tbody>{sessions.length ? sessions.map((s) => <tr key={s.id}><td>{fmtTime(s.started_at)}</td><td>{s.device_name || s.device_id || "-"}</td><td><code>{s.sni || "-"}</code></td><td>{s.client_ip || "-"}</td><td><Badge value={s.status} /></td></tr>) : <tr><td colSpan={5} className="muted">暂无连接日志</td></tr>}</tbody></table>
        </div>
      </div>
    </section>
  );
}

function Devices({ api, config, openDrawer }: { api: <T>(path: string, init?: RequestInit) => Promise<T>; config: PublicConfig; openDrawer: (drawer: { title: string; body: React.ReactNode } | null) => void }) {
  const [page, setPage] = useState(1);
  const [data, setData] = useState<DevicePage | null>(null);
  const [filters, setFilters] = useState(() => {
    const params = routeParams();
    return { q: params.get("q") || "", online: params.get("online") || "", enabled: params.get("enabled") || "" };
  });
  const [formOpen, setFormOpen] = useState(false);
  const [newDevice, setNewDevice] = useState({ name: "", subdomain: "" });
  const [editing, setEditing] = useState<Device | null>(null);

  const load = useCallback((nextPage = page) => {
    const query = qs({ page: nextPage, page_size: pageSize, ...filters });
    api<DevicePage>(`/api/devices?${query}`).then((next) => {
      setData(next);
      setPage(next.page);
    }).catch(() => {});
  }, [api, filters, page]);

  useEffect(() => { load(page); }, [load, page]);
  useEffect(() => {
    const syncFilters = () => {
      const params = routeParams();
      setFilters({ q: params.get("q") || "", online: params.get("online") || "", enabled: params.get("enabled") || "" });
      setPage(1);
    };
    window.addEventListener("popstate", syncFilters);
    window.addEventListener("hashchange", syncFilters);
    return () => {
      window.removeEventListener("popstate", syncFilters);
      window.removeEventListener("hashchange", syncFilters);
    };
  }, []);

  const rdpAddress = (subdomain: string) => `${subdomain}.${config.server_domain || location.hostname}`;
  const credentialDrawer = (credential: string) => (
    <div>
      <div className="notice">请把该凭据写入对应 agent 配置。复制后请妥善保存。</div>
      <p><code>{credential}</code><button className="small icon-btn" title="复制" onClick={() => navigator.clipboard.writeText(credential)}><Clipboard size={14} /></button></p>
    </div>
  );

  async function createDevice() {
    const res = await api<{ device: Device; credential: string }>("/api/devices", { method: "POST", body: JSON.stringify(newDevice) });
    setNewDevice({ name: "", subdomain: "" });
    setFormOpen(false);
    load(1);
    openDrawer({ title: "设备已创建", body: credentialDrawer(res.credential) });
  }

  async function saveDevice() {
    if (!editing) return;
    await api<Device>(`/api/devices/${editing.id}`, { method: "PUT", body: JSON.stringify(editing) });
    setEditing(null);
    load(page);
  }

  async function viewCredential(id: number) {
    const res = await api<{ credential: string }>(`/api/devices/${id}/credential`);
    openDrawer({ title: "设备凭据", body: credentialDrawer(res.credential) });
  }

  async function customCredential(id: number) {
    const credential = prompt("输入新的设备密码/密钥，至少 8 个字符");
    if (!credential) return;
    const res = await api<{ credential: string }>(`/api/devices/${id}/credential`, { method: "PUT", body: JSON.stringify({ credential }) });
    openDrawer({ title: "设备凭据已更新", body: credentialDrawer(res.credential) });
    load(page);
  }

  async function resetCredential(id: number) {
    if (!confirm("重置后旧凭据会立即失效，并断开当前 agent 连接。继续？")) return;
    const res = await api<{ credential: string }>(`/api/devices/${id}/credential`, { method: "POST" });
    openDrawer({ title: "新设备凭据", body: credentialDrawer(res.credential) });
    load(page);
  }

  async function toggleDevice(device: Device) {
    const enabled = !device.enabled;
    if (!enabled && !confirm("临时禁用后该子域名将拒绝新的 agent/RDP 连接，并断开当前连接。继续？")) return;
    await api<Device>(`/api/devices/${device.id}`, {
      method: "PUT",
      body: JSON.stringify({
        name: device.name,
        subdomain: device.subdomain,
        enabled
      })
    });
    load(page);
  }

  async function deleteDevice(id: number) {
    if (!confirm("确定删除该设备？")) return;
    await api(`/api/devices/${id}`, { method: "DELETE" });
    load(page);
  }

  return (
    <section className="grid">
      <div className="panel">
        <div className="panel-head"><h3>设备列表</h3><button className="primary small" onClick={() => setFormOpen(!formOpen)}>添加设备</button></div>
        {formOpen && <div className="panel-body"><div className="form-grid"><Field label="名称"><input value={newDevice.name} onChange={(e) => setNewDevice({ ...newDevice, name: e.target.value })} /></Field><Field label="子域名"><input value={newDevice.subdomain} onChange={(e) => setNewDevice({ ...newDevice, subdomain: e.target.value })} /></Field><div className="full actions"><button className="primary" onClick={createDevice}>保存</button></div></div></div>}
        <div className="panel-body">
          <div className="toolbar">
            <input placeholder="搜索名称、子域名、版本" value={filters.q} onChange={(e) => setFilters({ ...filters, q: e.target.value })} />
            <select value={filters.online} onChange={(e) => setFilters({ ...filters, online: e.target.value })}><option value="">在线状态</option><option value="true">在线</option><option value="false">离线</option></select>
            <select value={filters.enabled} onChange={(e) => setFilters({ ...filters, enabled: e.target.value })}><option value="">启用状态</option><option value="true">启用</option><option value="false">禁用</option></select>
            <button onClick={() => load(1)}><Search size={15} />筛选</button>
          </div>
          <table><thead><tr><th>ID</th><th>名称</th><th>RDP 地址</th><th>隧道</th><th>状态</th><th>版本</th><th>操作</th></tr></thead>
            <tbody>{data?.items?.length ? data.items.map((d) => <tr key={d.id}><td>{d.id}</td><td><b>{d.name}</b><br /><span className="muted">{d.subdomain}</span></td><td><code>{rdpAddress(d.subdomain)}</code><button className="small icon-btn" title="复制" onClick={() => navigator.clipboard.writeText(rdpAddress(d.subdomain))}><Clipboard size={14} /></button></td><td>{d.tunnel_port || "-"}</td><td><BoolBadge value={d.online} yes="在线" no="离线" /> {d.enabled ? <span className="badge good">启用</span> : <span className="badge bad">禁用</span>}</td><td>{d.agent_version || "-"}</td><td><div className="actions"><button className="small" onClick={() => setEditing(d)}>编辑</button><button className="small" onClick={() => toggleDevice(d)}>{d.enabled ? "禁用" : "启用"}</button><button className="small" title="查看凭据" onClick={() => viewCredential(d.id)}><Eye size={14} /></button><button className="small" onClick={() => customCredential(d.id)}>自定义</button><button className="small" title="重置凭据" onClick={() => resetCredential(d.id)}><RefreshCw size={14} /></button><button className="small danger" onClick={() => deleteDevice(d.id)}>删除</button></div></td></tr>) : <tr><td colSpan={7} className="muted">暂无设备</td></tr>}</tbody></table>
        </div>
        {data && <Pager page={data.page} pageSize={data.page_size} total={data.total} onPage={setPage} />}
      </div>
      {editing && <div className="drawer"><div className="drawer-card"><div className="drawer-head"><h3>编辑设备</h3><button onClick={() => setEditing(null)}>关闭</button></div><div className="form-grid"><Field label="名称"><input value={editing.name} onChange={(e) => setEditing({ ...editing, name: e.target.value })} /></Field><Field label="子域名"><input value={editing.subdomain} onChange={(e) => setEditing({ ...editing, subdomain: e.target.value })} /></Field><Field label="状态"><select value={String(editing.enabled)} onChange={(e) => setEditing({ ...editing, enabled: e.target.value === "true" })}><option value="true">启用</option><option value="false">禁用</option></select></Field><div className="full actions"><button className="primary" onClick={saveDevice}><Save size={15} />保存</button></div></div></div></div>}
    </section>
  );
}

function Sessions({ api, openDrawer }: { api: <T>(path: string, init?: RequestInit) => Promise<T>; openDrawer: (drawer: { title: string; body: React.ReactNode } | null) => void }) {
  const [page, setPage] = useState(1);
  const [data, setData] = useState<Page<ConnectionSession> | null>(null);
  const [filters, setFilters] = useState(() => {
    const params = routeParams();
    return { q: params.get("q") || "", status: params.get("status") || "", device_id: params.get("device_id") || "", from: params.get("from") || "" };
  });
  const load = useCallback((nextPage = page) => {
    api<Page<ConnectionSession>>(`/api/sessions?${qs({ page: nextPage, page_size: pageSize, ...filters })}`).then((next) => { setData(next); setPage(next.page); }).catch(() => {});
  }, [api, filters, page]);
  useEffect(() => { load(page); }, [load, page]);
  useEffect(() => {
    const syncFilters = () => {
      const params = routeParams();
      setFilters({ q: params.get("q") || "", status: params.get("status") || "", device_id: params.get("device_id") || "", from: params.get("from") || "" });
      setPage(1);
    };
    window.addEventListener("popstate", syncFilters);
    window.addEventListener("hashchange", syncFilters);
    return () => {
      window.removeEventListener("popstate", syncFilters);
      window.removeEventListener("hashchange", syncFilters);
    };
  }, []);

  function showSession(s: ConnectionSession) {
    const rows = [["ID", s.id], ["设备", s.device_name || s.device_id || "-"], ["SNI", s.sni || "-"], ["客户端", `${s.client_ip || "-"}${s.client_port ? ":" + s.client_port : ""}`], ["后端", s.backend_address || "-"], ["开始时间", fmtTime(s.started_at)], ["结束时间", fmtTime(s.ended_at)], ["耗时", s.duration_ms == null ? "-" : `${s.duration_ms} ms`], ["状态", s.status], ["失败阶段", s.failure_stage || "-"], ["失败原因", s.failure_reason || "-"], ["上行字节", s.bytes_client_to_backend || 0], ["下行字节", s.bytes_backend_to_client || 0]];
    openDrawer({ title: "连接详情", body: <div>{rows.map(([k, v]) => <div className="kv" key={String(k)}><b>{k}</b><span>{String(v)}</span></div>)}</div> });
  }

  return <section className="grid"><div className="panel"><div className="panel-head"><h3>连接日志</h3></div><div className="panel-body"><div className="toolbar session-toolbar"><input placeholder="搜索客户端、SNI、设备" value={filters.q} onChange={(e) => setFilters({ ...filters, q: e.target.value })} /><select value={filters.status} onChange={(e) => setFilters({ ...filters, status: e.target.value })}><option value="">状态</option><option value="success">成功</option><option value="failed">失败</option><option value="started">进行中</option></select><input type="number" min="1" placeholder="设备 ID" value={filters.device_id} onChange={(e) => setFilters({ ...filters, device_id: e.target.value })} /><input type="date" value={filters.from} onChange={(e) => setFilters({ ...filters, from: e.target.value })} /><button onClick={() => load(1)}><Search size={15} />筛选</button></div><table><thead><tr><th>开始时间</th><th>设备</th><th>SNI</th><th>客户端</th><th>后端</th><th>状态</th><th>操作</th></tr></thead><tbody>{data?.items?.length ? data.items.map((s) => <tr key={s.id}><td>{fmtTime(s.started_at)}</td><td>{s.device_name || s.device_id || "-"}</td><td><code>{s.sni || "-"}</code></td><td>{s.client_ip}{s.client_port ? `:${s.client_port}` : ""}</td><td>{s.backend_address || "-"}</td><td><Badge value={s.status} />{s.failure_reason && <><br /><span className="muted">{s.failure_reason}</span></>}</td><td><button className="small" onClick={() => showSession(s)}>详情</button></td></tr>) : <tr><td colSpan={7} className="muted">暂无连接日志</td></tr>}</tbody></table></div>{data && <Pager page={data.page} pageSize={data.page_size} total={data.total} onPage={setPage} />}</div></section>;
}

function Audit({ api }: { api: <T>(path: string, init?: RequestInit) => Promise<T> }) {
  const [page, setPage] = useState(1);
  const [data, setData] = useState<Page<AuditLog> | null>(null);
  const [filters, setFilters] = useState({ q: "", event_type: "", result: "" });
  const load = useCallback((nextPage = page) => {
    api<Page<AuditLog>>(`/api/audit-logs?${qs({ page: nextPage, page_size: pageSize, ...filters })}`).then((next) => { setData(next); setPage(next.page); }).catch(() => {});
  }, [api, filters, page]);
  useEffect(() => { load(page); }, [load, page]);
  return <section className="grid"><div className="panel"><div className="panel-head"><h3>审计日志</h3></div><div className="panel-body"><div className="toolbar audit-toolbar"><input placeholder="搜索用户、IP、消息" value={filters.q} onChange={(e) => setFilters({ ...filters, q: e.target.value })} /><select value={filters.event_type} onChange={(e) => setFilters({ ...filters, event_type: e.target.value })}><option value="">事件类型</option><option value="login">登录</option><option value="logout">退出</option><option value="device_create">创建设备</option><option value="device_update">更新设备</option><option value="device_delete">删除设备</option><option value="credential_view">查看凭据</option><option value="credential_update">自定义凭据</option><option value="credential_reset">重置凭据</option><option value="account_update">账号修改</option><option value="update_publish">更新发布</option></select><select value={filters.result} onChange={(e) => setFilters({ ...filters, result: e.target.value })}><option value="">结果</option><option value="success">成功</option><option value="failed">失败</option><option value="locked">锁定</option><option value="captcha_error">验证码错误</option></select><button onClick={() => load(1)}><Search size={15} />筛选</button></div><table><thead><tr><th>时间</th><th>事件</th><th>结果</th><th>用户/IP</th><th>目标</th><th>消息</th></tr></thead><tbody>{data?.items?.length ? data.items.map((a) => <tr key={a.id}><td>{fmtTime(a.created_at)}</td><td>{a.event_type}</td><td><Badge value={a.result} /></td><td>{a.username || "-"}<br /><span className="muted">{a.ip_address || "-"}</span></td><td>{a.target_type || "-"}{a.target_id ? ` #${a.target_id}` : ""}</td><td>{a.message || "-"}</td></tr>) : <tr><td colSpan={6} className="muted">暂无审计日志</td></tr>}</tbody></table></div>{data && <Pager page={data.page} pageSize={data.page_size} total={data.total} onPage={setPage} />}</div></section>;
}

function Updates({ api }: { api: <T>(path: string, init?: RequestInit) => Promise<T> }) {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [message, setMessage] = useState("");
  const [form, setForm] = useState({ version: "", channel: "stable", notes: "" });
  const [file, setFile] = useState<File | null>(null);
  const load = useCallback(() => api<UpdateInfo>("/api/updates/client").then((next) => {
    setInfo(next);
    setForm((prev) => ({ ...prev, version: prev.version || next.next_version || "" }));
  }).catch(() => {}), [api]);
  useEffect(() => { load(); }, [load]);
  async function upload() {
    const version = form.version.trim();
    if (!version || !file) {
      setMessage("请确认版本号并选择 exe 文件");
      return;
    }
    setMessage("正在上传...");
    const body = new FormData();
    body.append("version", version);
    body.append("channel", form.channel.trim() || "stable");
    body.append("notes", form.notes);
    body.append("file", file);
    try {
      const result = await api<{ manifest: { version: string } }>("/api/updates/client", { method: "POST", body });
      setMessage(`已发布 ${result.manifest.version}`);
      setFile(null);
      load();
    } catch (error) {
      setMessage(errText(error));
    }
  }
  const signatureMode = info?.signature_mode === "hmac-sha256" ? "HMAC-SHA256" : info?.signature_mode || "-";
  const publishRows = [["建议版本", info?.next_version || "-"], ["签名模式", signatureMode], ["平台", info?.platform || "windows-amd64"]];
  const rows = info?.configured && info.manifest ? [["版本", info.manifest.version], ["通道", info.manifest.channel], ["平台", info.manifest.platform], ["Manifest", info.url], ["下载地址", info.manifest.url], ["SHA256", info.manifest.sha256], ["签名", info.manifest.signature || "-"], ["大小", `${info.manifest.size || 0} bytes`], ["发布时间", fmtTime(info.manifest.published_at)], ["说明", info.manifest.notes || "-"]] : [["状态", "尚未发布"], ["Manifest", info?.url || "-"]];
  return (
    <section className="grid">
      <div className="panel">
        <div className="panel-head"><h3>发布 Windows GUI 更新</h3></div>
        <div className="panel-body">
          <div className="auto-meta">
            {publishRows.map(([k, v]) => <div className="kv" key={k}><b>{k}</b><span><code>{v}</code></span></div>)}
          </div>
          <div className="form-grid">
            <Field label="版本号"><input value={form.version} onChange={(e) => setForm({ ...form, version: e.target.value })} /></Field>
            <Field label="通道"><input value={form.channel} onChange={(e) => setForm({ ...form, channel: e.target.value })} /></Field>
            <Field label="更新文件"><input type="file" accept=".exe" onChange={(e) => setFile(e.target.files?.[0] || null)} /></Field>
            <Field label="更新说明" full><textarea value={form.notes} onChange={(e) => setForm({ ...form, notes: e.target.value })} /></Field>
            <div className="full actions"><button className="primary" onClick={upload}><Upload size={15} />上传并发布</button><span className="muted">{message}</span></div>
          </div>
        </div>
      </div>
      <div className="panel">
        <div className="panel-head"><h3>当前发布</h3></div>
        <div className="panel-body">{rows.map(([k, v]) => <div className="kv" key={k}><b>{k}</b><span><code>{v}</code></span></div>)}</div>
      </div>
    </section>
  );
}

function SettingsView({ config }: { config: PublicConfig }) {
  const rows = [["服务器域名", config.server_domain || "-"], ["Web 入口", config.web_url || "-"], ["HTTP 备用", config.admin_http_url || "-"], ["Tunnel 地址", config.tunnel_address || "-"], ["RDP 地址格式", config.rdp_address_format || "-"], ["HTTPS", config.https_enabled ? config.https_provider || "enabled" : "disabled"], ["更新清单", config.update_url || "-"]];
  const sample = `server_domain: "${config.server_domain || location.hostname}"
subdomain: "your-subdomain"
password: "your-device-password-or-key"
tunnel_port: ${config.tunnel_port || 4389}
api_scheme: "auto"
http_fallback_port: ${config.http_fallback_port || 4390}
local_rdp: "127.0.0.1:3389"
log_level: "INFO"
pool_size: 3
auto_start: true`;
  return <section className="grid"><div className="panel"><div className="panel-head"><h3>服务配置</h3></div><div className="panel-body">{rows.map(([k, v]) => <div className="kv" key={k}><b>{k}</b><span><code>{v}</code></span></div>)}</div></div><div className="panel"><div className="panel-head"><h3>Agent 配置示例</h3><button className="small icon-btn" title="复制" onClick={() => navigator.clipboard.writeText(sample)}><Clipboard size={14} /></button></div><div className="panel-body"><pre className="code">{sample}</pre></div></div></section>;
}

function Account({ api, user, setUser }: { api: <T>(path: string, init?: RequestInit) => Promise<T>; user: User; setUser: (user: User) => void }) {
  const [form, setForm] = useState({ username: user.username, current_password: "", new_password: "", confirm: "" });
  const [message, setMessage] = useState("");
  async function save() {
    setMessage("");
    if (form.new_password && form.new_password !== form.confirm) {
      setMessage("两次输入的新密码不一致");
      return;
    }
    try {
      const next = await api<User>("/api/me", { method: "PUT", body: JSON.stringify(form) });
      setUser(next);
      setForm({ username: next.username, current_password: "", new_password: "", confirm: "" });
      setMessage("已保存");
    } catch (error) {
      setMessage(errText(error));
    }
  }
  return <section className="grid">{user.must_change_password && <div className="notice">当前账号仍使用初始密码策略，请修改密码后继续运营。</div>}<div className="panel"><div className="panel-head"><h3>账号设置</h3></div><div className="panel-body"><div className="form-grid"><Field label="用户名"><input value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></Field><Field label="当前密码"><input type="password" value={form.current_password} onChange={(e) => setForm({ ...form, current_password: e.target.value })} /></Field><Field label="新密码"><input type="password" value={form.new_password} onChange={(e) => setForm({ ...form, new_password: e.target.value })} /></Field><Field label="确认新密码"><input type="password" value={form.confirm} onChange={(e) => setForm({ ...form, confirm: e.target.value })} /></Field><div className="full actions"><button className="primary" onClick={save}><Save size={15} />保存账号</button><span className="muted">{message}</span></div></div></div></div></section>;
}

function Field({ label, full, children }: { label: string; full?: boolean; children: React.ReactNode }) {
  return <div className={`field ${full ? "full" : ""}`}><label>{label}</label>{children}</div>;
}

createRoot(document.getElementById("root")!).render(<App />);
