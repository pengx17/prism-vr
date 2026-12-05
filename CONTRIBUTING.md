# Contributing to PrismVR

Thanks for your interest in contributing to **PrismVR**!

## Code Quality Standards

- **Zero compiler warnings** across Go, C, C++, Java, and Pion (`-Wall -Wextra -Werror` on C++ tests, `go vet ./...` clean, Gradle & Pion builds clean).
- **Zero-copy OpenXR video path**: keep MediaCodec `Surface` wired directly into the OpenXR Android surface swapchain (`XR_FB_composition_layer_image_layout` vertical flip) rather than copying 8K frames through GL shaders.
- **Keep `prism-server` dependency-free**: the PC server (`server/`) uses the Go standard library only so it compiles into a single portable binary. Do not bundle Python runtimes, CUDA DLLs, or model weights into the repository.
- **No Liquid Glass**: all VR panels use clean, opaque/translucent dark cinema surfaces for crisp readability and low compositor overhead on Quest 3.

## Running Tests

### PC Media Server (Go)

```bash
cd server
go vet ./...
go test -v -count=1 ./...
```

### VR Controller State Machine (C++17)

```bash
clang++ -std=c++17 -Wall -Wextra -Werror -Iandroid/app/src/main/cpp tests/controller_test.cpp -o /tmp/prism_ctrl_test
/tmp/prism_ctrl_test
```

### Android APK (Quest 3 ARM64)

Prerequisites:
- OpenJDK 21
- Android SDK (API 35) + NDK 27
- [Pion](https://github.com/AFK-surf/pion) compiler (`pionc2`) & [Invar](https://github.com/AFK-surf/invar) UI packages (`../invar` or `~/.local/src/invar`)

```bash
mkdir -p build/android_arm64
pionc2 build --release --target android_arm64 --no-main --emit-staticlib build/android_arm64/libprism_ui.a ui_pion

cd android
./gradlew --no-daemon assembleDebug
```

## Pull Requests

1. Keep changes focused and well-scoped.
2. Verify all Go and C++ unit tests pass with zero warnings.
3. For UI or OpenXR rendering changes, attach 2x preview renders or Quest 3 captures in your PR description.
