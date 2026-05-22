#!/bin/bash
set -e

# EdgeRDP 服务器一键部署脚本
# 在 Ubuntu 服务器上以 root 执行

INSTALL_DIR="/opt/edgerdp"
SERVER_DOMAIN=""
WEB_PORT="4390"
TUNNEL_PORT="4389"
RDP_PORT="3389"
HTTPS="false"
HTTPS_PROVIDER="caddy"
SECRET_KEY=""
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
BUILD_DIR=""
ROUTER_BIN=""
CONTROL_API_BIN=""
STATIC_DIR=""

echo "=== EdgeRDP Server 一键部署 ==="

cleanup() {
  if [ -n "$BUILD_DIR" ] && [ -d "$BUILD_DIR" ]; then
    rm -rf "$BUILD_DIR"
  fi
}
trap cleanup EXIT

command_exists() {
  command -v "$1" >/dev/null 2>&1
}

require_source_build_tools() {
  local missing=""

  if ! command_exists go; then
    missing="$missing go"
  fi
  if ! command_exists node; then
    missing="$missing node"
  fi
  if ! command_exists npm; then
    missing="$missing npm"
  fi

  if [ -n "$missing" ]; then
    echo "错误: 从源码构建需要以下命令:$missing"
    echo "请先安装 Git、Go 1.26+、Node.js 22+ 和 npm。Ubuntu 上的基础依赖可先执行:"
    echo "  sudo apt update && sudo apt install -y git curl ca-certificates build-essential"
    echo "如果 apt 源中的 Go/Node.js 版本偏旧，请按 Go 和 Node.js 官方方式安装新版。"
    exit 1
  fi

  local go_version go_major go_minor
  go_version="$(go env GOVERSION 2>/dev/null || true)"
  if [[ "$go_version" =~ ^go([0-9]+)\.([0-9]+) ]]; then
    go_major="${BASH_REMATCH[1]}"
    go_minor="${BASH_REMATCH[2]}"
    if [ "$go_major" -lt 1 ] || { [ "$go_major" -eq 1 ] && [ "$go_minor" -lt 26 ]; }; then
      echo "错误: 当前 Go 版本为 $go_version，源码构建需要 Go 1.26+。"
      exit 1
    fi
  fi

  local node_version node_major
  node_version="$(node --version 2>/dev/null || true)"
  node_major="${node_version#v}"
  node_major="${node_major%%.*}"
  if [ -n "$node_major" ] && [ "$node_major" -lt 22 ]; then
    echo "错误: 当前 Node.js 版本为 $node_version，源码构建需要 Node.js 22+。"
    exit 1
  fi
}

build_from_source() {
  if [ ! -d "$REPO_ROOT/server/control-api" ] || [ ! -d "$REPO_ROOT/server/rdp-router-go" ]; then
    return 1
  fi

  require_source_build_tools
  BUILD_DIR="$(mktemp -d)"

  echo "未找到已编译产物，尝试从源码构建..."
  echo "构建管理后台静态文件..."
  (cd "$REPO_ROOT/server/control-api/frontend" && npm ci && npm run build)

  echo "构建 Control API..."
  (cd "$REPO_ROOT/server/control-api" && go build -o "$BUILD_DIR/control-api" .)

  echo "构建 RDP Router..."
  (cd "$REPO_ROOT/server/rdp-router-go" && go build -o "$BUILD_DIR/edgerdp-router" .)

  ROUTER_BIN="$BUILD_DIR/edgerdp-router"
  CONTROL_API_BIN="$BUILD_DIR/control-api"
  STATIC_DIR="$REPO_ROOT/server/control-api/static"
  return 0
}

resolve_artifacts() {
  local current_dir
  current_dir="$(pwd)"

  if [ -f "$current_dir/edgerdp-router" ] && [ -f "$current_dir/control-api" ]; then
    ROUTER_BIN="$current_dir/edgerdp-router"
    CONTROL_API_BIN="$current_dir/control-api"
    if [ -d "$current_dir/static" ]; then
      STATIC_DIR="$current_dir/static"
    fi
    return 0
  fi

  if [ -d "$REPO_ROOT/server/control-api" ] && [ -d "$REPO_ROOT/server/rdp-router-go" ]; then
    build_from_source
    return 0
  fi

  echo "错误: 当前目录未找到 edgerdp-router/control-api，且未检测到可构建的源码树。"
  echo "用法一: 在 git clone 后的仓库根目录执行: sudo bash server/scripts/deploy-all.sh --server-domain desk.example.com"
  echo "用法二: 将 edgerdp-router、control-api、static/ 和 deploy-all.sh 放在同一目录后执行脚本。"
  exit 1
}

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
    -h|--help)
      echo "用法: sudo bash deploy-all.sh --server-domain desk.example.com [--https true|false]"
      echo ""
      echo "常用参数:"
      echo "  --server-domain  对外服务域名，例如 desk.example.com"
      echo "  --web-port       管理后台/API HTTP 端口，默认 4390"
      echo "  --tunnel-port    Agent tunnel 端口，默认 4389"
      echo "  --rdp-port       RDP Router 端口，默认 3389"
      echo "  --https          是否启用 Caddy HTTPS，默认 false"
      echo "  --secret-key     设备凭据加密密钥，默认自动生成或沿用旧配置"
      exit 0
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

resolve_artifacts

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

install -m 755 "$ROUTER_BIN" "$INSTALL_DIR/server/edgerdp-router.new"
mv -f "$INSTALL_DIR/server/edgerdp-router.new" "$INSTALL_DIR/server/edgerdp-router"

install -m 755 "$CONTROL_API_BIN" "$INSTALL_DIR/control-api/control-api.new"
mv -f "$INSTALL_DIR/control-api/control-api.new" "$INSTALL_DIR/control-api/control-api"

if [ -n "$STATIC_DIR" ] && [ -d "$STATIC_DIR" ]; then
  cp -r "$STATIC_DIR"/. "$INSTALL_DIR/control-api/static/"
else
  echo "警告: 未找到管理后台 static/ 目录，Web 页面可能无法打开。"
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
  echo ""
  echo "提示: 当前未启用 HTTPS。公网环境建议后续配置反向代理并重新执行 --https true。"
fi
