@echo off
chcp 65001 >nul
echo ============================================================
echo   来客营销伴侣 · GEO 优化系统引擎（Docker 一键启动）
echo ============================================================
echo.

where docker >nul 2>nul
if %ERRORLEVEL% NEQ 0 (
    echo [错误] 未检测到 Docker 命令，请先安装并启动 Docker Desktop。
    pause
    exit /b 1
)

echo [1/2] 正在检查 Docker 引擎状态...
docker info >nul 2>nul
if %ERRORLEVEL% NEQ 0 (
    echo [提示] Docker Desktop 尚未启动，请先打开 Docker Desktop 后重试。
    pause
    exit /b 1
)

echo [2/2] 正在启动 services\geo-system\geo_system (MySQL + Redis + geo-server :8200)...
cd /d "%~dp0services\geo-system\geo_system"
docker compose up -d
if %ERRORLEVEL% NEQ 0 (
    echo [错误] Docker Compose 启动失败，请检查上方日志。
    pause
    exit /b 1
)

echo.
echo [完成] GEO 引擎容器已启动！
echo   - 首次初始化安装向导: http://127.0.0.1:8200/admin/
echo   - 来客营销伴侣内嵌入口: 登录商家端后点击左侧「GEO 优化系统」或「GEO 城市分站」即可无缝使用！
echo.
pause
