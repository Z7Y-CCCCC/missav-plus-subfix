@echo off
chcp 65001 >nul
cd /d "%~dp0"
echo 正在启动 MissAV 本地高速多连接下载引擎...
start "" "%~dp0MissAVDownloader.exe" -open
