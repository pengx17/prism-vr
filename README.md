# PrismVR

<p align="center">
  <strong>Native 8K VR180 / 3D / 2D Cinema Player for Meta Quest 3</strong><br/>
  OpenXR · ExoPlayer Media3 · Pion/Invar GLES3 · Local GPU AI Subtitles · SMB / WebDAV / DLNA / Jellyfin
</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh-CN.md">简体中文</a>
</p>

---

**PrismVR** is an open-source, lightweight, high-performance native VR video player for **Meta Quest 3**, paired with an optional single-binary **PC Media Server** (pure Go standard library, zero external dependencies).

Built from the ground up for **zero-copy 8K60 VR180 playback**, **lie-down VR ergonomics**, **local GPU AI subtitles & bilingual translation**, and **direct NAS / LAN streaming** without subscriptions or bloat.

![PrismVR Library](docs/images/library.png)

## Highlights

### Zero-Copy 8K60 OpenXR Playback
- **Direct MediaCodec → OpenXR Compositor**: streams 8K60 HEVC/AV1 straight into `XrSwapchainAndroidSurfaceKHR` (`Equirect2KHR` for VR180/360° and `Quad` for 2D/3D) with hardware vertical flip and zero GPU shader copy.
- **Smart Projection & Refresh Rate**: auto-detects `VR180 SBS / TB`, `360°`, `3D SBS / TB`, and `2D`; dynamically matches Quest 3 display refresh rate (`72 / 90 / 120 Hz`) to video FPS.
- **Multi-Part Movie Merging**: automatically merges split multi-part videos (`Part1 / Part2 / CD1 / A-B`) into a seamless ExoPlayer playlist with unified progress and cross-part seeking.
- **Real-Time Stutter Diagnostics**: distinguishes network bottlenecks from decoder frame drops and surfaces clean diagnostics in the HUD.

### VR-First Ergonomics (Built for Lying Down)
- **Lie-Down Friendly Recenter & Pitch**: HUD and recenter adapt to your current head pitch (`clamp(headPitch - 14°, -55°, 65°)`), and thumbstick Y adjusts video elevation (`-60° .. +70°`) even in blind mode.
- **12pt Wrist-Jitter Deadzone**: prevents accidental laser slip when pulling the trigger.
- **Trigger Drag-to-Scroll with Inertia**: natural drag scrolling in the library plus a 32pt tall VR seekbar with laser hover time preview bubble.
- **Force 2D (Mono) Toggle**: one-tap mono mode for reducing eye fatigue on uncomfortable 3D footage.

### Local GPU AI Subtitles & Bilingual Translation
![PrismVR AI Subtitles Popover](docs/images/subtitles_popover.png)

- **Independent OpenXR Subtitle Quad Layer**: rendered on its own `1536×320` transparent OpenXR composition layer between video and UI — **never forces stereo VR180 back to mono** when subtitles appear, tracks head translation + video pitch cleanly when lying down, and submits zero frames during silence.
- **External + AI Unified Pipeline**: supports sibling `.srt / .vtt / .ass` files (read-only, never overwritten) alongside AI-generated original, translated, and bilingual tracks cached by content fingerprint (survives file moves/renames).
- **Local GPU First, OpenAI-Compatible Everything**:
  - **ASR**: on-demand `whisper.cpp` (CUDA / CPU) + **Silero VAD v6.2** + `-mc 0` anti-hallucination filtering, or any OpenAI-compatible `/v1/audio/transcriptions` endpoint.
  - **Translation**: ephemeral local `llama.cpp` Vulkan (`Qwen3-8B-Q4_K_M` — zero cloud upload, zero over-censorship, unloads VRAM immediately when finished) or any OpenAI-compatible `/v1/chat/completions` endpoint (LM Studio, Ollama, DeepSeek, OpenAI, etc.).
  - **Background Library Pre-Generation (Windows PC)**: batch pre-generate and cache bilingual subtitles for your entire library (or newly added downloads automatically) while your PC is idle — skips external/cached subtitles, auto-pauses and frees GPU VRAM during fullscreen games (`SHQueryUserNotificationState`), yields immediately if Quest 3 triggers a live job, and uses `CREATE_NO_WINDOW` with zero console popups.
  - **Priority Chunk Generation**: triggering AI subtitles mid-playback prioritizes chunks starting from your current timestamp and hot-loads cues without restarting the 8K video stream.
