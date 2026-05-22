# EdgeRDP

中文 | [English](README.md)

EdgeRDP 是一个轻量级的 Windows 远程桌面接入网关。被控 Windows 主机连接到 Gateway 后，主控端在任意 Windows 电脑上使用系统自带的“远程桌面连接”即可访问，不需要安装额外软件。

典型地址如下：

```text
office-pc.desk.example.com
```

## 客户端：受控端

客户端运行在“被远程控制”的 Windows 电脑上。普通用户只需要安装或打开 EdgeRDP 客户端，填入 3 个关键参数：

```yaml
server_domain: "desk.example.com"
subdomain: "office-pc"
password: "服务端生成的设备凭据"
```

其中 `server_domain` 可以来自你自建的服务端，也可以来自别人提供的 EdgeRDP Gateway；`subdomain` 是这台被控电脑的设备名；`password` 由服务端管理后台生成。

连接成功后，这台 Windows 会显示为在线。之后任意一台 Windows 主控电脑都可以打开 `mstsc.exe`，输入：

```text
office-pc.desk.example.com
```

然后使用被控 Windows 本机的用户名和密码登录。主控端只使用 Windows 自带远程桌面，不需要安装 EdgeRDP 客户端。

> 被控 Windows 需要开启“远程桌面”，用于登录的 Windows 账户也需要设置密码。

<img src="docs/screenshots/2026-05-19_022835_530.png" alt="Windows 客户端 GUI" width="360">

## 服务端：Gateway

服务端为受控端提供代理隧道，并提供一个后台管理 Web。它主要包含两部分：

- Control API：管理后台、设备凭据、在线状态、Agent 登录、客户端更新。
- RDP Router：监听公网 RDP 入口，根据设备子域名把连接转发到对应受控端。

服务端是一个可自托管的 RDP Gateway。一个 Gateway 可以同时服务多台 Windows 被控端，因此可以自己用，也可以给团队或客户提供接入服务。企业内部也可以部署成多机接入入口。

如果仅使用第三方提供的 Gateway，通常只需了解上述客户端配置即可；如需自行部署服务端，请继续阅读后续章节。

## 自托管前先确认

准备一台 Ubuntu 22.04/24.04 服务器和一个域名，例如 `desk.example.com`。DNS 需要同时解析 `desk.example.com` 和 `*.desk.example.com` 到这台服务器。防火墙或云安全组需要放行 RDP 入口 `3389/tcp`、Agent 隧道 `4389/tcp`，HTTP 快速部署还需要 `4390/tcp`；如果启用 HTTPS，还需要 `80/tcp` 和 `443/tcp`。服务器在中国大陆境内时，公网域名还需要按监管要求完成备案。

## 最快部署：HTTP，无 HTTPS

这个路径适合先跑通链路：假设域名已解析，端口未被占用，暂时不启用 HTTPS。

先准备基础依赖：

```bash
sudo apt update
sudo apt install -y git curl ca-certificates build-essential
```

源码部署还需要 Go 1.26+、Node.js 22+ 和 npm。Ubuntu apt 源如果已经提供符合版本要求的包，可以一并安装 `golang-go nodejs npm`；如果版本偏旧，请先按 Go 和 Node.js 官方方式安装新版。

然后在服务器上执行：

```bash
git clone https://github.com/inklife/EdgeRDP.git
cd EdgeRDP
sudo bash server/scripts/deploy-all.sh --server-domain desk.example.com
```

脚本会自动构建管理后台、Control API 和 RDP Router，并安装到 `/opt/edgerdp/`。默认 HTTP 部署结果：

```text
管理后台: http://desk.example.com:4390
Agent Tunnel: desk.example.com:4389
RDP 入口: <subdomain>.desk.example.com
默认账号: admin / admin
```

首次登录后台后，先修改管理员密码，再创建设备。后台会生成 `subdomain` 和设备凭据，把这两个值连同 `server_domain` 填入受控端客户端即可。

常用检查命令：

```bash
sudo systemctl status edgerdp-api
sudo systemctl status edgerdp-router
sudo journalctl -u edgerdp-api -f
sudo journalctl -u edgerdp-router -f
```

## 启用 HTTPS

推荐正式使用时启用 HTTPS。最省事的方式是让部署脚本安装并配置 Caddy：

```bash
cd EdgeRDP
sudo bash server/scripts/deploy-all.sh --server-domain desk.example.com --https true
```

此时 Control API 会改为监听 `127.0.0.1:4390`，公网入口变为：

```text
https://desk.example.com
```

Caddy 的核心配置类似：

```caddyfile
desk.example.com {
    reverse_proxy 127.0.0.1:4390
}
```

如果你自己维护 Nginx，也可以反向代理到 `127.0.0.1:4390`：

```nginx
server {
    listen 443 ssl;
    server_name desk.example.com;

    ssl_certificate /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:4390;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
```

手动配置反向代理时，确认 `/opt/edgerdp/control-api/config.yaml` 中这些值一致：

```yaml
web:
  listen_host: "127.0.0.1"
  listen_port: 4390
  public_scheme: "https"

https:
  enabled: true
```

修改后重启服务：

```bash
sudo systemctl restart edgerdp-api
sudo systemctl restart edgerdp-router
sudo systemctl reload caddy    # 或 sudo systemctl reload nginx
```

RDP Router 和 Agent Tunnel 不走 HTTP 反向代理，仍然需要直接放行 `3389/tcp` 和 `4389/tcp`。

## 更多文档

- [中文详细指南](docs/detailed-guide-cn.md)：完整配置字段、端口说明、故障排查和备份说明。
- [English detailed guide](docs/detailed-guide.md)

## 开发

```bash
cd server/control-api
go test ./...

cd ../rdp-router-go
go test ./...
```

```powershell
cd client\gui
.\build.ps1
```
