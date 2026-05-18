#!/bin/bash
set -e

# EdgeRDP Server Ubuntu 部署脚本
# 用法: sudo ./deploy-ubuntu.sh

INSTALL_DIR="/opt/edgerdp"
SERVICE_NAME="edgerdp-router"

echo "=== EdgeRDP Server Deploy ==="

# 检查权限
if [ "$EUID" -ne 0 ]; then
  echo "请使用 sudo 运行"
  exit 1
fi

# 创建目录
mkdir -p "$INSTALL_DIR/server"
mkdir -p "$INSTALL_DIR/server/config"
mkdir -p "/var/log/edgerdp"

# 复制二进制（假设当前目录有编译好的 edgerdp-router）
if [ -f "edgerdp-router" ]; then
  cp edgerdp-router "$INSTALL_DIR/server/"
  chmod +x "$INSTALL_DIR/server/edgerdp-router"
else
  echo "错误: 当前目录未找到 edgerdp-router 二进制文件"
  echo "请先在 Windows 上交叉编译: GOOS=linux GOARCH=amd64 go build -o edgerdp-router ."
  exit 1
fi

# 复制配置
cp config.yaml "$INSTALL_DIR/server/config/config.yaml"

# 写入 systemd service
cat > "/etc/systemd/system/${SERVICE_NAME}.service" << 'EOF'
[Unit]
Description=EdgeRDP SNI Router
After=network.target

[Service]
Type=simple
WorkingDirectory=/opt/edgerdp/server
Environment=EDGERDP_CONFIG=/opt/edgerdp/server/config/config.yaml
ExecStart=/opt/edgerdp/server/edgerdp-router
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

# 重载并启动
systemctl daemon-reload
systemctl enable "$SERVICE_NAME"

# 如果已在运行则重启，否则启动
if systemctl is-active --quiet "$SERVICE_NAME"; then
  systemctl restart "$SERVICE_NAME"
  echo "服务已重启"
else
  systemctl start "$SERVICE_NAME"
  echo "服务已启动"
fi

echo "=== 部署完成 ==="
echo "查看状态: sudo systemctl status $SERVICE_NAME"
echo "查看日志: sudo journalctl -u $SERVICE_NAME -f"
