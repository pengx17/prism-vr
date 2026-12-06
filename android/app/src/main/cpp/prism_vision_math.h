#pragma once

#include <algorithm>
#include <cmath>
#include <cstdint>

namespace prism {

enum EnvMode : int {
    kEnvAuto = 0,
    kEnvRoom = 1,
    kEnvCinema = 2,
};

enum SeatPreset : int {
    kSeatCustom = 0,
    kSeatFront = 1,
    kSeatMiddle = 2,
    kSeatBack = 3,
};

struct CurvedCinemaParams {
    float radius = 2.4f;
    float centralAngle = 1.25f;
    float aspectRatio = 16.0f / 9.0f;
    float arcWidth = 3.48f;
    float height = 1.96f;
};

inline float seatDistanceForPreset(int seat) {
    switch (seat) {
        case kSeatFront: return 1.75f;
        case kSeatMiddle: return 2.40f;
        case kSeatBack: return 3.35f;
        default: return 2.40f;
    }
}

inline int inferSeatPresetFromDistance(float dist) {
    if (std::fabs(dist - 1.75f) < 0.08f) return kSeatFront;
    if (std::fabs(dist - 2.40f) < 0.08f) return kSeatMiddle;
    if (std::fabs(dist - 3.35f) < 0.08f) return kSeatBack;
    return kSeatCustom;
}

inline float computeTargetPassthroughOpacity(
    int envMode,
    float immersion,
    bool inPlayer,
    bool playing,
    bool uiVisible,
    int proj) {
    const float imm = std::clamp(immersion, 0.0f, 1.0f);
    if (envMode == kEnvCinema) {
        return 0.0f;
    }
    if (!inPlayer) {
        return 0.94f;
    }
    if (proj == 2) {
        return 0.0f;
    }
    if (proj == 1) {
        if (!playing || uiVisible) {
            return (envMode == kEnvRoom) ? 0.55f : 0.35f;
        }
        return 0.0f;
    }
    if (!playing || uiVisible) {
        return (envMode == kEnvRoom) ? 0.94f : 0.82f;
    }
    if (envMode == kEnvRoom) {
        return std::clamp(1.0f - imm * 0.45f, 0.35f, 1.0f);
    }
    return std::clamp(1.0f - imm, 0.0f, 1.0f);
}

inline float stepPassthroughOpacity(float current, float target, float dtSec) {
    const float dt = std::clamp(dtSec, 0.001f, 0.1f);
    const float alpha = 1.0f - std::exp(-2.8f * dt);
    float next = current + (target - current) * alpha;
    if (std::fabs(target - next) < 0.003f) {
        next = target;
    }
    return std::clamp(next, 0.0f, 1.0f);
}

inline CurvedCinemaParams computeCurvedCinema(float distance, int videoW, int videoH, int stereo) {
    CurvedCinemaParams out;
    float ar = (videoW > 0 && videoH > 0) ? ((float)videoW / (float)videoH) : (16.0f / 9.0f);
    if (stereo == 1 && ar > 2.4f) ar *= 0.5f;
    if (stereo == 2 && ar < 1.2f) ar *= 2.0f;
    ar = std::clamp(ar, 0.5f, 3.0f);

    const float baseDist = 2.4f;
    float w = baseDist * 1.45f;
    float h = w / ar;
    const float maxH = baseDist * 1.25f;
    if (h > maxH) {
        h = maxH;
        w = h * ar;
    }
    const float radius = std::clamp(distance, 1.0f, 4.5f);
    const float angle = std::clamp(w / radius, 0.42f, 1.58f);
    const float arcW = radius * angle;
    out.radius = radius;
    out.centralAngle = angle;
    out.aspectRatio = ar;
    out.arcWidth = arcW;
    out.height = arcW / ar;
    return out;
}

inline bool stepPinchState(bool prevPinch, float strength, bool flagActive) {
    if (prevPinch) {
        return flagActive || strength >= 0.55f;
    }
    return flagActive || strength >= 0.78f;
}

inline void fillSoftEdgeVignetteRgba(uint8_t* rgba, int w, int h) {
    if (!rgba || w <= 0 || h <= 0) return;
    const float feather = 0.11f;
    const float cornerR = 0.085f;
    const float innerHalf = 0.5f - feather;
    for (int y = 0; y < h; y++) {
        float ny = ((float)y + 0.5f) / (float)h - 0.5f;
        for (int x = 0; x < w; x++) {
            float nx = ((float)x + 0.5f) / (float)w - 0.5f;
            float ax = std::fabs(nx) - (innerHalf - cornerR);
            float ay = std::fabs(ny) - (innerHalf - cornerR);
            float ox = std::max(ax, 0.0f);
            float oy = std::max(ay, 0.0f);
            float dist = std::sqrt(ox * ox + oy * oy) + std::min(std::max(ax, ay), 0.0f) - cornerR;
            float t = std::clamp(dist / feather, 0.0f, 1.0f);
            float smooth = t * t * (3.0f - 2.0f * t);
            uint8_t a = (uint8_t)std::clamp(smooth * 255.0f, 0.0f, 255.0f);
            size_t idx = ((size_t)y * (size_t)w + (size_t)x) * 4;
            rgba[idx + 0] = 0;
            rgba[idx + 1] = 0;
            rgba[idx + 2] = 0;
            rgba[idx + 3] = a;
        }
    }
}

inline void fillCinemaGlowRgba(uint8_t* rgba, int w, int h) {
    if (!rgba || w <= 0 || h <= 0) return;
    for (int y = 0; y < h; y++) {
        float ny = (((float)y + 0.5f) / (float)h) * 2.0f - 1.0f;
        for (int x = 0; x < w; x++) {
            float nx = (((float)x + 0.5f) / (float)w) * 2.0f - 1.0f;
            float r = std::sqrt(nx * nx * 0.72f + ny * ny * 1.15f);
            float falloff = std::clamp(1.0f - r, 0.0f, 1.0f);
            float a = falloff * falloff * 0.34f;
            uint8_t rb = (uint8_t)std::clamp(0.42f * a * 255.0f, 0.0f, 255.0f);
            uint8_t gb = (uint8_t)std::clamp(0.50f * a * 255.0f, 0.0f, 255.0f);
            uint8_t bb = (uint8_t)std::clamp(0.70f * a * 255.0f, 0.0f, 255.0f);
            uint8_t ab = (uint8_t)std::clamp(a * 255.0f, 0.0f, 255.0f);
            size_t idx = ((size_t)y * (size_t)w + (size_t)x) * 4;
            rgba[idx + 0] = rb;
            rgba[idx + 1] = gb;
            rgba[idx + 2] = bb;
            rgba[idx + 3] = ab;
        }
    }
}

}