- **VR Comfort Controls**: live sliders for **Depth (`0.8m–3.0m`)**, **Height (`-30°..+10°`)**, **Size (`70%–150%`)**, and **Sync Offset (`-5.0s..+5.0s`)**.

### Direct Network Protocols & Bilingual UI (EN / 中文)
![PrismVR Settings & Network Sources](docs/images/settings.png)

- **SMB (SMB2 / SMB3)**: native `smbj` client with an embedded loopback `127.0.0.1` HTTP `206 Partial Content` Range bridge for smooth 8K seeking.
- **WebDAV**: pure Java `PROPFIND` + Basic Auth injected directly into ExoPlayer (works with Synology, Alist / OpenList, Nextcloud, etc.).
- **DLNA / UPnP**: zero-config SSDP multicast auto-discovery on LAN.
- **Jellyfin & Emby**: native API authentication, poster art, and `static=true` 8K direct play.
- **Zero-Typing Sync**: add SMB / WebDAV / Jellyfin / Emby servers once in the PC Web Dashboard and Quest 3 automatically syncs and persists them for standalone NAS streaming (even when the PC is off).
- **Full EN / 中文 Internationalization**: auto-detects system/browser language with instant live switching on both Quest 3 and PC Dashboard.

### Zero-Dependency PC Media Server
![PrismVR PC Server Dashboard](docs/images/pc_dashboard.png)

- Single portable Go binary (`-H=windowsgui` silent Windows system tray app, zero console window, optional Windows autostart).
- Localhost-only dark cinema Web Dashboard (`http://127.0.0.1:1339/`) for managing media folders, network sources, and one-click on-demand download of local AI subtitle engines & models.
- UDP `:13399` LAN auto-discovery — Quest 3 connects automatically with zero IP typing.

---

## Architecture

```text
┌─────────────────────────────────────────────────────────────────────────┐
│                          Meta Quest 3 (Android)                         │
│                                                                         │
│  ExoPlayer Media3 ──► MediaCodec Surface ──► OpenXR Equirect2 / Quad    │
│  SubtitleManager  ──► 1536×320 Bitmap    ──► OpenXR Subtitle Quad Layer │
│  Pion / Invar UI  ──► GLES3 FBO          ──► OpenXR UI + Ray + Dot      │
│                                                                         │
│  Sources: Local Quest · PrismVR PC Server · SMB2/3 · WebDAV · DLNA ·    │
│           Jellyfin / Emby                                               │
└───────────────────────────────────┬─────────────────────────────────────┘
                                    │ LAN (UDP :13399 Discovery / HTTP :1339)
┌───────────────────────────────────▼─────────────────────────────────────┐
│                      PrismVR PC Server (Go stdlib)                      │
│                                                                         │
│  System Tray + Web Dashboard (localhost:1339) · Recursive Library Scan  │
│  FFmpeg/FFprobe Thumbs & Multi-Part Probe · Content-Hashed Sub Cache    │
│  On-Demand Local GPU Workers: whisper.cpp + Silero VAD · llama.cpp      │
└─────────────────────────────────────────────────────────────────────────┘
```

---

## Quick Start

### 1. Install on Meta Quest 3
Sideload the APK via ADB:
```bash
adb install -r PrismVR.apk
```
PrismVR appears under **Unknown Sources** in your Quest 3 app library.

### 2. Run the PC Media Server (Optional, Required for Local AI Subtitles)
```bash
cd server
# Windows (silent system tray binary, no console window)
go build -ldflags="-H=windowsgui -s -w" -o prism-server.exe .
./prism-server.exe

# macOS / Linux (headless)
go build -o prism-server .
./prism-server --no-tray
```
Open **`http://127.0.0.1:1339/`** in your browser to add video folders, configure SMB/WebDAV/Jellyfin sources, or download local AI subtitle engines (`whisper.cpp`, `Silero VAD`, Whisper GGML models, `llama.cpp` Vulkan, `Qwen3-8B`).

> **Note**: Make sure `ffmpeg` and `ffprobe` are on your `PATH` for thumbnails, duration probing, and AI subtitle audio extraction.

---

## Building from Source

See [CONTRIBUTING.md](CONTRIBUTING.md) for full build instructions covering Go, C++17 controller unit tests, Pion/Invar ARM64 static library compilation, and Android Gradle builds.

## License

Released under the [MIT License](LICENSE). Optional downloadable AI engines and models (`whisper.cpp`, `Silero VAD`, `llama.cpp`, `Whisper`, `Qwen3`) are fetched directly from their official upstream releases under their respective open-source licenses and are not bundled in this repository.
