# EdgeRDP

中文 | [English](detailed-guide.md) | [返回首页](../README_CN.md)

EdgeRDP 是一个轻量级、自托管的 Windows RDP 接入网关。被控 Windows 主机主动连接到 Gateway，访问者在任意 Windows 电脑上使用系统自带的“远程桌面连接”输入 `设备子域名.server_domain`，即可进入对应主机的本地 RDP 服务。

> 当前项目更适合自用、内网运维或小规模受控部署。上线公网前请自行完成访问控制、主机加固、日志留存和备份策略。

## 快速说明

典型连接地址：

```text
office-pc.desk.example.com
```

整体链路：

```text
mstsc
  -> office-pc.desk.example.com:3389
  -> EdgeRDP RDP Router
  -> 127.0.0.1:<device_tunnel_port>
  -> EdgeRDP Tunnel Manager
  -> Windows Agent
  -> 127.0.0.1:3389
```

控制面链路：

```text
Browser / Windows Agent / Windows GUI
  -> https://desk.example.com
  -> Caddy 或其他反向代理
  -> EdgeRDP Control API
  -> SQLite
```

主要组件：

| 组件 | 路径 | 作用 |
| --- | --- | --- |
| Control API | `server/control-api/` | 管理后台、设备凭据、Agent 登录/心跳、Tunnel Manager、客户端更新 |
| RDP Router | `server/rdp-router-go/` | 监听公网 RDP 端口，读取 RDP TLS SNI 并转发到对应设备 tunnel |
| Windows Agent | `client/agent/` | 在被控 Windows 主机上建立反向连接，并把流量转到本机 RDP |
| Windows GUI | `client/gui/` | 图形化配置 Agent，支持托盘、开机自启和客户端更新 |

默认端口：

| 端口 | 方向 | 说明 |
| --- | --- | --- |
| `80/tcp` | 公网入站 | Caddy 自动签发和续期证书时使用 |
| `443/tcp` | 公网入站 | 管理后台和 Agent API 的 HTTPS 入口 |
| `3389/tcp` | 公网入站 | RDP Router 入口，`mstsc` 连接到这里 |
| `4389/tcp` | 公网入站 | Windows Agent 到 Gateway 的 tunnel 入口 |
| `4390/tcp` | 本机监听 | Control API HTTP 服务，启用 HTTPS 时默认只监听 `127.0.0.1` |

## 必要前提

1. 一台可公网访问的 Linux 服务器，推荐 Ubuntu 22.04/24.04。
2. 一个已准备好的域名，例如 `desk.example.com`，用于 `server_domain`。
3. 在域名服务商处为 `server_domain` 及其通配子域 `*.server_domain` 配置 DNS 解析，二者都应指向运行 EdgeRDP Gateway 的服务器公网地址。也就是说，`desk.example.com` 和 `*.desk.example.com` 都要解析到同一台 Gateway 服务器。若服务器位于中国大陆境内，域名需按监管要求完成 ICP 备案后再用于公网服务。
4. 服务器安全组或防火墙放行 `80/tcp`、`443/tcp`、`3389/tcp`、`4389/tcp`。如果关闭 HTTPS 并直接暴露 HTTP 管理后台，还需要放行 `4390/tcp`。
5. 被控 Windows 主机已开启“远程桌面”，并且用于登录的 Windows 账户已设置密码。

## 服务端部署

### 1. 编译管理后台静态文件

Control API 会从运行目录下的 `static/` 读取管理后台页面。先构建前端：

```powershell
cd server\control-api\frontend
npm install
npm run build
```

构建结果会写入 `server/control-api/static/`。

### 2. 编译 Linux 服务端二进制

如果刚完成上一步，此时位于 `server\control-api\frontend`，继续在 Windows PowerShell 中执行：

```powershell
cd ..
$env:GOOS = "linux"
$env:GOARCH = "amd64"
go build -o control-api .

cd ..\rdp-router-go
$env:GOOS = "linux"
$env:GOARCH = "amd64"
go build -o edgerdp-router .
```

在 Linux/macOS Shell 中可使用：

```bash
cd server/control-api
GOOS=linux GOARCH=amd64 go build -o control-api .

cd ../rdp-router-go
GOOS=linux GOARCH=amd64 go build -o edgerdp-router .
```

### 3. 上传部署文件

把以下内容放到服务器同一个临时目录中：

```text
edgerdp-router
control-api
static/
deploy-all.sh
```

其中：

