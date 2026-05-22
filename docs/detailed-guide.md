# EdgeRDP

[中文](detailed-guide-cn.md) | English | [Home](../README.md)

EdgeRDP is a lightweight, self-hosted gateway for Windows Remote Desktop. A controlled Windows machine keeps an outbound tunnel to the Gateway, and a user can open the built-in Windows Remote Desktop client and connect to `device-subdomain.server_domain` to reach that machine's local RDP service.

> This project is currently best suited for personal use, internal operations, or small controlled deployments. Before exposing it to the public Internet, plan your access control, host hardening, log retention, and backups.

## Quick Overview

Example connection address:

```text
office-pc.desk.example.com
```

Data path:

```text
mstsc
  -> office-pc.desk.example.com:3389
  -> EdgeRDP RDP Router
  -> 127.0.0.1:<device_tunnel_port>
  -> EdgeRDP Tunnel Manager
  -> Windows Agent
  -> 127.0.0.1:3389
```

Control path:

```text
Browser / Windows Agent / Windows GUI
  -> https://desk.example.com
  -> Caddy or another reverse proxy
  -> EdgeRDP Control API
  -> SQLite
```

Main components:

| Component | Path | Role |
| --- | --- | --- |
| Control API | `server/control-api/` | Admin UI, device credentials, Agent login and heartbeat, Tunnel Manager, client updates |
| RDP Router | `server/rdp-router-go/` | Listens on the public RDP port, reads RDP TLS SNI, and forwards to the matching device tunnel |
| Windows Agent | `client/agent/` | Runs on the controlled Windows machine and relays traffic to local RDP |
| Windows GUI | `client/gui/` | Configures the Agent with a GUI, tray support, auto start, and client updates |

Default ports:

| Port | Direction | Purpose |
| --- | --- | --- |
| `80/tcp` | Public inbound | Used by Caddy for certificate issuance and renewal |
| `443/tcp` | Public inbound | HTTPS entry for the admin UI and Agent API |
| `3389/tcp` | Public inbound | RDP Router entry, used by `mstsc` |
| `4389/tcp` | Public inbound | Tunnel entry for Windows Agents |
| `4390/tcp` | Local listen | Control API HTTP service, bound to `127.0.0.1` by default when HTTPS is enabled |

## Requirements

1. A public Linux server, Ubuntu 22.04/24.04 recommended.
2. A domain prepared for `server_domain`, for example `desk.example.com`.
3. Configure DNS records at your domain provider for both `server_domain` and its wildcard subdomain `*.server_domain`, and point both of them to the public address of the server running EdgeRDP Gateway. In other words, both `desk.example.com` and `*.desk.example.com` should resolve to the same Gateway server. If the server is located in Mainland China, the domain must complete the required ICP filing before it is used for public services.
4. Allow `80/tcp`, `443/tcp`, `3389/tcp`, and `4389/tcp` in the server firewall or cloud security group. If HTTPS is disabled and the HTTP admin service is exposed directly, also allow `4390/tcp`.
5. Enable Remote Desktop on each controlled Windows machine, and make sure the Windows account used for login has a password.

## Server Deployment

### 1. Build The Admin UI

The Control API serves the admin UI from a `static/` directory in its working directory. Build the frontend first:

```powershell
cd server\control-api\frontend
npm install
npm run build
```

The output is written to `server/control-api/static/`.

### 2. Build Linux Server Binaries

If you just finished the previous step and are in `server\control-api\frontend`, continue in Windows PowerShell:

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

From Linux/macOS Shell:

```bash
cd server/control-api
GOOS=linux GOARCH=amd64 go build -o control-api .

cd ../rdp-router-go
GOOS=linux GOARCH=amd64 go build -o edgerdp-router .
```

### 3. Upload Deployment Files

Place these files in the same temporary directory on the server:

```text
edgerdp-router
control-api
static/
deploy-all.sh
```

Sources:

- `edgerdp-router` from `server/rdp-router-go/`
- `control-api` from `server/control-api/`
- `static/` from `server/control-api/static/`
- `deploy-all.sh` from `server/scripts/deploy-all.sh`

Example:

```bash
scp server/rdp-router-go/edgerdp-router root@SERVER_IP:/root/edgerdp-deploy/
scp server/control-api/control-api root@SERVER_IP:/root/edgerdp-deploy/
scp -r server/control-api/static root@SERVER_IP:/root/edgerdp-deploy/
scp server/scripts/deploy-all.sh root@SERVER_IP:/root/edgerdp-deploy/
```

### 4. Run The Deployment Script

SSH into the server and run:

```bash
cd /root/edgerdp-deploy
sudo bash deploy-all.sh --server-domain desk.example.com
```

You can also run the same script from the root of a freshly cloned source tree. If compiled artifacts are not present, the script will try to build the admin UI, Control API, and RDP Router:

```bash
git clone https://github.com/inklife/EdgeRDP.git
cd EdgeRDP
sudo bash server/scripts/deploy-all.sh --server-domain desk.example.com
```

