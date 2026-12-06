#pragma once

#include <algorithm>
#include <cmath>

namespace prism {

inline constexpr float kSubPi = 3.14159265358979323846f;
inline constexpr float kSubDeadzoneRad = 12.0f * kSubPi / 180.0f;
inline constexpr float kSubFollowSpeed = 5.2f;

inline float wrapAngleRad(float a) {
    while (a > kSubPi) a -= 2.0f * kSubPi;
    while (a < -kSubPi) a += 2.0f * kSubPi;
    return a;
}

inline float stepSubtitleFollowYaw(float curSubYaw, float headYaw, float baseYaw, bool followEnabled, float dtSec) {
    if (!followEnabled) {
        return wrapAngleRad(baseYaw);
    }
    float err = wrapAngleRad(headYaw - curSubYaw);
    if (std::fabs(err) <= kSubDeadzoneRad) {
        return wrapAngleRad(curSubYaw);
    }
    float excess = (err > 0.0f) ? (err - kSubDeadzoneRad) : (err + kSubDeadzoneRad);
    float dt = std::clamp(dtSec, 0.0f, 0.1f);
    float alpha = 1.0f - std::exp(-dt * kSubFollowSpeed);
    return wrapAngleRad(curSubYaw + excess * alpha);
}

}