- `edgerdp-router` 来自 `server/rdp-router-go/`
- `control-api` 来自 `server/control-api/`
- `static/` 来自 `server/control-api/static/`
- `deploy-all.sh` 来自 `server/scripts/deploy-all.sh`

示例：

```bash
scp server/rdp-router-go/edgerdp-router root@SERVER_IP:/root/edgerdp-deploy/
scp server/control-api/control-api root@SERVER_IP:/root/edgerdp-deploy/
scp -r server/control-api/static root@SERVER_IP:/root/edgerdp-deploy/
scp server/scripts/deploy-all.sh root@SERVER_IP:/root/edgerdp-deploy/
```

### 4. 执行一键部署

登录服务器后执行：

```bash
cd /root/edgerdp-deploy
sudo bash deploy-all.sh --server-domain desk.example.com
```

也可以在 `git clone` 后的源码仓库根目录直接执行同一个脚本；如果当前目录没有已编译产物，脚本会尝试构建管理后台、Control API 和 RDP Router：

```bash
git clone https://github.com/inklife/EdgeRDP.git
cd EdgeRDP
sudo bash server/scripts/deploy-all.sh --server-domain desk.example.com
```

源码构建需要服务器上已有 Go 1.26+、Node.js 22+ 和 npm。

脚本会完成以下工作：

- 安装目录：`/opt/edgerdp/`
- Control API：`/opt/edgerdp/control-api/control-api`
- RDP Router：`/opt/edgerdp/server/edgerdp-router`
- 管理后台静态文件：`/opt/edgerdp/control-api/static/`
- Control API 配置：`/opt/edgerdp/control-api/config.yaml`
- Router 配置：`/opt/edgerdp/server/config.yaml`
- systemd 服务：`edgerdp-api`、`edgerdp-router`
- 指定 `--https true` 时自动安装并配置 Caddy

默认部署为 HTTP 模式，管理后台对外地址为 `http://desk.example.com:4390`。如需 HTTPS，请显式传入 `--https true`。

也可以显式指定端口和密钥：

```bash
sudo bash deploy-all.sh \
  --server-domain desk.example.com \
  --web-port 4390 \
  --tunnel-port 4389 \
  --rdp-port 3389 \
  --https true \
  --secret-key "$(openssl rand -hex 32)"
```

`security.secret_key` 用于加密和查找设备凭据。生产环境必须使用足够长的随机值，并妥善备份。已有设备投入使用后不要随意更换该值，否则旧凭据将无法被正确识别。

## 服务端配置详解

### Control API 配置

主配置文件位于：

```text
/opt/edgerdp/control-api/config.yaml
```

示例：

```yaml
server_domain: "desk.example.com"
db_path: "/opt/edgerdp/control-api/edgerdp.db"

web:
  listen_host: "127.0.0.1"
  listen_port: 4390
  public_scheme: "https"

tunnel:
  listen_host: "0.0.0.0"
  listen_port: 4389
  public_port: 4389
  mode: "tcp"

rdp_router:
  listen_host: "0.0.0.0"
  listen_port: 3389

https:
  enabled: true
  provider: "caddy"
  auto_install: true

updates:
  dir: "/opt/edgerdp/control-api/updates"
  channel: "stable"

security:
  secret_key: "replace-with-a-long-random-production-secret"
  session_ttl_hours: 24
  captcha_after_failures: 3
  lock_after_failures: 5
```

字段说明：

- `server_domain`：Gateway 对外域名，只写域名，不带 `http://`、`https://` 或路径。Agent API、管理后台、RDP 地址生成、更新地址都会使用它。
- `db_path`：SQLite 数据库路径。Control API 写入设备、会话、审计日志，RDP Router 也需要读取同一个数据库。
- `web.listen_host`：Control API HTTP 监听地址。使用 Caddy/HTTPS 时建议保持 `127.0.0.1`，避免直接暴露 4390。
- `web.listen_port`：Control API HTTP 端口，默认 `4390`。
- `web.public_scheme`：对外访问协议。Caddy 反代时为 `https`；直接 HTTP 部署时为 `http`。
- `tunnel.listen_host`：Agent tunnel 监听地址，公网部署通常为 `0.0.0.0`。
- `tunnel.listen_port`：Agent 实际连接的端口，默认 `4389`。
- `tunnel.public_port`：下发给客户端的公网端口。若前面有四层负载均衡或端口映射，可与 `listen_port` 不同。
- `rdp_router.listen_port`：RDP Router 监听端口，默认 `3389`，客户端 `mstsc` 会连接到这个端口。
- `https.enabled`：是否使用 HTTPS 推荐部署。启用后脚本默认用 Caddy 将 `https://server_domain` 反代到 `127.0.0.1:4390`。
- `updates.dir` 和 `updates.channel`：Windows GUI 更新包和 manifest 的存放位置及频道。
- `security.secret_key`：设备凭据加密和 HMAC 查找密钥。非本地域名启动时必须配置，也可通过环境变量 `EDGERDP_SECRET_KEY` 覆盖。
- `security.session_ttl_hours`：管理员登录会话有效期。
- `security.captcha_after_failures` / `lock_after_failures`：登录失败后的验证码和锁定阈值。