Source builds require Go 1.26+, Node.js 22+, and npm on the server.

The script creates and configures:

- Install directory: `/opt/edgerdp/`
- Control API: `/opt/edgerdp/control-api/control-api`
- RDP Router: `/opt/edgerdp/server/edgerdp-router`
- Admin UI static files: `/opt/edgerdp/control-api/static/`
- Control API config: `/opt/edgerdp/control-api/config.yaml`
- Router config: `/opt/edgerdp/server/config.yaml`
- systemd services: `edgerdp-api` and `edgerdp-router`
- Caddy installation and reverse proxy configuration when `--https true` is specified

The default deployment is HTTP mode, with the admin UI at `http://desk.example.com:4390`. Pass `--https true` explicitly when you want HTTPS.

You can also specify ports and the credential secret explicitly:

```bash
sudo bash deploy-all.sh \
  --server-domain desk.example.com \
  --web-port 4390 \
  --tunnel-port 4389 \
  --rdp-port 3389 \
  --https true \
  --secret-key "$(openssl rand -hex 32)"
```

`security.secret_key` is used to encrypt and look up device credentials. Use a long random value in production and back it up. Do not change it casually after devices are in use, because old device credentials will no longer be recognized correctly.

## Server Configuration

### Control API Config

Main config file:

```text
/opt/edgerdp/control-api/config.yaml
```

Example:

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

Fields:

- `server_domain`: Public Gateway domain. Use a bare domain only, without `http://`, `https://`, or a path. Agent API URLs, admin URLs, generated RDP addresses, and update URLs are derived from it.
- `db_path`: SQLite database path. The Control API writes devices, sessions, and audit logs; the RDP Router must read the same database.
- `web.listen_host`: HTTP bind address for the Control API. With Caddy/HTTPS, keep it on `127.0.0.1` so port 4390 is not directly exposed.
- `web.listen_port`: HTTP port for the Control API, default `4390`.
- `web.public_scheme`: Public scheme. Use `https` behind Caddy, or `http` for a direct HTTP deployment.
- `tunnel.listen_host`: Tunnel bind address for Agents. Public deployments normally use `0.0.0.0`.
- `tunnel.listen_port`: Port Agents connect to, default `4389`.
- `tunnel.public_port`: Public tunnel port sent to clients. It may differ from `listen_port` if a TCP load balancer or port mapping sits in front.
- `rdp_router.listen_port`: Public RDP Router port, default `3389`.
- `https.enabled`: Recommended HTTPS mode. When enabled, the deployment script uses Caddy to reverse proxy `https://server_domain` to `127.0.0.1:4390`.
- `updates.dir` and `updates.channel`: Storage path and channel for Windows GUI update packages and manifests.
- `security.secret_key`: Secret for device credential encryption and HMAC lookup. It is required for non-local domains and can also be overridden by `EDGERDP_SECRET_KEY`.
- `security.session_ttl_hours`: Admin session lifetime.
- `security.captcha_after_failures` / `lock_after_failures`: Captcha and lockout thresholds after failed logins.

Common Control API environment variables:

| Environment variable | Purpose |
| --- | --- |
| `EDGERDP_CONFIG` | Set the config file path |
| `EDGERDP_DB` | Override the SQLite database path |
| `EDGERDP_SERVER_DOMAIN` | Override `server_domain` |
| `EDGERDP_LISTEN` | Override Web listen address, for example `127.0.0.1:4390` |
| `EDGERDP_TUNNEL` | Override tunnel listen address, for example `0.0.0.0:4389` |
| `EDGERDP_HTTPS` | Override HTTPS mode, values such as `true`, `false`, `1`, `0` |
| `EDGERDP_SECRET_KEY` | Override the device credential secret |
| `EDGERDP_TLS_CERT` / `EDGERDP_TLS_KEY` | Let the Control API serve TLS directly instead of terminating TLS at Caddy |

### RDP Router Config

Router config file:

```text
/opt/edgerdp/server/config.yaml
```

Typical config:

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

Key points:

- `db_path` must point to the same SQLite database used by the Control API. The Router queries devices by the subdomain found in SNI, and only forwards devices with `enabled=true` and `online=true`.
- `routes` can define static routes, but normal deployments should keep it empty and manage devices through the admin UI.
- Keep `default_backend.enabled` as `false` in production to avoid forwarding unknown SNI names to an unintended backend.
- Keep `security.reject_unknown_sni` as `true` so unknown or offline devices are rejected.
- If handshakes fail on slow networks, review `read_timeout`; if idle sessions disconnect too soon, review `idle_timeout`.

### Reverse Proxy And Certificates

When `--https true` is specified, the script uses Caddy with a config like:

```caddyfile
desk.example.com {
    reverse_proxy 127.0.0.1:4390
}
```

Caddy certificate automation requires:

- `desk.example.com` resolves to the server
- `80/tcp` and `443/tcp` are reachable from the Internet
- no other process occupies ports 80 and 443 on the same machine

