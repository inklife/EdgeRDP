#!/bin/bash
set -e

INSTALL_DIR="/opt/edgerdp"
SERVICE_NAME="edgerdp-api"
SERVER_DOMAIN=""
WEB_PORT="4390"
TUNNEL_PORT="4389"
HTTPS="true"
SECRET_KEY=""

echo "=== EdgeRDP Control API Deploy ==="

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
    --https)
      HTTPS="$2"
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
  echo "错误: 请指定 --server-domain，例如：sudo bash deploy-control-api.sh --server-domain desk.example.com"
  exit 1
fi

if [ "$HTTPS" = "true" ]; then
  WEB_LISTEN_HOST="127.0.0.1"
  PUBLIC_SCHEME="https"
else
  WEB_LISTEN_HOST="0.0.0.0"
  PUBLIC_SCHEME="http"
fi

mkdir -p "$INSTALL_DIR/control-api"
mkdir -p "$INSTALL_DIR/control-api/static"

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

if [ -f "control-api" ]; then
  install -m 755 control-api "$INSTALL_DIR/control-api/control-api.new"
  mv -f "$INSTALL_DIR/control-api/control-api.new" "$INSTALL_DIR/control-api/control-api"
else
  echo "错误: 当前目录未找到 control-api 二进制文件"
  exit 1
fi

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
  listen_port: 3389

https:
  enabled: $HTTPS
  provider: "caddy"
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

cat > "/etc/systemd/system/${SERVICE_NAME}.service" << 'EOF'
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

systemctl daemon-reload
systemctl enable "$SERVICE_NAME"

if systemctl is-active --quiet "$SERVICE_NAME"; then
  systemctl restart "$SERVICE_NAME"
  echo "服务已重启"
else
  systemctl start "$SERVICE_NAME"
  echo "服务已启动"
fi

echo "=== 部署完成 ==="
if [ "$HTTPS" = "true" ]; then
  echo "管理后台: https://$SERVER_DOMAIN"
  echo "Control API 本机监听: 127.0.0.1:$WEB_PORT"
else
  echo "管理后台: http://$SERVER_DOMAIN:$WEB_PORT"
fi
echo "Agent Tunnel: $SERVER_DOMAIN:$TUNNEL_PORT"
echo "默认账号: admin / admin（首次登录后必须修改密码）"
echo "查看状态: sudo systemctl status $SERVICE_NAME"
