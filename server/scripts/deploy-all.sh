#!/bin/bash
set -e

# EdgeRDP 服务器一键部署脚本
# 在 Ubuntu 服务器上以 root 执行

INSTALL_DIR="/opt/edgerdp"
SERVER_DOMAIN=""
WEB_PORT="4390"
TUNNEL_PORT="4389"
RDP_PORT="3389"
HTTPS="true"
HTTPS_PROVIDER="caddy"
SECRET_KEY=""

echo "=== EdgeRDP Server 一键部署 ==="

while [ $# -gt 0 ]; do
  case "$1" in
    --server-domain)
      SERVER_DOMAIN="$2"
      shift 2
      ;;
    --web-port)
      WEB_PORT="$2"
      shift 2
      ;;
    --tunnel-port)
      TUNNEL_PORT="$2"
      shift 2
      ;;
    --rdp-port)
      RDP_PORT="$2"
      shift 2
      ;;
    --https)
      HTTPS="$2"
      shift 2
      ;;
    --https-provider)
      HTTPS_PROVIDER="$2"
      shift 2
      ;;
    --secret-key)
      SECRET_KEY="$2"
      shift 2
      ;;
    *)
      echo "未知参数: $1"
      exit 1
      ;;
  esac
done

if [ "$EUID" -ne 0 ]; then
  echo "请使用 sudo 运行"
  exit 1
fi

if [ -z "$SERVER_DOMAIN" ]; then
  echo "错误: 请指定 --server-domain，例如：sudo bash deploy-all.sh --server-domain desk.example.com"
  exit 1
fi

if [ "$HTTPS" = "true" ]; then
  WEB_LISTEN_HOST="127.0.0.1"
  PUBLIC_SCHEME="https"
else
  WEB_LISTEN_HOST="0.0.0.0"
  PUBLIC_SCHEME="http"
fi

mkdir -p "$INSTALL_DIR/server"
mkdir -p "$INSTALL_DIR/server/config"
mkdir -p "$INSTALL_DIR/control-api"
mkdir -p "$INSTALL_DIR/control-api/static"
mkdir -p "/var/log/edgerdp"

if [ -z "$SECRET_KEY" ]; then
  if [ -f "$INSTALL_DIR/control-api/config.yaml" ]; then
    SECRET_KEY=$(awk -F': ' '/secret_key:/ {gsub(/"/, "", $2); print $2; exit}' "$INSTALL_DIR/control-api/config.yaml" || true)
  fi
fi
if [ -z "$SECRET_KEY" ]; then
  if command -v openssl >/dev/null 2>&1; then
    SECRET_KEY=$(openssl rand -hex 32)
  else
    SECRET_KEY=$(tr -dc 'A-Za-z0-9' < /dev/urandom | head -c 64)
  fi
fi

# 检查二进制文件
if [ ! -f "edgerdp-router" ]; then
  echo "错误: 当前目录未找到 edgerdp-router（Linux 二进制）"
  echo "请在 Windows 上交叉编译: cd server/rdp-router-go && GOOS=linux GOARCH=amd64 go build -o edgerdp-router ."
  exit 1
fi

if [ ! -f "control-api" ]; then
  echo "错误: 当前目录未找到 control-api（Linux 二进制）"
  echo "请在 Windows 上交叉编译: cd server/control-api && GOOS=linux GOARCH=amd64 go build -o control-api ."
  exit 1
fi

install -m 755 edgerdp-router "$INSTALL_DIR/server/edgerdp-router.new"
mv -f "$INSTALL_DIR/server/edgerdp-router.new" "$INSTALL_DIR/server/edgerdp-router"

install -m 755 control-api "$INSTALL_DIR/control-api/control-api.new"
mv -f "$INSTALL_DIR/control-api/control-api.new" "$INSTALL_DIR/control-api/control-api"

