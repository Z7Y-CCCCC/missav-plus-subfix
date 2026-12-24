# MissAV Plus (字幕修复增强版)

当前版本：**`3.13.0-subfix.16`**（MIT License）

基于 MissAV Plus 3.13.0 打造的字幕与下载增强脚本，配套 Windows 本地多线程 Go 下载后台。

## 一键安装用户脚本

- **GitHub Raw 直装链接**（Tampermonkey / Violentmonkey / Via 浏览器）：
  https://raw.githubusercontent.com/Z7Y-CCCCC/missav-plus-subfix/main/missav-plus-subfix.user.js

## 主要功能

- **移动端播放页体验修复**：
  - 修复中文（简/繁）及日文页面顶栏搜索按钮被站点净化规则无条件隐藏的问题。
  - 修复播放页移动端横向溢出、顶栏层级被工具栏遮挡、广告清理误杀顶栏/搜索弹窗与 `@run-at document-start` 早期注入异常。
- **移动端 QQ 风格清晰度选择与 1DM 官方协议直传**：
  - 自动拦截网络请求并安全解包混淆主清单，点开「下载」即可选择 `1080p / 720p / 480p / 360p` 多清晰度并显示预估体积。
  - 采用 1DM 官方 `scheme=idmdownload` 原生 `<a href="intent:...">` 链接并自动附带 `S.extra_referer`、`S.extra_useragent` 与 `S.extra_filename`，绕过 MissAV CDN 403 防盗链；顶部支持一键切换 `1DM 通用` / `1DM` / `1DM+` / `1DM Lite` / `ADM` / `系统选择`。
  - 底部提供「复制本页给1DM浏览器」与「复制防盗链 Referer」快捷兜底按钮，同时保留 MP4 直链走浏览器下载页及「网页合并后保存」备用方案。
- **字幕增强引擎**：多源抢跑竞速、机翻识别与广告句清洗、双语仅显中文、安卓原生 TextTrack 全屏/画中画双轨、可选云端 AI 滑窗精翻。
- **Windows 本地高速下载后台**（`downloader/`）：双击 `启动高速下载后台.cmd` 运行 `MissAVDownloader.exe`，支持 24 线程并发下载与 FFmpeg 自动封装字幕。

## 手机端（Via 浏览器 + 1DM）推荐用法

1. 在 Via 浏览器中导入 `missav-plus-subfix.user.js`（确保 Via 设置中允许「拉起外部应用 / 打开第三方应用」）。
2. 打开播放页点击「下载」，默认「`1DM 通用`」会自动匹配 1DM / 1DM+ / 1DM Lite；直接点击清晰度按钮即可带防盗链 Referer 拉起 1DM 后台下载并自动合并为 MP4。
3. 如因系统策略未自动跳转，或手动粘贴裸链接在 1DM 报 403/无法下载：
   - **方法 A（最稳）**：点弹窗底部「复制本页给1DM浏览器」，粘贴到 **1DM 内置浏览器** 打开播放 1 秒，点 1DM 右上角抓包图标直接选清晰度下载；
   - **方法 B**：点「复制链接」粘贴进 1DM `+` 后，再点「复制防盗链 Referer」填入 1DM 高级请求头的 `Referer` 字段。
