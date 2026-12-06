# PrismVR

<p align="center">
  <strong>专为 Meta Quest 3 打造的原生 8K VR180 / 3D / 2D 影院播放器</strong><br/>
  OpenXR · ExoPlayer Media3 · Pion/Invar GLES3 · 本地 GPU AI 字幕 · SMB / WebDAV / DLNA / Jellyfin
</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh-CN.md">简体中文</a>
</p>

---

**PrismVR** 是一款面向 **Meta Quest 3** 的开源轻量级原生 VR 视频播放器，配套一个纯 Go 标准库零依赖单文件 **PC 媒体服务端**。

面向**零拷贝 8K60 VR180 播放**、**躺看 VR 人体工学**、**本地 GPU AI 语音识别与双语翻译字幕**以及 **NAS / 局域网多协议直连**从零设计。

![PrismVR 片库](docs/images/library.png)

## 核心特性

### 零拷贝 8K60 OpenXR 播放
- **MediaCodec → OpenXR 合成器直连**：8K60 HEVC/AV1 硬解帧直接送入 `XrSwapchainAndroidSurfaceKHR`（VR180/360° 走 `Equirect2KHR`，平面 2D/3D 走 `Quad`），硬件垂直翻转，零额外 GL Shader 拷贝开销。
- **自动投影识别与刷新率匹配**：自动识别 `VR180 SBS / TB`、`360°`、`3D SBS / TB`、`2D 巨幕`；自动按影片帧率匹配 `72 / 90 / 120 Hz`。
- **多段影片无感合并**：自动将 `Part1 / Part2 / CD1 / A-B` 等分段视频合并为单条影片播放列表，统一进度条与跨段跳转。
- **卡顿原因实时诊断**：区分网络带宽不足与解码掉帧，在 HUD 给出清晰提示。

### 为躺看优化的 VR 交互人体工学
- **躺姿友好居中与仰角调节**：HUD 弹出与居中自适应当前抬头/躺卧俯仰角（`clamp(headPitch - 14°, -55°, 65°)`），盲操态推摇杆上下即可直接调视频仰角（`-60° .. +70°`）。
- **12pt 扣扳机防手抖死区**：按下扳机瞬间锁定微抖偏移，点击不飘移。
- **扳机抓取惯性滚动 + 32pt 进度条**：片库支持扳机拖动带惯性滚动，播放器进度条支持射线悬停时间预览气泡。
- **一键关闭 3D（2D 单眼观看）**：减轻低质量立体片源导致的视觉疲劳。

### 本地 GPU AI 字幕与双语翻译
![PrismVR AI 字幕面板](docs/images/subtitles_popover.png)

- **独立透明 OpenXR 字幕 Quad 层**：插在视频层与 UI 层之间，**字幕出现时绝不把 VR180 3D 压成单眼**；VR180 下位置跟随头部平移、朝向锁定视频仰角（躺看/挪动不漂移），无字幕时段零层提交开销。
- **外挂与 AI 字幕统一通路**：支持同目录 `.srt / .vtt / .ass` 外挂字幕（只读不覆盖）与 AI 生成的原文 / 译文 / 双语轨道；按文件内容指纹缓存，视频改名或移动目录无需重跑。
- **本地 GPU 优先 + 全面兼容 OpenAI 接口**：
  - **语音识别 (ASR)**：管理页按需下载 `whisper.cpp`（CUDA / CPU）+ **Silero VAD v6.2** + `-mc 0` 防静音幻觉复读，也支持任意 OpenAI 兼容 `/v1/audio/transcriptions` 接口。
  - **AI 翻译**：默认通过本机 `llama.cpp` Vulkan 按需拉起 `Qwen3-8B-Q4_K_M`（完全本地零上传、零审查拒答、译完即释放显存），也可接入 LM Studio / Ollama / 任意云端 `/v1/chat/completions` 接口。
  - **Windows 后台片库预生成队列**：在电脑空闲时一键批量预生成整库字幕（可选开启新片自动巡检入队），自动跳过外挂与已缓存视频，通过 Windows `SHQueryUserNotificationState` 检测全屏游戏时自动暂停并释放 GPU 显存，Quest 端手动触发时立即让路插队，全程 `CREATE_NO_WINDOW` 零黑框。
  - **当前位置优先分块出字**：看片途中点「AI 生成字幕」优先识别当前播放点所在分段，边出字边热加载，**不中断、不重缓冲 8K 视频流**。
