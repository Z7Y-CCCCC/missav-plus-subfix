# MissAV Plus (字幕修复增强版)

当前版本：**`3.13.0-subfix.15`**（MIT License）

基于 MissAV Plus 3.13.0 打造的字幕与下载增强脚本，配套 Windows 本地多线程 Go 下载后台。

## 一键安装用户脚本

- **GitHub Raw 直装链接**（Tampermonkey / Violentmonkey / Via 浏览器）：
  https://raw.githubusercontent.com/Z7Y-CCCCC/missav-plus-subfix/main/missav-plus-subfix.user.js

## 主要功能

- **移动端播放页体验修复**：
  - 修复中文（简/繁）及日文页面顶栏搜索按钮被站点净化规则无条件隐藏的问题。
  - 修复播放页移动端横向溢出、顶栏层级被工具栏遮挡、广告清理误杀顶栏/搜索弹窗与 `@run-at document-start` 早期注入异常。
- **移动端 QQ 风格清晰度选择与 1DM 直传**：
  - 自动拦截网络请求并安全解包混淆主清单，点开「下载」即可选择 `1080p / 720p / 480p / 360p` 多清晰度并显示预估体积。
  - 顶部支持一键记忆目标下载器（`1DM+` / `1DM` / `ADM` / `系统选择`），通过同步 Android Intent 直传后台多线程下载并自动合并 MP4；同时保留 MP4 直链走浏览器下载页及「网页合并后保存」备用方案。
- **字幕增强引擎**：多源抢跑竞速、机翻识别与广告句清洗、双语仅显中文、安卓原生 TextTrack 全屏/画中画双轨、可选云端 AI 滑窗精翻。
- **Windows 本地高速下载后台**（`downloader/`）：双击 `启动高速下载后台.cmd` 运行 `MissAVDownloader.exe`，支持 24 线程并发下载与 FFmpeg 自动封装字幕。

## 手机端（Via 浏览器）推荐用法

1. 在 Via 浏览器中导入 `missav-plus-subfix.user.js`。
2. 打开播放页点击「下载」，首次在底部弹窗顶部「下载到」栏选择已安装的 `1DM+` / `1DM` / `ADM` 或「系统选择」。
3. 直接点击对应清晰度卡片即可唤起外部下载器后台多线程下载并自动合并为 MP4；若需字幕，可单独点击底部「仅导出校准字幕(.srt)」。