Control API 支持的常用环境变量：

| 环境变量 | 作用 |
| --- | --- |
| `EDGERDP_CONFIG` | 指定配置文件路径 |
| `EDGERDP_DB` | 覆盖 SQLite 数据库路径 |
| `EDGERDP_SERVER_DOMAIN` | 覆盖 `server_domain` |
| `EDGERDP_LISTEN` | 覆盖 Web 监听地址，例如 `127.0.0.1:4390` |
| `EDGERDP_TUNNEL` | 覆盖 tunnel 监听地址，例如 `0.0.0.0:4389` |
| `EDGERDP_HTTPS` | 覆盖是否启用 HTTPS，值可为 `true`、`false`、`1`、`0` |
| `EDGERDP_SECRET_KEY` | 覆盖设备凭据密钥 |
| `EDGERDP_TLS_CERT` / `EDGERDP_TLS_KEY` | 让 Control API 直接启用 TLS，而不是由 Caddy 终止 TLS |

### RDP Router 配置

Router 配置位于：

```text
/opt/edgerdp/server/config.yaml
```

典型配置：

```yaml
server:
  listen_host: "0.0.0.0"
  listen_port: 3389
  idle_timeout: 300
  read_timeout: 15
  backend_timeout: 10

db_path: "/opt/edgerdp/control-api/edgerdp.db"

routes: {}

default_backend:
  enabled: false
  host: "127.0.0.1"
  port: 13389

rdp_negotiation:
  flags: 47
  force_selected_protocol: null

security:
  reject_unknown_sni: true
  max_conn_per_ip: 0
  max_conn_per_device: 0
```

关键点：

- `db_path` 必须指向 Control API 使用的同一个 SQLite 数据库。Router 会根据 SNI 中的子域名查询设备，只有 `enabled=true` 且 `online=true` 的设备才会被转发。
- `routes` 可用于静态路由，但正常使用时建议保持空，让管理后台统一创建设备。
- `default_backend.enabled` 生产环境建议保持 `false`，避免未知 SNI 被转发到意外后端。
- `security.reject_unknown_sni` 建议保持 `true`，未知或未上线设备会直接拒绝。
- `read_timeout` 过短可能导致慢网络握手失败，`idle_timeout` 过短可能导致空闲会话被提前断开。

### 反向代理和证书

指定 `--https true` 时，脚本使用 Caddy，配置类似：

```caddyfile
desk.example.com {
    reverse_proxy 127.0.0.1:4390
}
```

Caddy 自动签发证书需要：

- `desk.example.com` 已正确解析到服务器
- 服务器公网放行 `80/tcp` 和 `443/tcp`
- 同一台机器上没有其他程序占用 80/443

如果你已经有 Nginx、Caddy 或负载均衡，也可以自行把 `https://desk.example.com` 反代到 `127.0.0.1:4390`。不要把通配子域的 HTTPS 请求随意反代到管理后台；通配子域主要用于 RDP Router 的 SNI 识别。

### 防火墙示例

使用 UFW 时：

```bash
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw allow 3389/tcp
sudo ufw allow 4389/tcp
sudo ufw allow 4390/tcp
sudo ufw reload
```

如果已经启用 HTTPS 并让 Control API 只监听 `127.0.0.1:4390`，则不需要对公网开放 `4390/tcp`。

云服务器还需要在云厂商安全组中放行同样端口。

### 服务管理

```bash
sudo systemctl status edgerdp-api
sudo systemctl status edgerdp-router

sudo journalctl -u edgerdp-api -f
sudo journalctl -u edgerdp-router -f

sudo systemctl restart edgerdp-api
sudo systemctl restart edgerdp-router
```

首次启动后访问：