- **VR 字幕舒适度调节**：实时调节**深度距离 (`0.8m–3.0m`)**、**垂直高度 (`-30°..+10°`)**、**字体大小 (`70%–150%`)** 与 **时间偏移 (`-5.0s..+5.0s`)**。

### 常见网络协议直连与中英国际化
![PrismVR 设置与网络源](docs/images/settings.png)

- **SMB (SMB2 / SMB3)**：内置 `smbj` 客户端 + 本机 `127.0.0.1` HTTP `206` Range 桥接，流畅拖动 8K 进度条。
- **WebDAV**：纯 Java `PROPFIND` + Basic Auth，适配群晖、Alist / OpenList、Nextcloud 等。
- **DLNA / UPnP**：SSDP 组播零配置自动发现，开箱扫出局域网 NAS / 路由器共享。
- **Jellyfin / Emby**：原生 API 鉴权、海报缩略图与 `static=true` 8K 原始流直连播放。
- **免 VR 打字配置同步**：在 PC 管理页配置好 SMB / WebDAV / Jellyfin / Emby 后自动同步并持久化到 Quest 3，关掉电脑后头显依然可直连 NAS 播放。
- **完整中 / 英双语**：自动跟随系统/浏览器语言，Quest 3 设置页与 PC 管理页均支持一键实时切换。

### 零依赖单文件 PC 服务端
![PrismVR PC 管理页](docs/images/pc_dashboard.png)

- 纯 Go 标准库编译为无黑框 Windows 系统托盘程序（`-H=windowsgui`），支持开机自启。
- 内置暗色影院管理页（`http://127.0.0.1:1339/`，仅本机回环可操作），管理媒体目录、网络媒体源与本地 AI 字幕引擎/模型一键下载。
- UDP `:13399` 局域网自动发现，Quest 端免填 IP 自动直连。

---

## 快速开始

### 1. 安装到 Meta Quest 3
通过 ADB 侧载 APK：
```bash
adb install -r PrismVR.apk
```
安装后可在 Quest 3 应用库的 **未知来源（Unknown Sources）** 中打开 PrismVR。

### 2. 启动 PC 服务端（可选；使用本地 AI 字幕时必选）
```bash
cd server
# Windows（静默系统托盘版，无命令行黑框）
go build -ldflags="-H=windowsgui -s -w" -o prism-server.exe .
./prism-server.exe

# macOS / Linux（无托盘模式）
go build -o prism-server .
./prism-server --no-tray
```
浏览器打开 **`http://127.0.0.1:1339/`** 即可添加视频目录、配置 SMB / WebDAV / Jellyfin 网络源，或一键下载本地 AI 字幕引擎与模型。

> **提示**：请确保系统 `PATH` 中已安装 `ffmpeg` 与 `ffprobe`，用于缩略图生成、多段时长探测及 AI 字幕音频提取。

---

## 从源码构建

完整的 Go、C++17 控制器单测、Pion/Invar ARM64 静态库与 Android APK 构建步骤请见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 开源协议

基于 [MIT License](LICENSE) 开源。可选下载的本地 AI 引擎与模型（`whisper.cpp`、`Silero VAD`、`llama.cpp`、`Whisper`、`Qwen3`）均由用户按需从官方上游仓库拉取，遵循其各自的开源协议，不随本仓库打包分发。
