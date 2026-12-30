@echo off
chcp 65001 >nul
set "UV_CMD=uv"
where uv >nul 2>&1 || set "UV_CMD=%USERPROFILE%\.local\bin\uv.exe"

echo ======================================================
echo   来客营销伴侣系统 · 全量 15 应用本地一键启动脚本
echo   后端 API : http://127.0.0.1:8000 (文档 /docs)
echo   四端前端 : http://127.0.0.1:5173
echo   GEO 容器 : 如需真实 Go+MySQL 引擎，请另双击 start-geo-docker.bat
echo ======================================================

start "Laike API Server (8000)" cmd /k "cd /d %~dp0apps\api-server && "%UV_CMD%" run uvicorn app.main:app --host 127.0.0.1 --port 8000 --reload"
timeout /t 2 /nobreak >nul
start "Laike Web Portal (5173)" cmd /k "cd /d %~dp0apps\web-portal && npm.cmd run dev"

echo 已启动前后端开发窗口，请打开浏览器访问 http://127.0.0.1:5173
