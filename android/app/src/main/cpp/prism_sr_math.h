#pragma once

#include <algorithm>
#include <cmath>
#include <cstdint>

namespace prism {

enum SuperResMode : int {
    kSuperResOff = 0,
    kSuperResHardware = 1,
    kSuperResFsr1 = 2,
};

enum SubFocusMode : int {
    kSubFocusAuto = 0,
    kSubFocusManual = 1,
    kSubFocusSingleEye = 2,
};

struct SrSize {
    int width = 0;
    int height = 0;
};

inline bool shouldUseGpuFsr(int superResMode, int videoW, int videoH) {
    return superResMode == kSuperResFsr1
        && videoW > 0 && videoH > 0
        && videoW <= 4096 && videoH <= 2160;
}

inline SrSize computeSrOutputSize(int videoW, int videoH, int stereo) {
    if (videoW <= 0 || videoH <= 0) {
        return {1920, 1080};
    }
    const int maxW = 4096;
    const int maxH = 2160;
    float scale = (videoW <= 2048 && videoH <= 1080) ? 2.0f : 1.5f;
    if (videoW >= 3840 || videoH >= 2160) {
        scale = 1.0f;
    }
    float outW = (float)videoW * scale;
    float outH = (float)videoH * scale;
    if (outW > (float)maxW) {
        float k = (float)maxW / outW;
        outW *= k;
        outH *= k;
    }
    if (outH > (float)maxH) {
        float k = (float)maxH / outH;
        outW *= k;
        outH *= k;
    }
    int alignW = (stereo == 1) ? 32 : 16;
    int alignH = (stereo == 2) ? 32 : 16;
    int w = std::max(alignW, ((int)std::lround(outW) / alignW) * alignW);
    int h = std::max(alignH, ((int)std::lround(outH) / alignH) * alignH);
    w = std::min(w, maxW);
    h = std::min(h, maxH);
    return {w, h};
}

inline float stepSubtitleDepth(float currentDist, float targetDist, bool autoMode, float dtSec) {
    float goal = autoMode ? std::clamp(targetDist * 0.92f, 0.20f, 3.80f) : std::clamp(targetDist, 0.20f, 4.50f);
    if (!autoMode) {
        return goal;
    }
    const float dt = std::clamp(dtSec, 0.001f, 0.1f);
    const float alpha = 1.0f - std::exp(-dt * 3.6f);
    float next = currentDist + (goal - currentDist) * alpha;
    if (std::fabs(goal - next) < 0.005f) {
        next = goal;
    }
    return std::clamp(next, 0.20f, 3.80f);
}

}
