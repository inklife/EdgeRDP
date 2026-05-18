@echo off
chcp 65001 >nul
setlocal

set "SERVICE_NAME=EdgeRDPAgent"
set "AGENT_PATH=%~dp0agent.exe"
set "CONFIG_PATH=%~dp0agent.yaml"

if not exist "%AGENT_PATH%" (
    echo 错误: 未找到 agent.exe
    exit /b 1
)

echo === EdgeRDP Agent Service 安装 ===
echo 服务名称: %SERVICE_NAME%
echo 程序路径: %AGENT_PATH%

sc query "%SERVICE_NAME%" >nul 2>&1
if %errorlevel% == 0 (
    echo 服务已存在，先删除旧服务...
    sc stop "%SERVICE_NAME%" >nul 2>&1
    timeout /t 2 >nul
    sc delete "%SERVICE_NAME%" >nul 2>&1
    timeout /t 2 >nul
)

sc create "%SERVICE_NAME%" binPath= "\"%AGENT_PATH%\" \"%CONFIG_PATH%\"" start= auto DisplayName= "EdgeRDP Agent Service"
if %errorlevel% neq 0 (
    echo 服务创建失败，请使用管理员权限运行
    exit /b 1
)

sc description "%SERVICE_NAME%" "EdgeRDP 远程桌面接入网关 Agent 服务"
sc start "%SERVICE_NAME%"

echo === 安装完成 ===
echo 查看状态: sc query %SERVICE_NAME%
echo 查看日志: 事件查看器 → Windows 日志 → 应用程序
echo.
pause