if [ -d "static" ]; then
  cp -r static/* "$INSTALL_DIR/control-api/static/"
fi

cat > "$INSTALL_DIR/control-api/config.yaml" << EOF
server_domain: "$SERVER_DOMAIN"
db_path: "$INSTALL_DIR/control-api/edgerdp.db"

web:
  listen_host: "$WEB_LISTEN_HOST"
  listen_port: $WEB_PORT
  public_scheme: "$PUBLIC_SCHEME"

tunnel:
  listen_host: "0.0.0.0"
  listen_port: $TUNNEL_PORT
  public_port: $TUNNEL_PORT
  mode: "tcp"

rdp_router:
  listen_host: "0.0.0.0"
  listen_port: $RDP_PORT

https:
  enabled: $HTTPS
  provider: "$HTTPS_PROVIDER"
  auto_install: true

updates:
  dir: "$INSTALL_DIR/control-api/updates"
  channel: "stable"

security:
  secret_key: "$SECRET_KEY"
  session_ttl_hours: 24
  captcha_after_failures: 3
  lock_after_failures: 5
EOF

# Router config
cat > "$INSTALL_DIR/server/config.yaml" << EOF
server:
  listen_host: "0.0.0.0"
  listen_port: $RDP_PORT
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
EOF

# Control API service
cat > "/etc/systemd/system/edgerdp-api.service" << 'EOF'
[Unit]
Description=EdgeRDP Control API
After=network.target

[Service]
Type=simple
WorkingDirectory=/opt/edgerdp/control-api
Environment=EDGERDP_DB=/opt/edgerdp/control-api/edgerdp.db
Environment=EDGERDP_CONFIG=/opt/edgerdp/control-api/config.yaml
ExecStart=/opt/edgerdp/control-api/control-api
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

# Router service
cat > "/etc/systemd/system/edgerdp-router.service" << 'EOF'
[Unit]
Description=EdgeRDP SNI Router
After=network.target edgerdp-api.service

[Service]
Type=simple
WorkingDirectory=/opt/edgerdp/server
Environment=EDGERDP_CONFIG=/opt/edgerdp/server/config.yaml
ExecStart=/opt/edgerdp/server/edgerdp-router
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload

systemctl enable edgerdp-api
systemctl enable edgerdp-router

if [ "$HTTPS" = "true" ] && [ "$HTTPS_PROVIDER" = "caddy" ]; then
  if ! command -v caddy >/dev/null 2>&1; then
    echo "未检测到 Caddy，正在尝试安装..."
    apt-get update
    apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' > /etc/apt/sources.list.d/caddy-stable.list
    apt-get update
    apt-get install -y caddy
  fi

  cat > /etc/caddy/Caddyfile << EOF
$SERVER_DOMAIN {
    reverse_proxy 127.0.0.1:$WEB_PORT
}
EOF
  systemctl enable caddy
  if systemctl is-active --quiet caddy; then
    systemctl reload caddy || systemctl restart caddy
  else
    systemctl start caddy
  fi
fi

if systemctl is-active --quiet edgerdp-api; then
  systemctl restart edgerdp-api
else
  systemctl start edgerdp-api
fi

sleep 2

if systemctl is-active --quiet edgerdp-router; then
  systemctl restart edgerdp-router
else
  systemctl start edgerdp-router
fi

echo "=== 部署完成 ==="
echo ""
if [ "$HTTPS" = "true" ]; then
  echo "管理后台: https://$SERVER_DOMAIN"
  echo "HTTP 备用: http://$SERVER_DOMAIN:$WEB_PORT（默认仅本机监听，需自行反代或关闭 HTTPS 才公网开放）"
else
  echo "管理后台: http://$SERVER_DOMAIN:$WEB_PORT"
fi
echo "Agent Tunnel: $SERVER_DOMAIN:$TUNNEL_PORT"
echo "RDP 入口: <subdomain>.$SERVER_DOMAIN"
echo "默认账号: admin / admin（首次登录后必须修改密码）"
echo ""
echo "查看 API 状态:  sudo systemctl status edgerdp-api"
echo "查看 Router 状态: sudo systemctl status edgerdp-router"
echo "查看 API 日志:   sudo journalctl -u edgerdp-api -f"
echo "查看 Router 日志: sudo journalctl -u edgerdp-router -f"
echo ""
echo "开放端口:"
echo "  $RDP_PORT  - RDP Router（公网访问）"
echo "  $TUNNEL_PORT  - Agent Tunnel"
if [ "$HTTPS" = "true" ]; then
  echo "  443  - HTTPS 管理后台"
  echo "  80   - Caddy 自动证书签发/续期"
  echo "  $WEB_PORT  - Web/API 本机监听，不建议公网开放"
else
  echo "  $WEB_PORT  - 管理后台 + REST API（HTTP）"
fi