```text
https://desk.example.com
```

默认管理员账号为：

```text
admin / admin
```

首次登录后系统会要求修改密码。

## 创建设备

1. 登录管理后台。
2. 在设备管理中添加设备，填写设备名称和单级子域名，例如 `office-pc`。
3. 系统会生成 RDP 地址 `office-pc.desk.example.com` 和设备凭据。
4. 把 `server_domain`、`subdomain`、设备凭据交给被控 Windows 主机使用。

子域名必须是单个 DNS label，只能包含小写字母、数字和连字符，不能包含点号或下划线。

## Windows Agent 配置

推荐普通用户使用 Windows GUI。只需要填写：

![Windows 客户端 GUI](screenshots/2026-05-19_022835_530.png)

```yaml
server_domain: "desk.example.com"
subdomain: "office-pc"
password: "管理后台生成的设备凭据"
```

完整配置示例：

```yaml
server_domain: "desk.example.com"
subdomain: "office-pc"
password: "管理后台生成的设备凭据"

tunnel_port: 4389
api_scheme: "auto"
http_fallback_port: 4390
local_rdp: "127.0.0.1:3389"
admin_address: "127.0.0.1:17777"
log_level: "INFO"
pool_size: 3
auto_start: true
```

配置含义：

- `api_scheme: "auto"` 会优先访问 `https://server_domain`，失败后尝试 `http://server_domain:4390`。
- `tunnel_port` 必须与服务端 `tunnel.public_port` 一致。
- `local_rdp` 默认转发到被控 Windows 本机的 `127.0.0.1:3389`。
- `pool_size` 是预建立 tunnel 连接数。数值越大，突发连接越快，但占用更多连接资源。
- Agent 配置和日志默认位于 `%LOCALAPPDATA%\EdgeRDP\`。

被控 Windows 主机必须开启远程桌面，并给登录账户设置密码。没有 Windows 账户密码时，RDP 通常无法完成登录。

## 连接测试

在另一台 Windows 电脑上：

1. 打开 `mstsc.exe`。
2. 输入完整地址，例如 `office-pc.desk.example.com`。
3. 使用被控 Windows 主机上的账户名和密码登录。

如果连接失败，优先检查：

- `desk.example.com` 和 `*.desk.example.com` 是否都已解析到 Gateway。
- 服务器 `3389/tcp` 和 `4389/tcp` 是否放行。
- 管理后台中设备是否显示在线。
- 被控 Windows 的本地 RDP 是否已开启。
- `journalctl -u edgerdp-router -f` 中是否出现 `unknown_sni`、`device_offline` 或 `backend_connect`。

## 开发

服务端测试：

```bash
cd server/control-api
go test ./...

cd ../rdp-router-go
go test ./...
```

客户端测试：

```bash
cd client/agent
go test ./...

cd ../gui
go test ./...
```

构建 Windows GUI：

```powershell
cd client\gui
.\build.ps1
```

GUI 构建脚本会先构建并压缩 `client/agent/agent.exe`，再打包 Wails 应用。

## 常见问题

### 证书签发失败

确认 `server_domain` 已解析到服务器，并且 80/443 没有被其他服务占用。使用中国大陆服务器时，还需要确认域名备案状态和接入商要求。

### 管理后台能打开，但 RDP 连接失败

管理后台使用 `server_domain`，RDP 使用 `*.server_domain` 下的设备子域名。请分别检查主域名和通配域名解析。还需要确认 `3389/tcp` 到达的是 EdgeRDP Router，而不是系统自带 RDP 或其他服务。

### 设备一直离线

检查 Agent 配置里的 `server_domain`、`subdomain`、`password` 和 `tunnel_port`。服务端可查看：

```bash
sudo journalctl -u edgerdp-api -f
```

客户端可查看：

```text
%LOCALAPPDATA%\EdgeRDP\agent.log
```

### 更换域名

修改 `/opt/edgerdp/control-api/config.yaml` 中的 `server_domain`，同步调整 DNS、Caddy/反代配置和客户端配置，然后重启：

```bash
sudo systemctl restart edgerdp-api
sudo systemctl restart edgerdp-router
sudo systemctl reload caddy
```

### 备份

至少备份：

```text
/opt/edgerdp/control-api/config.yaml
/opt/edgerdp/control-api/edgerdp.db
/opt/edgerdp/control-api/updates/
```

`config.yaml` 中的 `security.secret_key` 与数据库中的设备凭据绑定，务必一起保存。
