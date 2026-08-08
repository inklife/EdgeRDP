#!/bin/bash
set -e

# EdgeRDP Router Ubuntu 部署脚本
# 用法: sudo ./deploy-ubuntu.sh [--config config.yaml]

INSTALL_DIR="/opt/edgerdp"
SERVICE_NAME="edgerdp-router"
CONFIG_SRC="config.yaml"

echo "=== EdgeRDP Router Deploy ==="

while [ $# -gt 0 ]; do
  case "$1" in
    --config)
      CONFIG_SRC="$2"
      shift 2
      ;;
    -h|--help)
      echo "用法: sudo ./deploy-ubuntu.sh [--config config.yaml]"
      echo ""
      echo "常用参数:"
      echo "  --config  Router 配置文件路径，默认 ./config.yaml"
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

if [ ! -f "edgerdp-router" ]; then
  echo "错误: 当前目录未找到 edgerdp-router 二进制文件"
  echo "请先在 Windows 上交叉编译: GOOS=linux GOARCH=amd64 go build -o edgerdp-router ."
  exit 1
fi

if [ ! -f "$CONFIG_SRC" ]; then
  echo "错误: 未找到 Router 配置文件: $CONFIG_SRC"
  exit 1
fi

if awk -F: '$1 ~ /^[[:space:]]*db_path[[:space:]]*$/ {gsub(/[ "]/, "", $2); if ($2 == "") found=1} END {exit (found ? 0 : 1)}' "$CONFIG_SRC"; then
  echo "警告: $CONFIG_SRC 中 db_path 为空，Router 将只使用静态 routes。"
  echo "如需使用 Control API 动态设备路由，请配置 db_path: \"/opt/edgerdp/control-api/edgerdp.db\"。"
fi

mkdir -p "$INSTALL_DIR/server"
mkdir -p "/var/log/edgerdp"

install -m 755 edgerdp-router "$INSTALL_DIR/server/edgerdp-router.new"
mv -f "$INSTALL_DIR/server/edgerdp-router.new" "$INSTALL_DIR/server/edgerdp-router"

install -m 644 "$CONFIG_SRC" "$INSTALL_DIR/server/config.yaml.new"
mv -f "$INSTALL_DIR/server/config.yaml.new" "$INSTALL_DIR/server/config.yaml"

cat > "/etc/systemd/system/${SERVICE_NAME}.service" << 'EOF'
[Unit]
Description=EdgeRDP SNI Router
After=network.target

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
systemctl enable "$SERVICE_NAME"

if systemctl is-active --quiet "$SERVICE_NAME"; then
  systemctl restart "$SERVICE_NAME"
  echo "服务已重启"
else
  systemctl start "$SERVICE_NAME"
  echo "服务已启动"
fi

echo "=== 部署完成 ==="
echo "Router 配置: $INSTALL_DIR/server/config.yaml"
echo "查看状态: sudo systemctl status $SERVICE_NAME"
echo "查看日志: sudo journalctl -u $SERVICE_NAME -f"