If you already have Nginx, Caddy, or a load balancer, you can reverse proxy `https://desk.example.com` to `127.0.0.1:4390` yourself. Do not casually proxy wildcard HTTPS traffic to the admin service; wildcard subdomains are mainly used by the RDP Router for SNI routing.

### Firewall Example

With UFW:

```bash
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw allow 3389/tcp
sudo ufw allow 4389/tcp
sudo ufw allow 4390/tcp
sudo ufw reload
```

If HTTPS is enabled and Control API only listens on `127.0.0.1:4390`, you do not need to expose `4390/tcp` publicly.

Cloud servers also need the same ports opened in the cloud security group.

### Service Management

```bash
sudo systemctl status edgerdp-api
sudo systemctl status edgerdp-router

sudo journalctl -u edgerdp-api -f
sudo journalctl -u edgerdp-router -f

sudo systemctl restart edgerdp-api
sudo systemctl restart edgerdp-router
```

After first startup, open:

```text
https://desk.example.com
```

Default admin account:

```text
admin / admin
```

The system requires a password change on first login.

## Create A Device

1. Log in to the admin UI.
2. Add a device and enter a name plus a single-label subdomain, for example `office-pc`.
3. The system generates the RDP address `office-pc.desk.example.com` and a device credential.
4. Give `server_domain`, `subdomain`, and the device credential to the controlled Windows machine.

The subdomain must be a single DNS label. It may contain lowercase letters, numbers, and hyphens, but no dots or underscores.

## Windows Agent Configuration

The Windows GUI is recommended for regular users. It only needs:

![Windows Client GUI](screenshots/2026-05-19_022835_530.png)

```yaml
server_domain: "desk.example.com"
subdomain: "office-pc"
password: "device credential generated by the admin UI"
```

Full example:

```yaml
server_domain: "desk.example.com"
subdomain: "office-pc"
password: "device credential generated by the admin UI"

tunnel_port: 4389
api_scheme: "auto"
http_fallback_port: 4390
local_rdp: "127.0.0.1:3389"
admin_address: "127.0.0.1:17777"
log_level: "INFO"
pool_size: 3
auto_start: true
```

Configuration notes:

- `api_scheme: "auto"` tries `https://server_domain` first, then falls back to `http://server_domain:4390`.
- `tunnel_port` must match the server-side `tunnel.public_port`.
- `local_rdp` defaults to `127.0.0.1:3389` on the controlled Windows machine.
- `pool_size` is the number of pre-established tunnel connections. Larger values improve burst readiness but consume more connections.
- Agent config and logs are stored under `%LOCALAPPDATA%\EdgeRDP\` by default.

Remote Desktop must be enabled on the controlled Windows machine, and the Windows account must have a password. RDP login usually fails for accounts without passwords.

## Connection Test

From another Windows computer:

1. Open `mstsc.exe`.
2. Enter a full address, for example `office-pc.desk.example.com`.
3. Log in with the Windows username and password on the controlled machine.

If the connection fails, check:

- Both `desk.example.com` and `*.desk.example.com` resolve to the Gateway.
- Server ports `3389/tcp` and `4389/tcp` are open.
- The admin UI shows the device as online.
- Local RDP is enabled on the controlled Windows machine.
- `journalctl -u edgerdp-router -f` shows whether the failure is `unknown_sni`, `device_offline`, or `backend_connect`.

## Development

Server tests:

```bash
cd server/control-api
go test ./...

cd ../rdp-router-go
go test ./...
```

Client tests:

```bash
cd client/agent
go test ./...

cd ../gui
go test ./...
```

Build the Windows GUI:

```powershell
cd client\gui
.\build.ps1
```

The GUI build script first builds and compresses `client/agent/agent.exe`, then packages the Wails app.

## FAQ

### Certificate issuance fails

Make sure `server_domain` resolves to the server and ports 80/443 are not occupied by another service. For servers in Mainland China, also verify ICP filing status and hosting provider requirements.

### The admin UI opens, but RDP fails

The admin UI uses `server_domain`; RDP uses device subdomains under `*.server_domain`. Check both the root domain and wildcard DNS records. Also make sure `3389/tcp` reaches EdgeRDP Router, not the operating system's own RDP service or another service.

### The device stays offline

Check `server_domain`, `subdomain`, `password`, and `tunnel_port` in the Agent config. On the server:

```bash
sudo journalctl -u edgerdp-api -f
```

On the client:

```text
%LOCALAPPDATA%\EdgeRDP\agent.log
```

### Change The Domain

Update `server_domain` in `/opt/edgerdp/control-api/config.yaml`, adjust DNS, update Caddy or your reverse proxy, update client configs, then restart:

```bash
sudo systemctl restart edgerdp-api
sudo systemctl restart edgerdp-router
sudo systemctl reload caddy
```

### Backup

Back up at least:

```text
/opt/edgerdp/control-api/config.yaml
/opt/edgerdp/control-api/edgerdp.db
/opt/edgerdp/control-api/updates/
```

The `security.secret_key` in `config.yaml` is tied to device credentials stored in the database, so keep them together.
