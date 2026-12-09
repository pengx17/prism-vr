#include <EGL/egl.h>
#include <GLES3/gl3.h>
#include <android/log.h>
#include <jni.h>
#define XR_USE_PLATFORM_ANDROID
#define XR_USE_GRAPHICS_API_OPENGL_ES
#include <openxr/openxr.h>
#include <openxr/openxr_platform.h>
#include <pthread.h>
#include <unistd.h>

#include <algorithm>
#include <atomic>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "prism_controller.h"
#include "prism_fsr1.h"
#include "prism_invar_host.h"
#include "prism_sr_math.h"
#include "prism_subtitle_math.h"
#include "prism_vision_math.h"

#define LOGI(...) __android_log_print(ANDROID_LOG_INFO, "PrismXR", __VA_ARGS__)
#define LOGE(...) __android_log_print(ANDROID_LOG_ERROR, "PrismXR", __VA_ARGS__)

static constexpr int kUiPxW = 1440;
static constexpr int kUiPxH = 900;
static constexpr double kUiScale = 1.5;
static constexpr float kUiPtW = 960.0f;
static constexpr float kUiPtH = 600.0f;
static constexpr int kDotPx = 64;
static constexpr int kRayPxW = 32;
static constexpr int kRayPxH = 64;
static constexpr int kSubPxW = 1536;
static constexpr int kSubPxH = 320;
static constexpr int kVignettePx = 256;
static constexpr int kGlowPx = 256;
static constexpr float kPi = 3.14159265358979323846f;
static constexpr int32_t kPtrDown = 0;
static constexpr int32_t kPtrMove = 1;
static constexpr int32_t kPtrUp = 2;
static constexpr int32_t kPtrLeave = 3;

template <typename T>
static T xrMake(XrStructureType t) {
    T v{};
    v.type = t;
    return v;
}

struct Vec3 {
    float x, y, z;
};

static Vec3 vAdd(Vec3 a, Vec3 b) { return {a.x + b.x, a.y + b.y, a.z + b.z}; }
static Vec3 vSub(Vec3 a, Vec3 b) { return {a.x - b.x, a.y - b.y, a.z - b.z}; }
static Vec3 vMul(Vec3 a, float s) { return {a.x * s, a.y * s, a.z * s}; }
static float vDot(Vec3 a, Vec3 b) { return a.x * b.x + a.y * b.y + a.z * b.z; }
static Vec3 vCross(Vec3 a, Vec3 b) { return {a.y * b.z - a.z * b.y, a.z * b.x - a.x * b.z, a.x * b.y - a.y * b.x}; }
static float vLen(Vec3 a) { return std::sqrt(vDot(a, a)); }
static Vec3 vNorm(Vec3 a) {
    float l = vLen(a);
    return l > 1e-6f ? vMul(a, 1.0f / l) : Vec3{0.0f, 0.0f, 1.0f};
}

static XrQuaternionf quatFromBasis(Vec3 x, Vec3 y, Vec3 z) {
    float m00 = x.x, m01 = y.x, m02 = z.x;
    float m10 = x.y, m11 = y.y, m12 = z.y;
    float m20 = x.z, m21 = y.z, m22 = z.z;
    float tr = m00 + m11 + m22;
    XrQuaternionf q;
    if (tr > 0.0f) {
        float s = std::sqrt(tr + 1.0f) * 2.0f;
        q.w = 0.25f * s;
        q.x = (m21 - m12) / s;
        q.y = (m02 - m20) / s;
        q.z = (m10 - m01) / s;
    } else if (m00 > m11 && m00 > m22) {
        float s = std::sqrt(1.0f + m00 - m11 - m22) * 2.0f;
        q.w = (m21 - m12) / s;
        q.x = 0.25f * s;
        q.y = (m01 + m10) / s;
        q.z = (m02 + m20) / s;
    } else if (m11 > m22) {
        float s = std::sqrt(1.0f + m11 - m00 - m22) * 2.0f;
        q.w = (m02 - m20) / s;
        q.x = (m01 + m10) / s;
        q.y = 0.25f * s;
        q.z = (m12 + m21) / s;
    } else {
        float s = std::sqrt(1.0f + m22 - m00 - m11) * 2.0f;
        q.w = (m10 - m01) / s;
        q.x = (m02 + m20) / s;
        q.y = (m12 + m21) / s;
        q.z = 0.25f * s;
    }
    float ql = std::sqrt(q.x * q.x + q.y * q.y + q.z * q.z + q.w * q.w);
    if (ql > 1e-6f) {
        q.x /= ql; q.y /= ql; q.z /= ql; q.w /= ql;
    } else {
        q = {0.0f, 0.0f, 0.0f, 1.0f};
    }
    return q;
}

static Vec3 qRotate(XrQuaternionf q, Vec3 v) {
    Vec3 u{q.x, q.y, q.z};
    float s = q.w;
    Vec3 uv{u.y * v.z - u.z * v.y, u.z * v.x - u.x * v.z, u.x * v.y - u.y * v.x};
    Vec3 uuv{u.y * uv.z - u.z * uv.y, u.z * uv.x - u.x * uv.z, u.x * uv.y - u.y * uv.x};
    return vAdd(v, vAdd(vMul(uv, 2.0f * s), vMul(uuv, 2.0f)));
}

static XrQuaternionf qMul(XrQuaternionf a, XrQuaternionf b) {
    return {
        a.w * b.x + a.x * b.w + a.y * b.z - a.z * b.y,
        a.w * b.y - a.x * b.z + a.y * b.w + a.z * b.x,
        a.w * b.z + a.x * b.y - a.y * b.x + a.z * b.w,
        a.w * b.w - a.x * b.x - a.y * b.y - a.z * b.z
    };
}

static XrQuaternionf qFromAxisAngle(Vec3 axis, float rad) {
    float half = rad * 0.5f;
    float s = std::sin(half);
    return {axis.x * s, axis.y * s, axis.z * s, std::cos(half)};
}

static float yawFromQuat(XrQuaternionf q) {
    Vec3 fwd = qRotate(q, {0.0f, 0.0f, -1.0f});
    return std::atan2(-fwd.x, -fwd.z);
}

static float pitchDegFromQuat(XrQuaternionf q) {
    Vec3 fwd = qRotate(q, {0.0f, 0.0f, -1.0f});
    return std::asin(std::clamp(fwd.y, -0.98f, 0.98f)) * 180.0f / kPi;
}

struct SharedData {
    bool serverOnline = false;
    int pcConnState = 2;
    bool inPlayer = false;
    bool playing = false;
    double posSec = 0.0;
    double durSec = 0.0;
    int proj = 1;
    int stereo = 1;
    float distance = 2.4f;
    float pitchDeg = 0.0f;
    bool swapEyes = false;
    bool forceMono = false;
    int viewMode = 0;
    int hzMode = 0;
    float videoFps = 60.0f;
    int videoW = 0;
    int videoH = 0;
    bool showRestartHint = false;
    bool stutterAlert = false;
    bool hasStutterPill = false;

    int langMode = 0;
    bool isEn = false;
    bool subEnabled = true;
    int subTrackIdx = -1;
    float subDist = 2.2f;
    float subHeightDeg = -16.0f;
    float subScale = 1.0f;
    float subOffsetSec = 0.0f;
    int subJobProgress = -1;
    bool subAiReady = false;
    int subStyle = 0;
    int subFollow = 1;
    int subFocusMode = prism::kSubFocusAuto;
    float autoSubDist = 0.0f;

    int superResMode = prism::kSuperResHardware;
    bool srGpuActive = false;
    float srSharpness = 0.25f;

    int envMode = 0;
    float immersion = 0.78f;
    bool cinemaCurved = true;
    int seatPreset = 2;
    bool softEdge = false;

    bool pendingPopoverChange = false;
    bool pendingPopoverVal = false;
    bool pendingHideHud = false;
    bool pendingRecenter = false;
    bool hzDirty = true;
    bool scalarDirty = true;

    int simSeq = 0;
    int simKind = 0;
    int simHand = 1;
    float simX = 0.0f;
    float simY = 0.0f;
    float simDurSec = 0.0f;
};

static JavaVM* g_vm = nullptr;
static jobject g_activity = nullptr;
static jmethodID g_mSurfaceCreated = nullptr;
static jmethodID g_mSurfaceDestroyed = nullptr;
static jmethodID g_mUiCommand = nullptr;
static jmethodID g_mCtrlAction = nullptr;
static jmethodID g_mActualHz = nullptr;
static jmethodID g_mCompOverrun = nullptr;
static jmethodID g_mSrOesReady = nullptr;
static jmethodID g_mUpdateSrTex = nullptr;

static std::atomic<bool> g_running{false};
static std::atomic<bool> g_srFrameReady{false};
static std::thread g_xrThread;
static std::mutex g_sharedMu;
static SharedData g_shared;

static std::mutex g_subMu;
static std::vector<uint8_t> g_subRgba;
static bool g_subVisible = false;
static bool g_subDirty = false;

static double monotonicSec() {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (double)ts.tv_sec + (double)ts.tv_nsec * 1e-9;
}

static void renderDotTexture(GLuint fbo) {
    std::vector<uint8_t> rgba(kDotPx * kDotPx * 4, 0);
    const float half = (kDotPx - 1) * 0.5f;
    for (int y = 0; y < kDotPx; y++) {
        for (int x = 0; x < kDotPx; x++) {
            float dx = (x - half) / half;
            float dy = (y - half) / half;
            float r = std::sqrt(dx * dx + dy * dy);
            float alpha = 0.0f;
            float lum = 1.0f;
            if (r <= 0.62f) {
                alpha = 1.0f;
                lum = 1.0f;
            } else if (r <= 0.72f) {
                float t = (r - 0.62f) / 0.10f;
                alpha = 1.0f;
                lum = 1.0f - 0.85f * t;
            } else if (r <= 0.90f) {
                alpha = 1.0f;
                lum = 0.15f;
            } else if (r <= 1.0f) {
                alpha = 1.0f - (r - 0.90f) / 0.10f;
                lum = 0.15f;
            }
            uint8_t a = (uint8_t)std::clamp(alpha * 255.0f, 0.0f, 255.0f);
            uint8_t c = (uint8_t)std::clamp(lum * alpha * 255.0f, 0.0f, 255.0f);
            size_t idx = (size_t)(y * kDotPx + x) * 4;
            rgba[idx + 0] = c;
            rgba[idx + 1] = c;
            rgba[idx + 2] = c;
            rgba[idx + 3] = a;
        }
    }
    GLint tex = 0;
    glBindFramebuffer(GL_FRAMEBUFFER, fbo);
    glGetFramebufferAttachmentParameteriv(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_FRAMEBUFFER_ATTACHMENT_OBJECT_NAME, &tex);
    if (tex > 0) {
        glBindTexture(GL_TEXTURE_2D, (GLuint)tex);
        glTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, kDotPx, kDotPx, GL_RGBA, GL_UNSIGNED_BYTE, rgba.data());
    }
    glBindFramebuffer(GL_FRAMEBUFFER, 0);
}

static void renderRayTexture(GLuint fbo) {
    std::vector<uint8_t> rgba(kRayPxW * kRayPxH * 4, 0);
    for (int y = 0; y < kRayPxH; y++) {
        float v = (float)y / (float)(kRayPxH - 1);
        float fadeStart = std::clamp(v / 0.14f, 0.0f, 1.0f);
        float fadeEnd = std::clamp((1.0f - v) / 0.04f, 0.35f, 1.0f);
        float vAlpha = fadeStart * fadeEnd;
        for (int x = 0; x < kRayPxW; x++) {
            float u = ((float)x / (float)(kRayPxW - 1)) * 2.0f - 1.0f;
            float core = std::exp(-u * u * 7.5f);
            float halo = std::exp(-u * u * 2.2f) * 0.45f;
            float a = std::clamp((core + halo) * vAlpha, 0.0f, 1.0f);
            float r = std::clamp((0.88f + 0.12f * core) * a, 0.0f, 1.0f);
            float g = std::clamp((0.94f + 0.06f * core) * a, 0.0f, 1.0f);
            float b = std::clamp(1.0f * a, 0.0f, 1.0f);
            size_t idx = (size_t)(y * kRayPxW + x) * 4;
            rgba[idx + 0] = (uint8_t)(r * 255.0f);
            rgba[idx + 1] = (uint8_t)(g * 255.0f);
            rgba[idx + 2] = (uint8_t)(b * 255.0f);
            rgba[idx + 3] = (uint8_t)(a * 255.0f);
        }
    }
    GLint tex = 0;
    glBindFramebuffer(GL_FRAMEBUFFER, fbo);
    glGetFramebufferAttachmentParameteriv(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_FRAMEBUFFER_ATTACHMENT_OBJECT_NAME, &tex);
    if (tex > 0) {
        glBindTexture(GL_TEXTURE_2D, (GLuint)tex);
        glTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, kRayPxW, kRayPxH, GL_RGBA, GL_UNSIGNED_BYTE, rgba.data());
    }
    glBindFramebuffer(GL_FRAMEBUFFER, 0);
}

static void uploadGeneratedRgba(GLuint fbo, int w, int h, const std::vector<uint8_t>& rgba) {
    GLint tex = 0;
    glBindFramebuffer(GL_FRAMEBUFFER, fbo);
    glGetFramebufferAttachmentParameteriv(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_FRAMEBUFFER_ATTACHMENT_OBJECT_NAME, &tex);
    if (tex > 0) {
        glBindTexture(GL_TEXTURE_2D, (GLuint)tex);
        glTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, w, h, GL_RGBA, GL_UNSIGNED_BYTE, rgba.data());
    }
    glBindFramebuffer(GL_FRAMEBUFFER, 0);
}

static void renderVignetteTexture(GLuint fbo) {
    std::vector<uint8_t> rgba((size_t)kVignettePx * kVignettePx * 4, 0);
    prism::fillSoftEdgeVignetteRgba(rgba.data(), kVignettePx, kVignettePx);
    uploadGeneratedRgba(fbo, kVignettePx, kVignettePx, rgba);
}

static void renderGlowTexture(GLuint fbo) {
    std::vector<uint8_t> rgba((size_t)kGlowPx * kGlowPx * 4, 0);
    prism::fillCinemaGlowRgba(rgba.data(), kGlowPx, kGlowPx);
    uploadGeneratedRgba(fbo, kGlowPx, kGlowPx, rgba);
}

static bool intersectRayQuad(
    Vec3 rayOrigin, Vec3 rayDir,
    XrPosef quadPose, float quadW, float quadH,
    float& outUiX, float& outUiY, Vec3& outHitWorld) {
    Vec3 qPos{quadPose.position.x, quadPose.position.y, quadPose.position.z};
    Vec3 qNormal = qRotate(quadPose.orientation, {0.0f, 0.0f, 1.0f});
    float denom = vDot(rayDir, qNormal);
    if (std::fabs(denom) < 1e-4f) return false;
    float t = vDot(vSub(qPos, rayOrigin), qNormal) / denom;
    if (t <= 0.05f || t > 8.0f) return false;

    Vec3 hit = vAdd(rayOrigin, vMul(rayDir, t));
    Vec3 rel = vSub(hit, qPos);
    Vec3 qRight = qRotate(quadPose.orientation, {1.0f, 0.0f, 0.0f});
    Vec3 qUp = qRotate(quadPose.orientation, {0.0f, 1.0f, 0.0f});
    float lx = vDot(rel, qRight);
    float ly = vDot(rel, qUp);
    if (std::fabs(lx) > quadW * 0.5f || std::fabs(ly) > quadH * 0.5f) return false;

    float u = (lx / quadW) + 0.5f;
    float v = 0.5f - (ly / quadH);
    outUiX = u * kUiPtW;
    outUiY = v * kUiPtH;
    outHitWorld = hit;
    return true;
}

static float pickTargetRefreshRate(const std::vector<float>& supported, bool inPlayer, int hzMode, float videoFps) {
    if (supported.empty()) return 90.0f;
    auto nearest = [&](float want) {
        float best = supported[0];
        float bestDiff = std::fabs(best - want);
        for (float r : supported) {
            float d = std::fabs(r - want);
            if (d < bestDiff) {
                bestDiff = d;
                best = r;
            }
        }
        return best;
    };
    auto hasRate = [&](float want) {
        for (float r : supported) {
            if (std::fabs(r - want) < 1.5f) return r;
        }
        return 0.0f;
    };

    if (hzMode == 72 || hzMode == 90 || hzMode == 120) {
        return nearest((float)hzMode);
    }
    if (!inPlayer) {
        if (float r = hasRate(90.0f); r > 0.0f) return r;
        return nearest(90.0f);
    }
    if (videoFps >= 58.0f && videoFps <= 62.0f) {
        if (float r = hasRate(120.0f); r > 0.0f) return r;
        if (float r = hasRate(60.0f); r > 0.0f) return r;
    } else if (videoFps >= 23.0f && videoFps <= 25.5f) {
        if (float r = hasRate(72.0f); r > 0.0f) return r;
    } else if (videoFps >= 28.5f && videoFps <= 31.5f) {
        if (float r = hasRate(120.0f); r > 0.0f) return r;
        if (float r = hasRate(90.0f); r > 0.0f) return r;
    }
    if (float r = hasRate(90.0f); r > 0.0f) return r;
    return nearest(90.0f);
}

static void xrThreadMain() {
    JNIEnv* env = nullptr;
    if (g_vm->AttachCurrentThread(&env, nullptr) != JNI_OK || !env) {
        LOGE("AttachCurrentThread failed");
        return;
    }

    EGLDisplay eglDisplay = eglGetDisplay(EGL_DEFAULT_DISPLAY);
    eglInitialize(eglDisplay, nullptr, nullptr);
    const EGLint cfgAttribs[] = {
        EGL_RENDERABLE_TYPE, EGL_OPENGL_ES3_BIT,
        EGL_SURFACE_TYPE, EGL_PBUFFER_BIT,
        EGL_RED_SIZE, 8,
        EGL_GREEN_SIZE, 8,
        EGL_BLUE_SIZE, 8,
        EGL_ALPHA_SIZE, 8,
        EGL_NONE
    };
    EGLConfig eglConfig = nullptr;
    EGLint numConfigs = 0;
    eglChooseConfig(eglDisplay, cfgAttribs, &eglConfig, 1, &numConfigs);
    const EGLint ctxAttribs[] = {EGL_CONTEXT_CLIENT_VERSION, 3, EGL_NONE};
    EGLContext eglContext = eglCreateContext(eglDisplay, eglConfig, EGL_NO_CONTEXT, ctxAttribs);
    const EGLint pbAttribs[] = {EGL_WIDTH, 16, EGL_HEIGHT, 16, EGL_NONE};
    EGLSurface eglSurface = eglCreatePbufferSurface(eglDisplay, eglConfig, pbAttribs);
    eglMakeCurrent(eglDisplay, eglSurface, eglSurface, eglContext);

    PFN_xrInitializeLoaderKHR xrInitializeLoaderKHR = nullptr;
    xrGetInstanceProcAddr(XR_NULL_HANDLE, "xrInitializeLoaderKHR", (PFN_xrVoidFunction*)&xrInitializeLoaderKHR);
    if (xrInitializeLoaderKHR) {
        auto initInfo = xrMake<XrLoaderInitInfoAndroidKHR>(XR_TYPE_LOADER_INIT_INFO_ANDROID_KHR);
        initInfo.applicationVM = g_vm;
        initInfo.applicationContext = g_activity;
        xrInitializeLoaderKHR((const XrLoaderInitInfoBaseHeaderKHR*)&initInfo);
    }

    uint32_t extCount = 0;
    xrEnumerateInstanceExtensionProperties(nullptr, 0, &extCount, nullptr);
    std::vector<XrExtensionProperties> availExts(extCount, xrMake<XrExtensionProperties>(XR_TYPE_EXTENSION_PROPERTIES));
    xrEnumerateInstanceExtensionProperties(nullptr, extCount, &extCount, availExts.data());
    auto hasExt = [&](const char* name) {
        for (const auto& e : availExts) {
            if (std::strcmp(e.extensionName, name) == 0) return true;
        }
        return false;
    };

    std::vector<const char*> exts;
    exts.push_back(XR_KHR_OPENGL_ES_ENABLE_EXTENSION_NAME);
    exts.push_back(XR_KHR_ANDROID_CREATE_INSTANCE_EXTENSION_NAME);
    exts.push_back(XR_KHR_ANDROID_SURFACE_SWAPCHAIN_EXTENSION_NAME);
    exts.push_back(XR_KHR_COMPOSITION_LAYER_EQUIRECT2_EXTENSION_NAME);
    bool hasColorScaleExt = hasExt(XR_KHR_COMPOSITION_LAYER_COLOR_SCALE_BIAS_EXTENSION_NAME);
    if (hasColorScaleExt) exts.push_back(XR_KHR_COMPOSITION_LAYER_COLOR_SCALE_BIAS_EXTENSION_NAME);
    bool hasRefreshRateExt = hasExt(XR_FB_DISPLAY_REFRESH_RATE_EXTENSION_NAME);
    if (hasRefreshRateExt) exts.push_back(XR_FB_DISPLAY_REFRESH_RATE_EXTENSION_NAME);
    bool hasFbSurfCreateExt = hasExt(XR_FB_ANDROID_SURFACE_SWAPCHAIN_CREATE_EXTENSION_NAME);
    if (hasFbSurfCreateExt) exts.push_back(XR_FB_ANDROID_SURFACE_SWAPCHAIN_CREATE_EXTENSION_NAME);
    bool hasImgLayoutExt = hasExt(XR_FB_COMPOSITION_LAYER_IMAGE_LAYOUT_EXTENSION_NAME);
    if (hasImgLayoutExt) exts.push_back(XR_FB_COMPOSITION_LAYER_IMAGE_LAYOUT_EXTENSION_NAME);
    bool hasCylinderExt = hasExt(XR_KHR_COMPOSITION_LAYER_CYLINDER_EXTENSION_NAME);
    if (hasCylinderExt) exts.push_back(XR_KHR_COMPOSITION_LAYER_CYLINDER_EXTENSION_NAME);
    bool hasPassthroughExt = hasExt(XR_FB_PASSTHROUGH_EXTENSION_NAME);
    if (hasPassthroughExt) exts.push_back(XR_FB_PASSTHROUGH_EXTENSION_NAME);
    bool hasHandTrackingExt = hasExt(XR_EXT_HAND_TRACKING_EXTENSION_NAME);
    if (hasHandTrackingExt) exts.push_back(XR_EXT_HAND_TRACKING_EXTENSION_NAME);
    bool hasHandAimExt = hasHandTrackingExt && hasExt(XR_FB_HAND_TRACKING_AIM_EXTENSION_NAME);
    if (hasHandAimExt) exts.push_back(XR_FB_HAND_TRACKING_AIM_EXTENSION_NAME);
    bool hasLayerSettingsExt = hasExt(XR_FB_COMPOSITION_LAYER_SETTINGS_EXTENSION_NAME);
    if (hasLayerSettingsExt) exts.push_back(XR_FB_COMPOSITION_LAYER_SETTINGS_EXTENSION_NAME);

    auto androidCI = xrMake<XrInstanceCreateInfoAndroidKHR>(XR_TYPE_INSTANCE_CREATE_INFO_ANDROID_KHR);
    androidCI.applicationVM = g_vm;
    androidCI.applicationActivity = g_activity;

    auto instCI = xrMake<XrInstanceCreateInfo>(XR_TYPE_INSTANCE_CREATE_INFO);
    instCI.next = &androidCI;
    std::strncpy(instCI.applicationInfo.applicationName, "PrismVR", XR_MAX_APPLICATION_NAME_SIZE - 1);
    instCI.applicationInfo.applicationVersion = 1;
    std::strncpy(instCI.applicationInfo.engineName, "PrismInvarXR", XR_MAX_ENGINE_NAME_SIZE - 1);
    instCI.applicationInfo.engineVersion = 1;
    instCI.applicationInfo.apiVersion = XR_CURRENT_API_VERSION;
    instCI.enabledExtensionCount = (uint32_t)exts.size();
    instCI.enabledExtensionNames = exts.data();

    XrInstance instance = XR_NULL_HANDLE;
    if (XR_FAILED(xrCreateInstance(&instCI, &instance))) {
        LOGE("xrCreateInstance failed");
        g_vm->DetachCurrentThread();
        return;
    }

    auto sysInfo = xrMake<XrSystemGetInfo>(XR_TYPE_SYSTEM_GET_INFO);
    sysInfo.formFactor = XR_FORM_FACTOR_HEAD_MOUNTED_DISPLAY;
    XrSystemId systemId = XR_NULL_SYSTEM_ID;
    if (XR_FAILED(xrGetSystem(instance, &sysInfo, &systemId))) {
        LOGE("xrGetSystem failed");
        xrDestroyInstance(instance);
        g_vm->DetachCurrentThread();
        return;
    }

    auto sysPtProps = xrMake<XrSystemPassthroughProperties2FB>(XR_TYPE_SYSTEM_PASSTHROUGH_PROPERTIES2_FB);
    auto sysHandProps = xrMake<XrSystemHandTrackingPropertiesEXT>(XR_TYPE_SYSTEM_HAND_TRACKING_PROPERTIES_EXT);
    auto sysProps = xrMake<XrSystemProperties>(XR_TYPE_SYSTEM_PROPERTIES);
    void* propsNext = nullptr;
    if (hasHandTrackingExt) {
        sysHandProps.next = propsNext;
        propsNext = &sysHandProps;
    }
    if (hasPassthroughExt) {
        sysPtProps.next = propsNext;
        propsNext = &sysPtProps;
    }
    sysProps.next = propsNext;
    bool supportsPassthrough = false;
    bool supportsHandTracking = false;
    if (XR_SUCCEEDED(xrGetSystemProperties(instance, systemId, &sysProps))) {
        supportsPassthrough = hasPassthroughExt && ((sysPtProps.capabilities & XR_PASSTHROUGH_CAPABILITY_BIT_FB) != 0);
        supportsHandTracking = hasHandTrackingExt && (sysHandProps.supportsHandTracking == XR_TRUE);
        LOGI("OpenXR system=%s maxLayerCount=%u pt=%d hand=%d handAim=%d layerSettings=%d",
             sysProps.systemName, sysProps.graphicsProperties.maxLayerCount,
             supportsPassthrough ? 1 : 0, supportsHandTracking ? 1 : 0,
             hasHandAimExt ? 1 : 0, hasLayerSettingsExt ? 1 : 0);
    }

    PFN_xrGetOpenGLESGraphicsRequirementsKHR pfnGetGLReqs = nullptr;
    xrGetInstanceProcAddr(instance, "xrGetOpenGLESGraphicsRequirementsKHR", (PFN_xrVoidFunction*)&pfnGetGLReqs);
    auto glReqs = xrMake<XrGraphicsRequirementsOpenGLESKHR>(XR_TYPE_GRAPHICS_REQUIREMENTS_OPENGL_ES_KHR);
    if (pfnGetGLReqs) pfnGetGLReqs(instance, systemId, &glReqs);

    auto glBind = xrMake<XrGraphicsBindingOpenGLESAndroidKHR>(XR_TYPE_GRAPHICS_BINDING_OPENGL_ES_ANDROID_KHR);
    glBind.display = eglDisplay;
    glBind.config = eglConfig;
    glBind.context = eglContext;

    auto sessCI = xrMake<XrSessionCreateInfo>(XR_TYPE_SESSION_CREATE_INFO);
    sessCI.next = &glBind;
    sessCI.systemId = systemId;
    XrSession session = XR_NULL_HANDLE;
    if (XR_FAILED(xrCreateSession(instance, &sessCI, &session))) {
        LOGE("xrCreateSession failed");
        xrDestroyInstance(instance);
        g_vm->DetachCurrentThread();
        return;
    }

    std::vector<float> supportedRates;
    PFN_xrEnumerateDisplayRefreshRatesFB pfnEnumRates = nullptr;
    PFN_xrRequestDisplayRefreshRateFB pfnReqRate = nullptr;
    if (hasRefreshRateExt) {
        xrGetInstanceProcAddr(instance, "xrEnumerateDisplayRefreshRatesFB", (PFN_xrVoidFunction*)&pfnEnumRates);
        xrGetInstanceProcAddr(instance, "xrRequestDisplayRefreshRateFB", (PFN_xrVoidFunction*)&pfnReqRate);
        if (pfnEnumRates) {
            uint32_t rc = 0;
            if (XR_SUCCEEDED(pfnEnumRates(session, 0, &rc, nullptr)) && rc > 0) {
                supportedRates.resize(rc);
                pfnEnumRates(session, rc, &rc, supportedRates.data());
            }
        }
    }

    auto localCI = xrMake<XrReferenceSpaceCreateInfo>(XR_TYPE_REFERENCE_SPACE_CREATE_INFO);
    localCI.referenceSpaceType = XR_REFERENCE_SPACE_TYPE_LOCAL;
    localCI.poseInReferenceSpace = {{0, 0, 0, 1}, {0, 0, 0}};
    XrSpace localSpace = XR_NULL_HANDLE;
    xrCreateReferenceSpace(session, &localCI, &localSpace);

    auto viewCI = xrMake<XrReferenceSpaceCreateInfo>(XR_TYPE_REFERENCE_SPACE_CREATE_INFO);
    viewCI.referenceSpaceType = XR_REFERENCE_SPACE_TYPE_VIEW;
    viewCI.poseInReferenceSpace = {{0, 0, 0, 1}, {0, 0, 0}};
    XrSpace viewSpace = XR_NULL_HANDLE;
    xrCreateReferenceSpace(session, &viewCI, &viewSpace);

    PFN_xrCreateSwapchainAndroidSurfaceKHR pfnCreateAndroidSurface = nullptr;
    xrGetInstanceProcAddr(instance, "xrCreateSwapchainAndroidSurfaceKHR", (PFN_xrVoidFunction*)&pfnCreateAndroidSurface);

    XrSwapchain videoSwapchain = XR_NULL_HANDLE;
    jobject videoSurfaceObj = nullptr;
    if (pfnCreateAndroidSurface) {
        auto fbSurfCI = xrMake<XrAndroidSurfaceSwapchainCreateInfoFB>(XR_TYPE_ANDROID_SURFACE_SWAPCHAIN_CREATE_INFO_FB);
        fbSurfCI.createFlags = XR_ANDROID_SURFACE_SWAPCHAIN_SYNCHRONOUS_BIT_FB | XR_ANDROID_SURFACE_SWAPCHAIN_USE_TIMESTAMPS_BIT_FB;
        auto vidCI = xrMake<XrSwapchainCreateInfo>(XR_TYPE_SWAPCHAIN_CREATE_INFO);
        if (hasFbSurfCreateExt) vidCI.next = &fbSurfCI;
        vidCI.usageFlags = XR_SWAPCHAIN_USAGE_SAMPLED_BIT | XR_SWAPCHAIN_USAGE_COLOR_ATTACHMENT_BIT;
        vidCI.format = 0;
        vidCI.sampleCount = 0;
        vidCI.width = 4096;
        vidCI.height = 2048;
        vidCI.faceCount = 0;
        vidCI.arraySize = 0;
        vidCI.mipCount = 0;
        XrResult sres = pfnCreateAndroidSurface(session, &vidCI, &videoSwapchain, &videoSurfaceObj);
        if (XR_FAILED(sres)) {
            LOGI("xrCreateSwapchainAndroidSurfaceKHR first attempt res=%d, retrying without FB flags", (int)sres);
            vidCI.next = nullptr;
            vidCI.usageFlags = XR_SWAPCHAIN_USAGE_SAMPLED_BIT;
            sres = pfnCreateAndroidSurface(session, &vidCI, &videoSwapchain, &videoSurfaceObj);
        }
        LOGI("xrCreateSwapchainAndroidSurfaceKHR res=%d sc=%llu surf=%p hasFbSurf=%d hasImgLayout=%d hasCyl=%d",
             (int)sres, (unsigned long long)videoSwapchain, (void*)videoSurfaceObj,
             hasFbSurfCreateExt ? 1 : 0, hasImgLayoutExt ? 1 : 0, hasCylinderExt ? 1 : 0);
        if (XR_SUCCEEDED(sres) && videoSurfaceObj) {
            env->CallVoidMethod(g_activity, g_mSurfaceCreated, videoSurfaceObj);
        }
    } else {
        LOGE("pfnCreateAndroidSurface is null");
    }

    auto createGlSwapchain = [&](int w, int h, XrSwapchain& sc, std::vector<GLuint>& fbos) {
        auto ci = xrMake<XrSwapchainCreateInfo>(XR_TYPE_SWAPCHAIN_CREATE_INFO);
        ci.usageFlags = XR_SWAPCHAIN_USAGE_SAMPLED_BIT | XR_SWAPCHAIN_USAGE_COLOR_ATTACHMENT_BIT;
        ci.format = GL_RGBA8;
        ci.sampleCount = 1;
        ci.width = w;
        ci.height = h;
        ci.faceCount = 1;
        ci.arraySize = 1;
        ci.mipCount = 1;
        if (XR_FAILED(xrCreateSwapchain(session, &ci, &sc))) return false;
        uint32_t count = 0;
        xrEnumerateSwapchainImages(sc, 0, &count, nullptr);
        std::vector<XrSwapchainImageOpenGLESKHR> imgs(count, xrMake<XrSwapchainImageOpenGLESKHR>(XR_TYPE_SWAPCHAIN_IMAGE_OPENGL_ES_KHR));
        xrEnumerateSwapchainImages(sc, count, &count, (XrSwapchainImageBaseHeader*)imgs.data());
        fbos.resize(count, 0);
        glGenFramebuffers(count, fbos.data());
        for (uint32_t i = 0; i < count; i++) {
            glBindFramebuffer(GL_FRAMEBUFFER, fbos[i]);
            glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, imgs[i].image, 0);
        }
        glBindFramebuffer(GL_FRAMEBUFFER, 0);
        return true;
    };

    XrSwapchain uiSwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> uiFbos;
    createGlSwapchain(kUiPxW, kUiPxH, uiSwapchain, uiFbos);

    XrSwapchain dotSwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> dotFbos;
    if (createGlSwapchain(kDotPx, kDotPx, dotSwapchain, dotFbos)) {
        uint32_t idx = 0;
        auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
        if (XR_SUCCEEDED(xrAcquireSwapchainImage(dotSwapchain, &acq, &idx))) {
            auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
            wi.timeout = XR_INFINITE_DURATION;
            xrWaitSwapchainImage(dotSwapchain, &wi);
            renderDotTexture(dotFbos[idx]);
            auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
            xrReleaseSwapchainImage(dotSwapchain, &rel);
        }
    }

    XrSwapchain raySwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> rayFbos;
    if (createGlSwapchain(kRayPxW, kRayPxH, raySwapchain, rayFbos)) {
        uint32_t idx = 0;
        auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
        if (XR_SUCCEEDED(xrAcquireSwapchainImage(raySwapchain, &acq, &idx))) {
            auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
            wi.timeout = XR_INFINITE_DURATION;
            xrWaitSwapchainImage(raySwapchain, &wi);
            renderRayTexture(rayFbos[idx]);
            auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
            xrReleaseSwapchainImage(raySwapchain, &rel);
        }
    }

    XrSwapchain subSwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> subFbos;
    createGlSwapchain(kSubPxW, kSubPxH, subSwapchain, subFbos);
    bool subHasVisibleFrame = false;

    XrSwapchain vignetteSwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> vignetteFbos;
    if (createGlSwapchain(kVignettePx, kVignettePx, vignetteSwapchain, vignetteFbos)) {
        uint32_t idx = 0;
        auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
        if (XR_SUCCEEDED(xrAcquireSwapchainImage(vignetteSwapchain, &acq, &idx))) {
            auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
            wi.timeout = XR_INFINITE_DURATION;
            xrWaitSwapchainImage(vignetteSwapchain, &wi);
            renderVignetteTexture(vignetteFbos[idx]);
            auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
            xrReleaseSwapchainImage(vignetteSwapchain, &rel);
        }
    }

    XrSwapchain glowSwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> glowFbos;
    if (createGlSwapchain(kGlowPx, kGlowPx, glowSwapchain, glowFbos)) {
        uint32_t idx = 0;
        auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
        if (XR_SUCCEEDED(xrAcquireSwapchainImage(glowSwapchain, &acq, &idx))) {
            auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
            wi.timeout = XR_INFINITE_DURATION;
            xrWaitSwapchainImage(glowSwapchain, &wi);
            renderGlowTexture(glowFbos[idx]);
            auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
            xrReleaseSwapchainImage(glowSwapchain, &rel);
        }
    }

    PFN_xrCreatePassthroughFB pfnCreatePt = nullptr;
    PFN_xrDestroyPassthroughFB pfnDestroyPt = nullptr;
    PFN_xrCreatePassthroughLayerFB pfnCreatePtLayer = nullptr;
    PFN_xrDestroyPassthroughLayerFB pfnDestroyPtLayer = nullptr;
    PFN_xrPassthroughLayerSetStyleFB pfnSetPtStyle = nullptr;
    XrPassthroughFB ptHandle = XR_NULL_HANDLE;
    XrPassthroughLayerFB ptLayer = XR_NULL_HANDLE;
    float ptOpacity = 0.0f;
    float lastAppliedPtOpacity = -1.0f;
    if (supportsPassthrough) {
        xrGetInstanceProcAddr(instance, "xrCreatePassthroughFB", (PFN_xrVoidFunction*)&pfnCreatePt);
        xrGetInstanceProcAddr(instance, "xrDestroyPassthroughFB", (PFN_xrVoidFunction*)&pfnDestroyPt);
        xrGetInstanceProcAddr(instance, "xrCreatePassthroughLayerFB", (PFN_xrVoidFunction*)&pfnCreatePtLayer);
        xrGetInstanceProcAddr(instance, "xrDestroyPassthroughLayerFB", (PFN_xrVoidFunction*)&pfnDestroyPtLayer);
        xrGetInstanceProcAddr(instance, "xrPassthroughLayerSetStyleFB", (PFN_xrVoidFunction*)&pfnSetPtStyle);
        if (pfnCreatePt && pfnCreatePtLayer) {
            auto ptCI = xrMake<XrPassthroughCreateInfoFB>(XR_TYPE_PASSTHROUGH_CREATE_INFO_FB);
            ptCI.flags = XR_PASSTHROUGH_IS_RUNNING_AT_CREATION_BIT_FB;
            if (XR_SUCCEEDED(pfnCreatePt(session, &ptCI, &ptHandle))) {
                auto ptLCI = xrMake<XrPassthroughLayerCreateInfoFB>(XR_TYPE_PASSTHROUGH_LAYER_CREATE_INFO_FB);
                ptLCI.passthrough = ptHandle;
                ptLCI.flags = XR_PASSTHROUGH_IS_RUNNING_AT_CREATION_BIT_FB;
                ptLCI.purpose = XR_PASSTHROUGH_LAYER_PURPOSE_RECONSTRUCTION_FB;
                if (XR_FAILED(pfnCreatePtLayer(session, &ptLCI, &ptLayer))) {
                    ptLayer = XR_NULL_HANDLE;
                }
            }
        }
        LOGI("passthrough ready=%d", ptLayer != XR_NULL_HANDLE ? 1 : 0);
    }

    PFN_xrCreateHandTrackerEXT pfnCreateHandTracker = nullptr;
    PFN_xrDestroyHandTrackerEXT pfnDestroyHandTracker = nullptr;
    PFN_xrLocateHandJointsEXT pfnLocateHandJoints = nullptr;
    XrHandTrackerEXT handTrackers[2] = {XR_NULL_HANDLE, XR_NULL_HANDLE};
    bool prevHandIndexPinch[2] = {false, false};
    bool prevHandMiddlePinch[2] = {false, false};
    bool prevAnyBareHand = false;
    if (supportsHandTracking) {
        xrGetInstanceProcAddr(instance, "xrCreateHandTrackerEXT", (PFN_xrVoidFunction*)&pfnCreateHandTracker);
        xrGetInstanceProcAddr(instance, "xrDestroyHandTrackerEXT", (PFN_xrVoidFunction*)&pfnDestroyHandTracker);
        xrGetInstanceProcAddr(instance, "xrLocateHandJointsEXT", (PFN_xrVoidFunction*)&pfnLocateHandJoints);
        if (pfnCreateHandTracker && pfnLocateHandJoints) {
            for (int h = 0; h < 2; h++) {
                auto hci = xrMake<XrHandTrackerCreateInfoEXT>(XR_TYPE_HAND_TRACKER_CREATE_INFO_EXT);
                hci.hand = (h == 0) ? XR_HAND_LEFT_EXT : XR_HAND_RIGHT_EXT;
                hci.handJointSet = XR_HAND_JOINT_SET_DEFAULT_EXT;
                if (XR_FAILED(pfnCreateHandTracker(session, &hci, &handTrackers[h]))) {
                    handTrackers[h] = XR_NULL_HANDLE;
                }
            }
        }
        LOGI("hand trackers ready L=%d R=%d", handTrackers[0] != XR_NULL_HANDLE ? 1 : 0, handTrackers[1] != XR_NULL_HANDLE ? 1 : 0);
    }

    prism_invar_init(env, g_activity);

    prism::Fsr1Pipeline fsr;
    XrSwapchain srSwapchain = XR_NULL_HANDLE;
    std::vector<GLuint> srFbos;
    int srOutW = 0;
    int srOutH = 0;
    bool srHasFrame = false;
    jfloatArray srMatArr = env->NewFloatArray(16);
    if (fsr.init() && g_mSrOesReady) {
        env->CallVoidMethod(g_activity, g_mSrOesReady, (jint)fsr.oesTex);
    }
    auto destroySrSwapchain = [&]() {
        if (!srFbos.empty()) {
            glDeleteFramebuffers((GLsizei)srFbos.size(), srFbos.data());
            srFbos.clear();
        }
        if (srSwapchain != XR_NULL_HANDLE) {
            xrDestroySwapchain(srSwapchain);
            srSwapchain = XR_NULL_HANDLE;
        }
        fsr.releaseIntermediate();
        srOutW = 0;
        srOutH = 0;
        srHasFrame = false;
    };

    auto setCI = xrMake<XrActionSetCreateInfo>(XR_TYPE_ACTION_SET_CREATE_INFO);
    std::strcpy(setCI.actionSetName, "prism_input");
    std::strcpy(setCI.localizedActionSetName, "PrismVR Input");
    XrActionSet actionSet = XR_NULL_HANDLE;
    xrCreateActionSet(instance, &setCI, &actionSet);

    XrPath handPaths[2];
    xrStringToPath(instance, "/user/hand/left", &handPaths[0]);
    xrStringToPath(instance, "/user/hand/right", &handPaths[1]);

    auto makeAction = [&](const char* name, XrActionType type, bool bothHands) {
        auto aci = xrMake<XrActionCreateInfo>(XR_TYPE_ACTION_CREATE_INFO);
        std::strcpy(aci.actionName, name);
        std::strcpy(aci.localizedActionName, name);
        aci.actionType = type;
        if (bothHands) {
            aci.countSubactionPaths = 2;
            aci.subactionPaths = handPaths;
        }
        XrAction a = XR_NULL_HANDLE;
        xrCreateAction(actionSet, &aci, &a);
        return a;
    };

    XrAction actTrigger = makeAction("trigger", XR_ACTION_TYPE_FLOAT_INPUT, true);
    XrAction actGrip = makeAction("grip", XR_ACTION_TYPE_FLOAT_INPUT, true);
    XrAction actPrimary = makeAction("primary", XR_ACTION_TYPE_BOOLEAN_INPUT, true);
    XrAction actSecondary = makeAction("secondary", XR_ACTION_TYPE_BOOLEAN_INPUT, true);
    XrAction actMenu = makeAction("menu", XR_ACTION_TYPE_BOOLEAN_INPUT, false);
    XrAction actStick = makeAction("stick", XR_ACTION_TYPE_VECTOR2F_INPUT, true);
    XrAction actStickClick = makeAction("stick_click", XR_ACTION_TYPE_BOOLEAN_INPUT, true);
    XrAction actAim = makeAction("aim", XR_ACTION_TYPE_POSE_INPUT, true);
    XrAction actHaptic = makeAction("haptic", XR_ACTION_TYPE_VIBRATION_OUTPUT, true);

    auto pathOf = [&](const char* s) {
        XrPath p = XR_NULL_PATH;
        xrStringToPath(instance, s, &p);
        return p;
    };

    std::vector<XrActionSuggestedBinding> bindings = {
        {actTrigger, pathOf("/user/hand/left/input/trigger/value")},
        {actTrigger, pathOf("/user/hand/right/input/trigger/value")},
        {actGrip, pathOf("/user/hand/left/input/squeeze/value")},
        {actGrip, pathOf("/user/hand/right/input/squeeze/value")},
        {actPrimary, pathOf("/user/hand/left/input/x/click")},
        {actPrimary, pathOf("/user/hand/right/input/a/click")},
        {actSecondary, pathOf("/user/hand/left/input/y/click")},
        {actSecondary, pathOf("/user/hand/right/input/b/click")},
        {actMenu, pathOf("/user/hand/left/input/menu/click")},
        {actStick, pathOf("/user/hand/left/input/thumbstick")},
        {actStick, pathOf("/user/hand/right/input/thumbstick")},
        {actStickClick, pathOf("/user/hand/left/input/thumbstick/click")},
        {actStickClick, pathOf("/user/hand/right/input/thumbstick/click")},
        {actAim, pathOf("/user/hand/left/input/aim/pose")},
        {actAim, pathOf("/user/hand/right/input/aim/pose")},
        {actHaptic, pathOf("/user/hand/left/output/haptic")},
        {actHaptic, pathOf("/user/hand/right/output/haptic")},
    };

    auto sug = xrMake<XrInteractionProfileSuggestedBinding>(XR_TYPE_INTERACTION_PROFILE_SUGGESTED_BINDING);
    sug.interactionProfile = pathOf("/interaction_profiles/oculus/touch_controller");
    sug.countSuggestedBindings = (uint32_t)bindings.size();
    sug.suggestedBindings = bindings.data();
    xrSuggestInteractionProfileBindings(instance, &sug);

    auto attachInfo = xrMake<XrSessionActionSetsAttachInfo>(XR_TYPE_SESSION_ACTION_SETS_ATTACH_INFO);
    attachInfo.countActionSets = 1;
    attachInfo.actionSets = &actionSet;
    xrAttachSessionActionSets(session, &attachInfo);

    XrSpace aimSpaces[2] = {XR_NULL_HANDLE, XR_NULL_HANDLE};
    for (int h = 0; h < 2; h++) {
        auto asci = xrMake<XrActionSpaceCreateInfo>(XR_TYPE_ACTION_SPACE_CREATE_INFO);
        asci.action = actAim;
        asci.subactionPath = handPaths[h];
        asci.poseInActionSpace = {{0, 0, 0, 1}, {0, 0, 0}};
        xrCreateActionSpace(session, &asci, &aimSpaces[h]);
    }

    XrSessionState sessState = XR_SESSION_STATE_UNKNOWN;
    bool sessionRunning = false;
    bool uiHasFrame = false;

    prism::ControllerMachine ctrl;
    bool anchorInitialized = false;
    Vec3 baseAnchor{0.0f, 0.0f, 0.0f};
    Vec3 hudAnchor{0.0f, 0.0f, 0.0f};
    float baseYaw = 0.0f;
    float subYaw = 0.0f;
    float liveSubDist = 1.0f;
    bool prevInPlayerForSub = false;
    bool prevSrActiveForUi = false;
    float libYaw = 0.0f;
    float libPitchDeg = 0.0f;
    float libDist = 1.60f;
    float hudYaw = 0.0f;
    float hudPitchDeg = -20.0f;
    float hudDist = 1.10f;
    double uiExitGraceUntilSec = 0.0;
    int uiBurstFrames = 0;
    double uiBurstStartSec = 0.0;
    bool prevPointerActive = false;
    bool prevPointerDown = false;
    float lastPtrX = -9999.0f;
    float lastPtrY = -9999.0f;
    bool prevGrabActive = false;
    float grabStartYaw = 0.0f;
    float grabStartPitch = 0.0f;
    float grabHandStartYaw = 0.0f;
    float grabHandStartPitch = 0.0f;

    float currentHz = 90.0f;
    float lastNotifiedPitch = 0.0f;
    float lastNotifiedDist = 2.4f;
    double prevFrameSec = monotonicSec();
    double overrunWindowStart = prevFrameSec;
    int overrunCount = 0;
    bool prevInPlayerForHz = false;

    int lastSimSeq = 0;
    double simUntilSec = 0.0;
    int activeSimKind = 0;
    int activeSimHand = 1;
    float activeSimX = 0.0f;
    float activeSimY = 0.0f;

    while (g_running.load()) {
        auto ev = xrMake<XrEventDataBuffer>(XR_TYPE_EVENT_DATA_BUFFER);
        while (xrPollEvent(instance, &ev) == XR_SUCCESS) {
            if (ev.type == XR_TYPE_EVENT_DATA_SESSION_STATE_CHANGED) {
                auto* sc = (XrEventDataSessionStateChanged*)&ev;
                sessState = sc->state;
                if (sessState == XR_SESSION_STATE_READY) {
                    auto bi = xrMake<XrSessionBeginInfo>(XR_TYPE_SESSION_BEGIN_INFO);
                    bi.primaryViewConfigurationType = XR_VIEW_CONFIGURATION_TYPE_PRIMARY_STEREO;
                    if (XR_SUCCEEDED(xrBeginSession(session, &bi))) {
                        sessionRunning = true;
                        prevFrameSec = monotonicSec();
                        overrunWindowStart = prevFrameSec;
                        overrunCount = 0;
                        std::lock_guard<std::mutex> lk(g_sharedMu);
                        g_shared.hzDirty = true;
                    }
                } else if (sessState == XR_SESSION_STATE_STOPPING) {
                    xrEndSession(session);
                    sessionRunning = false;
                } else if (sessState == XR_SESSION_STATE_EXITING || sessState == XR_SESSION_STATE_LOSS_PENDING) {
                    g_running.store(false);
                }
            }
            ev = xrMake<XrEventDataBuffer>(XR_TYPE_EVENT_DATA_BUFFER);
        }

        if (!sessionRunning) {
            if (prism_invar_shot_pending()) {
                SharedData snap;
                {
                    std::lock_guard<std::mutex> lk(g_sharedMu);
                    snap = g_shared;
                }
                double vals[PRISM_SCALAR_COUNT] = {
                    snap.serverOnline ? 1.0 : 0.0,
                    snap.inPlayer ? 1.0 : 0.0,
                    snap.playing ? 1.0 : 0.0,
                    snap.posSec, snap.durSec,
                    (double)snap.proj, (double)snap.stereo,
                    (double)snap.distance, (double)snap.pitchDeg,
                    snap.swapEyes ? 1.0 : 0.0, (double)std::lround(currentHz),
                    1.0, snap.showRestartHint ? 1.0 : 0.0, 0.0, 0.0, 0.0,
                    snap.forceMono ? 1.0 : 0.0, (double)snap.viewMode, (double)snap.pcConnState, (double)snap.hzMode,
                    (double)snap.langMode, snap.isEn ? 1.0 : 0.0,
                    snap.subEnabled ? 1.0 : 0.0, (double)snap.subTrackIdx,
                    (double)snap.subDist, (double)snap.subHeightDeg,
                    (double)snap.subScale, (double)snap.subOffsetSec,
                    (double)snap.subJobProgress, snap.subAiReady ? 1.0 : 0.0,
                    (double)snap.subStyle, (double)snap.subFollow,
                    (double)snap.envMode, (double)snap.immersion,
                    snap.cinemaCurved ? 1.0 : 0.0, (double)snap.seatPreset,
                    snap.softEdge ? 1.0 : 0.0, 0.0,
                    (double)snap.superResMode, snap.srGpuActive ? 1.0 : 0.0,
                    (double)snap.subFocusMode,
                };
                prism_invar_set_snapshot_scalars(vals);
                prism_invar_commit_snapshot();
                GLuint tTex = 0, tFbo = 0;
                glGenTextures(1, &tTex);
                glBindTexture(GL_TEXTURE_2D, tTex);
                glTexStorage2D(GL_TEXTURE_2D, 1, GL_RGBA8, kUiPxW, kUiPxH);
                glGenFramebuffers(1, &tFbo);
                glBindFramebuffer(GL_FRAMEBUFFER, tFbo);
                glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, tTex, 0);
                prism_invar_render_into(env, tFbo, kUiPxW, kUiPxH, kUiScale, monotonicSec() * 1000.0);
                glBindFramebuffer(GL_FRAMEBUFFER, 0);
                glDeleteFramebuffers(1, &tFbo);
                glDeleteTextures(1, &tTex);
            }
            usleep(16000);
            continue;
        }

        auto waitInfo = xrMake<XrFrameWaitInfo>(XR_TYPE_FRAME_WAIT_INFO);
        auto frameState = xrMake<XrFrameState>(XR_TYPE_FRAME_STATE);
        if (XR_FAILED(xrWaitFrame(session, &waitInfo, &frameState))) continue;

        double nowSec = monotonicSec();
        double dtSec = std::clamp(nowSec - prevFrameSec, 0.001, 0.1);
        prevFrameSec = nowSec;

        auto beginInfo = xrMake<XrFrameBeginInfo>(XR_TYPE_FRAME_BEGIN_INFO);
        xrBeginFrame(session, &beginInfo);

        SharedData snap;
        {
            std::lock_guard<std::mutex> lk(g_sharedMu);
            snap = g_shared;
            if (g_shared.pendingPopoverChange) {
                ctrl.setPopoverOpen(g_shared.pendingPopoverVal, nowSec);
                g_shared.pendingPopoverChange = false;
            }
            if (g_shared.pendingHideHud) {
                ctrl.hideHud(nowSec, false);
                g_shared.pendingHideHud = false;
            }
            if (g_shared.pendingRecenter) {
                g_shared.pendingRecenter = false;
                snap.pendingRecenter = true;
            }
            if (g_shared.inPlayer != prevInPlayerForHz) {
                prevInPlayerForHz = g_shared.inPlayer;
                g_shared.hzDirty = true;
                snap.hzDirty = true;
            }
            g_shared.hzDirty = false;
            g_shared.scalarDirty = false;
        }

        if (snap.hzDirty && pfnReqRate && !supportedRates.empty()) {
            float want = pickTargetRefreshRate(supportedRates, snap.inPlayer, snap.hzMode, snap.videoFps);
            if (std::fabs(want - currentHz) > 0.5f) {
                if (XR_SUCCEEDED(pfnReqRate(session, want))) {
                    currentHz = want;
                    env->CallVoidMethod(g_activity, g_mActualHz, (jint)std::lround(currentHz));
                }
            }
        }

        if (snap.inPlayer && snap.playing) {
            double expectedPeriod = 1.0 / std::max(60.0f, currentHz);
            if (dtSec > expectedPeriod * 1.5) {
                if (nowSec - overrunWindowStart > 1.0) {
                    overrunWindowStart = nowSec;
                    overrunCount = 0;
                }
                overrunCount++;
                if (overrunCount >= 3) {
                    env->CallVoidMethod(g_activity, g_mCompOverrun, (jint)overrunCount);
                    overrunCount = 0;
                    overrunWindowStart = nowSec;
                }
            }
        }

        auto headLoc = xrMake<XrSpaceLocation>(XR_TYPE_SPACE_LOCATION);
        xrLocateSpace(viewSpace, localSpace, frameState.predictedDisplayTime, &headLoc);
        bool headOrientOk = (headLoc.locationFlags & XR_SPACE_LOCATION_ORIENTATION_VALID_BIT) != 0;
        bool headPosOk = (headLoc.locationFlags & XR_SPACE_LOCATION_POSITION_VALID_BIT) != 0;
        float headYaw = headOrientOk ? yawFromQuat(headLoc.pose.orientation) : baseYaw;
        float headPitchDeg = headOrientOk ? pitchDegFromQuat(headLoc.pose.orientation) : 0.0f;
        Vec3 headPos = headPosOk
                ? Vec3{headLoc.pose.position.x, headLoc.pose.position.y, headLoc.pose.position.z}
                : baseAnchor;

        if (!anchorInitialized && headOrientOk) {
            anchorInitialized = true;
            baseYaw = headYaw;
            subYaw = headYaw;
            libYaw = headYaw;
            libPitchDeg = std::clamp(headPitchDeg, -35.0f, 65.0f);
            hudYaw = headYaw;
            hudPitchDeg = std::clamp(headPitchDeg - 14.0f, -55.0f, 65.0f);
            baseAnchor = headPos;
            hudAnchor = headPos;
        }

        if (snap.pendingRecenter) {
            baseYaw = headYaw;
            subYaw = headYaw;
            libYaw = headYaw;
            libPitchDeg = std::clamp(headPitchDeg, -35.0f, 65.0f);
            libDist = 1.60f;
            hudYaw = headYaw;
            baseAnchor = headPos;
            hudAnchor = headPos;
            hudPitchDeg = std::clamp(headPitchDeg - 14.0f, -55.0f, 65.0f);
            hudDist = 1.10f;
        }

        const bool isLib = !snap.inPlayer;
        const float panelW = isLib ? 1.20f : 0.85f;
        const float panelH = isLib ? 0.75f : 0.53f;
        const float panelYaw = isLib ? libYaw : hudYaw;
        const float panelPitchRad = (isLib ? libPitchDeg : hudPitchDeg) * kPi / 180.0f;
        const float panelDist = isLib ? libDist : hudDist;
        const Vec3 panelAnchor = isLib ? baseAnchor : hudAnchor;

        XrQuaternionf qPanelYaw = qFromAxisAngle({0, 1, 0}, panelYaw);
        XrQuaternionf qPanelPitch = qFromAxisAngle({1, 0, 0}, panelPitchRad);
        XrQuaternionf qPanelOrient = qMul(qPanelYaw, qPanelPitch);
        Vec3 panelDir = qRotate(qPanelOrient, {0, 0, -1});
        XrPosef panelPose;
        panelPose.orientation = qPanelOrient;
        panelPose.position = {
            panelAnchor.x + panelDir.x * panelDist,
            panelAnchor.y + panelDir.y * panelDist,
            panelAnchor.z + panelDir.z * panelDist
        };

        XrActiveActionSet activeSet{actionSet, XR_NULL_PATH};
        auto syncInfo = xrMake<XrActionsSyncInfo>(XR_TYPE_ACTIONS_SYNC_INFO);
        syncInfo.countActiveActionSets = 1;
        syncInfo.activeActionSets = &activeSet;
        xrSyncActions(session, &syncInfo);

        prism::StepInput stepIn;
        stepIn.nowSec = nowSec;
        stepIn.dtSec = dtSec;
        stepIn.inPlayer = snap.inPlayer;
        stepIn.playing = snap.playing;
        stepIn.posSec = snap.posSec;
        stepIn.durSec = snap.durSec;
        stepIn.stutterAlertActive = snap.stutterAlert;

        Vec3 hitWorldPerHand[2] = {{0, 0, 0}, {0, 0, 0}};
        Vec3 aimOrigPerHand[2] = {{0, 0, 0}, {0, 0, 0}};
        Vec3 aimDirPerHand[2] = {{0, 0, -1}, {0, 0, -1}};
        bool aimPoseValid[2] = {false, false};
        bool handIsBare[2] = {false, false};
        for (int h = 0; h < 2; h++) {
            auto gi = xrMake<XrActionStateGetInfo>(XR_TYPE_ACTION_STATE_GET_INFO);
            gi.subactionPath = handPaths[h];

            auto trig = xrMake<XrActionStateFloat>(XR_TYPE_ACTION_STATE_FLOAT);
            gi.action = actTrigger;
            xrGetActionStateFloat(session, &gi, &trig);

            auto grip = xrMake<XrActionStateFloat>(XR_TYPE_ACTION_STATE_FLOAT);
            gi.action = actGrip;
            xrGetActionStateFloat(session, &gi, &grip);

            auto pri = xrMake<XrActionStateBoolean>(XR_TYPE_ACTION_STATE_BOOLEAN);
            gi.action = actPrimary;
            xrGetActionStateBoolean(session, &gi, &pri);

            auto sec = xrMake<XrActionStateBoolean>(XR_TYPE_ACTION_STATE_BOOLEAN);
            gi.action = actSecondary;
            xrGetActionStateBoolean(session, &gi, &sec);

            auto stick = xrMake<XrActionStateVector2f>(XR_TYPE_ACTION_STATE_VECTOR2F);
            gi.action = actStick;
            xrGetActionStateVector2f(session, &gi, &stick);

            auto stickClk = xrMake<XrActionStateBoolean>(XR_TYPE_ACTION_STATE_BOOLEAN);
            gi.action = actStickClick;
            xrGetActionStateBoolean(session, &gi, &stickClk);

            bool menuPressed = false;
            if (h == 0) {
                auto mgi = xrMake<XrActionStateGetInfo>(XR_TYPE_ACTION_STATE_GET_INFO);
                mgi.action = actMenu;
                auto mb = xrMake<XrActionStateBoolean>(XR_TYPE_ACTION_STATE_BOOLEAN);
                xrGetActionStateBoolean(session, &mgi, &mb);
                menuPressed = mb.isActive && mb.currentState;
            }

            auto aimLoc = xrMake<XrSpaceLocation>(XR_TYPE_SPACE_LOCATION);
            xrLocateSpace(aimSpaces[h], localSpace, frameState.predictedDisplayTime, &aimLoc);
            bool poseValid = (aimLoc.locationFlags & XR_SPACE_LOCATION_POSITION_VALID_BIT) &&
                             (aimLoc.locationFlags & XR_SPACE_LOCATION_ORIENTATION_VALID_BIT);

            auto& hi = stepIn.hands[h];
            hi.active = poseValid || trig.isActive || pri.isActive;
            hi.trigger = trig.isActive && trig.currentState > 0.65f;
            hi.grip = grip.isActive && grip.currentState > 0.65f;
            hi.primaryBtn = pri.isActive && pri.currentState;
            hi.secondaryBtn = sec.isActive && sec.currentState;
            hi.menuBtn = menuPressed;
            hi.stickClick = stickClk.isActive && stickClk.currentState;
            hi.stickX = stick.isActive ? stick.currentState.x : 0.0f;
            hi.stickY = stick.isActive ? stick.currentState.y : 0.0f;

            if (poseValid) {
                prevHandIndexPinch[h] = false;
                prevHandMiddlePinch[h] = false;
                Vec3 orig{aimLoc.pose.position.x, aimLoc.pose.position.y, aimLoc.pose.position.z};
                Vec3 dir = qRotate(aimLoc.pose.orientation, {0, 0, -1});
                aimOrigPerHand[h] = orig;
                aimDirPerHand[h] = dir;
                aimPoseValid[h] = true;
                hi.hitUi = intersectRayQuad(orig, dir, panelPose, panelW, panelH, hi.uiX, hi.uiY, hitWorldPerHand[h]);
            } else if (handTrackers[h] != XR_NULL_HANDLE && pfnLocateHandJoints) {
                XrHandJointLocationEXT jointLocs[XR_HAND_JOINT_COUNT_EXT];
                auto aimState = xrMake<XrHandTrackingAimStateFB>(XR_TYPE_HAND_TRACKING_AIM_STATE_FB);
                auto locations = xrMake<XrHandJointLocationsEXT>(XR_TYPE_HAND_JOINT_LOCATIONS_EXT);
                locations.next = hasHandAimExt ? (void*)&aimState : nullptr;
                locations.jointCount = XR_HAND_JOINT_COUNT_EXT;
                locations.jointLocations = jointLocs;
                auto locInfo = xrMake<XrHandJointsLocateInfoEXT>(XR_TYPE_HAND_JOINTS_LOCATE_INFO_EXT);
                locInfo.baseSpace = localSpace;
                locInfo.time = frameState.predictedDisplayTime;
                if (XR_SUCCEEDED(pfnLocateHandJoints(handTrackers[h], &locInfo, &locations)) && locations.isActive) {
                    bool handAimOk = hasHandAimExt && ((aimState.status & XR_HAND_TRACKING_AIM_VALID_BIT_FB) != 0);
                    if (handAimOk) {
                        Vec3 orig{aimState.aimPose.position.x, aimState.aimPose.position.y, aimState.aimPose.position.z};
                        Vec3 dir = qRotate(aimState.aimPose.orientation, {0, 0, -1});
                        aimOrigPerHand[h] = orig;
                        aimDirPerHand[h] = dir;
                        aimPoseValid[h] = true;
                        handIsBare[h] = true;
                        hi.active = true;
                        bool idxFlag = (aimState.status & XR_HAND_TRACKING_AIM_INDEX_PINCHING_BIT_FB) != 0;
                        bool midFlag = (aimState.status & XR_HAND_TRACKING_AIM_MIDDLE_PINCHING_BIT_FB) != 0;
                        prevHandIndexPinch[h] = prism::stepPinchState(prevHandIndexPinch[h], aimState.pinchStrengthIndex, idxFlag);
                        prevHandMiddlePinch[h] = prism::stepPinchState(prevHandMiddlePinch[h], aimState.pinchStrengthMiddle, midFlag);
                        hi.trigger = prevHandIndexPinch[h];
                        hi.grip = prevHandMiddlePinch[h];
                        if (h == 0) {
                            hi.menuBtn = (aimState.status & XR_HAND_TRACKING_AIM_MENU_PRESSED_BIT_FB) != 0;
                        }
                        hi.hitUi = intersectRayQuad(orig, dir, panelPose, panelW, panelH, hi.uiX, hi.uiY, hitWorldPerHand[h]);
                    } else {
                        prevHandIndexPinch[h] = false;
                        prevHandMiddlePinch[h] = false;
                    }
                } else {
                    prevHandIndexPinch[h] = false;
                    prevHandMiddlePinch[h] = false;
                }
            }
        }
        const bool anyBareHandActive = handIsBare[0] || handIsBare[1];

        if (snap.simSeq != lastSimSeq) {
            lastSimSeq = snap.simSeq;
            activeSimKind = snap.simKind;
            activeSimHand = std::clamp(snap.simHand, 0, 1);
            activeSimX = snap.simX;
            activeSimY = snap.simY;
            simUntilSec = nowSec + std::max(0.05, (double)snap.simDurSec);
            LOGI("sim input kind=%d hand=%d x=%.1f y=%.1f dur=%.2f", activeSimKind, activeSimHand, activeSimX, activeSimY, snap.simDurSec);
        }
        if (nowSec < simUntilSec && activeSimKind > 0) {
            auto& hi = stepIn.hands[activeSimHand];
            hi.active = true;
            if (activeSimKind == 1) {
                hi.hitUi = true;
                hi.uiX = activeSimX;
                hi.uiY = activeSimY;
                hi.trigger = true;
            } else if (activeSimKind == 2) {
                hi.grip = true;
                float dur = std::max(0.05f, snap.simDurSec);
                float t = std::clamp((float)(dur - (simUntilSec - nowSec)) / dur, 0.0f, 1.0f);
                aimDirPerHand[activeSimHand] = {activeSimX * t, activeSimY * t, -1.0f};
            } else if (activeSimKind == 3) {
                hi.primaryBtn = true;
            } else if (activeSimKind == 4) {
                hi.secondaryBtn = true;
            } else if (activeSimKind == 5) {
                stepIn.hands[0].active = true;
                stepIn.hands[0].menuBtn = true;
            } else if (activeSimKind == 6) {
                hi.stickX = activeSimX;
                hi.stickY = activeSimY;
            } else if (activeSimKind == 7) {
                hi.stickClick = true;
                hi.stickX = 0.0f;
                hi.stickY = 0.0f;
            } else if (activeSimKind == 8) {
                hi.hitUi = false;
                hi.trigger = true;
            }
        }

        prism::Mode prevMode = ctrl.mode;
        bool prevPopover = ctrl.popoverOpen;
        bool prevScrub = ctrl.scrubActive;
        double prevScrubSec = ctrl.scrubTargetSec;

        prism::StepAction act = ctrl.step(stepIn);

        if (ctrl.mode != prevMode || ctrl.popoverOpen != prevPopover || ctrl.scrubActive != prevScrub ||
            act.togglePlay || act.seekAbs || act.seekRel || act.stopToLibrary || act.recenter || act.hudJustOpened) {
            LOGI("ctrl mode=%d pop=%d scrub=%d(%.1f) act[play=%d seekA=%d(%.1f) seekR=%d(%.1f) stop=%d rec=%d hudOpen=%d grab=%d] hz=%.0f",
                 (int)ctrl.mode, ctrl.popoverOpen ? 1 : 0, ctrl.scrubActive ? 1 : 0, ctrl.scrubTargetSec,
                 act.togglePlay ? 1 : 0, act.seekAbs ? 1 : 0, act.seekAbsSec,
                 act.seekRel ? 1 : 0, act.seekRelSec, act.stopToLibrary ? 1 : 0,
                 act.recenter ? 1 : 0, act.hudJustOpened ? 1 : 0, act.grabDragActive ? 1 : 0, currentHz);
        }

        if (act.hapticLight && !handIsBare[static_cast<int>(ctrl.activeHand)]) {
            auto vib = xrMake<XrHapticVibration>(XR_TYPE_HAPTIC_VIBRATION);
            vib.duration = 20000000;
            vib.frequency = XR_FREQUENCY_UNSPECIFIED;
            vib.amplitude = 0.22f;
            auto hai = xrMake<XrHapticActionInfo>(XR_TYPE_HAPTIC_ACTION_INFO);
            hai.action = actHaptic;
            hai.subactionPath = handPaths[static_cast<int>(ctrl.activeHand)];
            xrApplyHapticFeedback(session, &hai, (const XrHapticBaseHeader*)&vib);
        }

        if (act.recenter) {
            baseYaw = headYaw;
            subYaw = headYaw;
            libYaw = headYaw;
            libPitchDeg = std::clamp(headPitchDeg, -35.0f, 65.0f);
            libDist = 1.60f;
            hudYaw = headYaw;
            baseAnchor = headPos;
            hudAnchor = headPos;
            hudPitchDeg = std::clamp(headPitchDeg - 14.0f, -55.0f, 65.0f);
            hudDist = 1.10f;
        }
        if (act.hudJustOpened) {
            hudYaw = headYaw;
            hudAnchor = headPos;
            hudPitchDeg = std::clamp(headPitchDeg - 14.0f, -55.0f, 65.0f);
            hudDist = 1.10f;
        }
        if (std::fabs(act.pitchDeltaDeg) > 1e-4f) {
            float nextPitch = 0.0f;
            {
                std::lock_guard<std::mutex> lk(g_sharedMu);
                g_shared.pitchDeg = std::clamp(g_shared.pitchDeg + act.pitchDeltaDeg, -60.0f, 70.0f);
                g_shared.scalarDirty = true;
                nextPitch = g_shared.pitchDeg;
            }
            snap.pitchDeg = nextPitch;
            snap.scalarDirty = true;
            if (std::fabs(nextPitch - lastNotifiedPitch) >= 0.5f) {
                lastNotifiedPitch = nextPitch;
                env->CallVoidMethod(g_activity, g_mCtrlAction, 21, (jdouble)nextPitch);
            }
        }
        if (std::fabs(act.videoDistDelta) > 1e-4f) {
            float nextDist = 2.4f;
            {
                std::lock_guard<std::mutex> lk(g_sharedMu);
                g_shared.distance = std::clamp(g_shared.distance + act.videoDistDelta, 1.0f, 4.5f);
                g_shared.scalarDirty = true;
                nextDist = g_shared.distance;
            }
            snap.distance = nextDist;
            snap.scalarDirty = true;
            if (std::fabs(nextDist - lastNotifiedDist) >= 0.05f) {
                lastNotifiedDist = nextDist;
                env->CallVoidMethod(g_activity, g_mCtrlAction, 22, (jdouble)nextDist);
            }
        }
        if (act.grabDragActive) {
            int ah = static_cast<int>(ctrl.activeHand);
            Vec3 d = aimDirPerHand[ah];
            float hy = std::atan2(-d.x, -d.z);
            float hp = std::asin(std::clamp(d.y, -0.95f, 0.95f)) * 180.0f / kPi;
            if (!prevGrabActive) {
                grabStartYaw = isLib ? libYaw : hudYaw;
                grabStartPitch = isLib ? libPitchDeg : hudPitchDeg;
                grabHandStartYaw = hy;
                grabHandStartPitch = hp;
                LOGI("grab start isLib=%d yaw=%.3f pitch=%.1f dist=%.2f",
                     isLib ? 1 : 0, grabStartYaw, grabStartPitch, isLib ? libDist : hudDist);
            } else {
                float dy = hy - grabHandStartYaw;
                while (dy > kPi) dy -= 2.0f * kPi;
                while (dy < -kPi) dy += 2.0f * kPi;
                if (isLib) {
                    libYaw = grabStartYaw + dy;
                    libPitchDeg = std::clamp(grabStartPitch + (hp - grabHandStartPitch), -55.0f, 75.0f);
                } else {
                    hudYaw = grabStartYaw + dy;
                    hudPitchDeg = std::clamp(grabStartPitch + (hp - grabHandStartPitch), -55.0f, 75.0f);
                }
            }
            if (std::fabs(act.grabDistDelta) > 1e-4f) {
                if (isLib) {
                    libDist = std::clamp(libDist + act.grabDistDelta, 0.85f, 2.80f);
                } else {
                    hudDist = std::clamp(hudDist + act.grabDistDelta, 0.65f, 2.00f);
                }
            }
        } else if (prevGrabActive) {
            LOGI("grab end isLib=%d yaw=%.3f pitch=%.1f dist=%.2f",
                 isLib ? 1 : 0, isLib ? libYaw : hudYaw, isLib ? libPitchDeg : hudPitchDeg, isLib ? libDist : hudDist);
        }
        prevGrabActive = act.grabDragActive;

        if (act.togglePlay) env->CallVoidMethod(g_activity, g_mCtrlAction, 1, 0.0);
        if (act.seekAbs) env->CallVoidMethod(g_activity, g_mCtrlAction, 2, act.seekAbsSec);
        if (act.seekRel) env->CallVoidMethod(g_activity, g_mCtrlAction, 3, act.seekRelSec);
        if (act.stopToLibrary) env->CallVoidMethod(g_activity, g_mCtrlAction, 4, 0.0);
        if (act.uiBack) env->CallVoidMethod(g_activity, g_mCtrlAction, 20, 0.0);

        if (prevMode != prism::Mode::PlayingBlind && ctrl.mode == prism::Mode::PlayingBlind) {
            uiExitGraceUntilSec = nowSec + 0.45;
        } else if (ctrl.mode != prism::Mode::PlayingBlind) {
            uiExitGraceUntilSec = 0.0;
        }

        const bool uiLayerVisible = (ctrl.mode != prism::Mode::PlayingBlind) ||
                                    snap.hasStutterPill || ctrl.scrubActive ||
                                    (nowSec < uiExitGraceUntilSec);

        if (uiLayerVisible) {
            bool srNowActive = snap.srGpuActive && fsr.ready && srSwapchain != XR_NULL_HANDLE;
            bool stateChanged = (ctrl.mode != prevMode) ||
                                (ctrl.popoverOpen != prevPopover) ||
                                (ctrl.scrubActive != prevScrub) ||
                                (ctrl.scrubActive && std::fabs(ctrl.scrubTargetSec - prevScrubSec) > 0.25) ||
                                (anyBareHandActive != prevAnyBareHand) ||
                                (srNowActive != prevSrActiveForUi) ||
                                snap.scalarDirty;
            prevAnyBareHand = anyBareHandActive;
            prevSrActiveForUi = srNowActive;
            if (stateChanged) {
                double vals[PRISM_SCALAR_COUNT] = {
                    snap.serverOnline ? 1.0 : 0.0,
                    snap.inPlayer ? 1.0 : 0.0,
                    snap.playing ? 1.0 : 0.0,
                    snap.posSec,
                    snap.durSec,
                    (double)snap.proj,
                    (double)snap.stereo,
                    (double)snap.distance,
                    (double)snap.pitchDeg,
                    snap.swapEyes ? 1.0 : 0.0,
                    (double)std::lround(currentHz),
                    (ctrl.mode == prism::Mode::PlayingHud) ? 1.0 : 0.0,
                    snap.showRestartHint ? 1.0 : 0.0,
                    ctrl.popoverOpen ? 1.0 : 0.0,
                    ctrl.scrubActive ? 1.0 : 0.0,
                    ctrl.scrubTargetSec,
                    snap.forceMono ? 1.0 : 0.0,
                    (double)snap.viewMode,
                    (double)snap.pcConnState,
                    (double)snap.hzMode,
                    (double)snap.langMode,
                    snap.isEn ? 1.0 : 0.0,
                    snap.subEnabled ? 1.0 : 0.0,
                    (double)snap.subTrackIdx,
                    (double)snap.subDist,
                    (double)snap.subHeightDeg,
                    (double)snap.subScale,
                    (double)snap.subOffsetSec,
                    (double)snap.subJobProgress,
                    snap.subAiReady ? 1.0 : 0.0,
                    (double)snap.subStyle,
                    (double)snap.subFollow,
                    (double)snap.envMode,
                    (double)snap.immersion,
                    snap.cinemaCurved ? 1.0 : 0.0,
                    (double)snap.seatPreset,
                    snap.softEdge ? 1.0 : 0.0,
                    anyBareHandActive ? 1.0 : 0.0,
                    (double)snap.superResMode,
                    srNowActive ? 1.0 : 0.0,
                    (double)snap.subFocusMode,
                };
                prism_invar_set_snapshot_scalars(vals);
                prism_invar_commit_snapshot();
            }

            if (act.uiCancel) {
                if (prevPointerDown) {
                    prism_invar_pointer(kPtrMove, -100.0, -100.0, 0);
                    prism_invar_pointer(kPtrUp, -100.0, -100.0, 0);
                    prevPointerDown = false;
                }
                if (prevPointerActive) {
                    prism_invar_pointer(kPtrLeave, -1.0, -1.0, 0);
                    prevPointerActive = false;
                }
            } else if (act.uiPointerActive) {
                if (!prevPointerActive || std::fabs(act.uiX - lastPtrX) > 0.5f || std::fabs(act.uiY - lastPtrY) > 0.5f) {
                    prism_invar_pointer(kPtrMove, act.uiX, act.uiY, 0);
                    lastPtrX = act.uiX;
                    lastPtrY = act.uiY;
                }
                prevPointerActive = true;
                if (act.uiPressed) {
                    prism_invar_pointer(kPtrDown, act.uiX, act.uiY, 0);
                    prevPointerDown = true;
                } else if (act.uiReleased && prevPointerDown) {
                    prism_invar_pointer(kPtrUp, act.uiX, act.uiY, 0);
                    prevPointerDown = false;
                }
            } else {
                if (prevPointerDown) {
                    prism_invar_pointer(kPtrUp, lastPtrX, lastPtrY, 0);
                    prevPointerDown = false;
                }
                if (prevPointerActive) {
                    prism_invar_pointer(kPtrLeave, -1.0, -1.0, 0);
                    prevPointerActive = false;
                }
            }
            if (act.scrollUi) {
                double sx = act.uiPointerActive ? act.uiX : (kUiPtW * 0.5);
                double sy = act.uiPointerActive ? act.uiY : (kUiPtH * 0.5);
                prism_invar_wheel(sx, sy, 0.0, act.scrollDy, 0);
            }

            bool renderedUiThisFrame = false;
            if (frameState.shouldRender && uiSwapchain != XR_NULL_HANDLE &&
                (prism_invar_needs_render() || !uiHasFrame)) {
                uint32_t imgIdx = 0;
                auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
                if (XR_SUCCEEDED(xrAcquireSwapchainImage(uiSwapchain, &acq, &imgIdx))) {
                    auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
                    wi.timeout = XR_INFINITE_DURATION;
                    xrWaitSwapchainImage(uiSwapchain, &wi);
                    bool tookShot = prism_invar_shot_pending() != 0;
                    prism_invar_render_into(env, uiFbos[imgIdx], kUiPxW, kUiPxH, kUiScale, nowSec * 1000.0);
                    if (tookShot) {
                        prevFrameSec = monotonicSec();
                        overrunWindowStart = prevFrameSec;
                        overrunCount = 0;
                    }
                    auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
                    xrReleaseSwapchainImage(uiSwapchain, &rel);
                    uiHasFrame = true;
                    renderedUiThisFrame = true;
                    if (uiBurstFrames == 0) uiBurstStartSec = nowSec;
                    uiBurstFrames++;
                }
            }
            if (!renderedUiThisFrame && uiBurstFrames >= 3) {
                LOGI("ui anim burst frames=%d ms=%.0f mode=%d pop=%d",
                     uiBurstFrames, (nowSec - uiBurstStartSec) * 1000.0,
                     (int)ctrl.mode, ctrl.popoverOpen ? 1 : 0);
                uiBurstFrames = 0;
            } else if (!renderedUiThisFrame) {
                uiBurstFrames = 0;
            }
        }

        PrismUiCmd cmd;
        while (prism_invar_pop_cmd(&cmd)) {
            if (cmd.kind == 9) {
                baseYaw = headYaw;
                subYaw = headYaw;
                libYaw = headYaw;
                libPitchDeg = std::clamp(headPitchDeg, -35.0f, 65.0f);
                libDist = 1.60f;
                hudYaw = headYaw;
                baseAnchor = headPos;
                hudAnchor = headPos;
                hudPitchDeg = std::clamp(headPitchDeg - 14.0f, -55.0f, 65.0f);
                hudDist = 1.10f;
            } else if (cmd.kind == 11) {
                ctrl.hideHud(nowSec, false);
            } else if (cmd.kind == 15) {
                ctrl.setPopoverOpen(cmd.a != 0, nowSec);
            } else {
                jstring jRoot = env->NewStringUTF(cmd.root);
                jstring jPath = env->NewStringUTF(cmd.path);
                jstring jTitle = env->NewStringUTF(cmd.title);
                env->CallVoidMethod(g_activity, g_mUiCommand, cmd.kind, cmd.a, cmd.b, jRoot, jPath, jTitle);
                env->DeleteLocalRef(jRoot);
                env->DeleteLocalRef(jPath);
                env->DeleteLocalRef(jTitle);
            }
        }

        if (frameState.shouldRender && subSwapchain != XR_NULL_HANDLE) {
            bool doUpload = false;
            bool nextVis = false;
            std::vector<uint8_t> uploadBuf;
            {
                std::lock_guard<std::mutex> slk(g_subMu);
                if (g_subDirty) {
                    doUpload = true;
                    nextVis = g_subVisible;
                    if (nextVis && g_subRgba.size() == (size_t)kSubPxW * kSubPxH * 4) {
                        uploadBuf.swap(g_subRgba);
                    }
                    g_subDirty = false;
                }
            }
            if (doUpload) {
                if (!nextVis || uploadBuf.empty()) {
                    subHasVisibleFrame = false;
                } else {
                    uint32_t sIdx = 0;
                    auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
                    if (XR_SUCCEEDED(xrAcquireSwapchainImage(subSwapchain, &acq, &sIdx))) {
                        auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
                        wi.timeout = XR_INFINITE_DURATION;
                        xrWaitSwapchainImage(subSwapchain, &wi);
                        GLint tex = 0;
                        glBindFramebuffer(GL_FRAMEBUFFER, subFbos[sIdx]);
                        glGetFramebufferAttachmentParameteriv(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_FRAMEBUFFER_ATTACHMENT_OBJECT_NAME, &tex);
                        if (tex > 0) {
                            glBindTexture(GL_TEXTURE_2D, (GLuint)tex);
                            if (hasImgLayoutExt) {
                                glTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, kSubPxW, kSubPxH, GL_RGBA, GL_UNSIGNED_BYTE, uploadBuf.data());
                            } else {
                                std::vector<uint8_t> flipped(uploadBuf.size());
                                const size_t rowBytes = (size_t)kSubPxW * 4;
                                for (int y = 0; y < kSubPxH; y++) {
                                    std::memcpy(flipped.data() + (size_t)y * rowBytes,
                                                uploadBuf.data() + (size_t)(kSubPxH - 1 - y) * rowBytes, rowBytes);
                                }
                                glTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, kSubPxW, kSubPxH, GL_RGBA, GL_UNSIGNED_BYTE, flipped.data());
                            }
                        }
                        glBindFramebuffer(GL_FRAMEBUFFER, 0);
                        auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
                        xrReleaseSwapchainImage(subSwapchain, &rel);
                        subHasVisibleFrame = true;
                    }
                }
            }
        }

        const XrCompositionLayerBaseHeader* layers[16];
        uint32_t layerCount = 0;
        auto pushLayer = [&](const XrCompositionLayerBaseHeader* h) {
            if (layerCount < 16) layers[layerCount++] = h;
        };

        auto ptCompLayer = xrMake<XrCompositionLayerPassthroughFB>(XR_TYPE_COMPOSITION_LAYER_PASSTHROUGH_FB);
        if (ptLayer != XR_NULL_HANDLE) {
            float targetPt = prism::computeTargetPassthroughOpacity(
                snap.envMode, snap.immersion, snap.inPlayer, snap.playing, uiLayerVisible, snap.proj);
            ptOpacity = prism::stepPassthroughOpacity(ptOpacity, targetPt, (float)dtSec);
            if (pfnSetPtStyle && std::fabs(ptOpacity - lastAppliedPtOpacity) > 0.004f) {
                auto style = xrMake<XrPassthroughStyleFB>(XR_TYPE_PASSTHROUGH_STYLE_FB);
                style.textureOpacityFactor = ptOpacity;
                style.edgeColor = {0.0f, 0.0f, 0.0f, 0.0f};
                pfnSetPtStyle(ptLayer, &style);
                lastAppliedPtOpacity = ptOpacity;
            }
            if (frameState.shouldRender && ptOpacity > 0.01f) {
                ptCompLayer.flags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                ptCompLayer.space = XR_NULL_HANDLE;
                ptCompLayer.layerHandle = ptLayer;
                pushLayer((const XrCompositionLayerBaseHeader*)&ptCompLayer);
            }
        }

        bool wantSrGpu = frameState.shouldRender && snap.inPlayer && snap.srGpuActive && fsr.ready &&
                         prism::shouldUseGpuFsr(snap.superResMode, snap.videoW, snap.videoH);
        if (wantSrGpu) {
            prism::SrSize targetSz = prism::computeSrOutputSize(snap.videoW, snap.videoH, snap.stereo);
            if (srSwapchain == XR_NULL_HANDLE || srOutW != targetSz.width || srOutH != targetSz.height) {
                destroySrSwapchain();
                if (createGlSwapchain(targetSz.width, targetSz.height, srSwapchain, srFbos)) {
                    srOutW = targetSz.width;
                    srOutH = targetSz.height;
                    LOGI("srSwapchain created %dx%d (src=%dx%d stereo=%d)", srOutW, srOutH, snap.videoW, snap.videoH, snap.stereo);
                }
            }
            if (srSwapchain != XR_NULL_HANDLE && g_srFrameReady.exchange(false) && g_mUpdateSrTex && srMatArr) {
                if (env->CallBooleanMethod(g_activity, g_mUpdateSrTex, srMatArr) == JNI_TRUE) {
                    float texMat[16];
                    env->GetFloatArrayRegion(srMatArr, 0, 16, texMat);
                    uint32_t srIdx = 0;
                    auto acq = xrMake<XrSwapchainImageAcquireInfo>(XR_TYPE_SWAPCHAIN_IMAGE_ACQUIRE_INFO);
                    if (XR_SUCCEEDED(xrAcquireSwapchainImage(srSwapchain, &acq, &srIdx))) {
                        auto wi = xrMake<XrSwapchainImageWaitInfo>(XR_TYPE_SWAPCHAIN_IMAGE_WAIT_INFO);
                        wi.timeout = XR_INFINITE_DURATION;
                        xrWaitSwapchainImage(srSwapchain, &wi);
                        fsr.render(srFbos[srIdx], srOutW, srOutH, snap.videoW, snap.videoH, snap.stereo, snap.srSharpness, texMat);
                        auto rel = xrMake<XrSwapchainImageReleaseInfo>(XR_TYPE_SWAPCHAIN_IMAGE_RELEASE_INFO);
                        xrReleaseSwapchainImage(srSwapchain, &rel);
                        srHasFrame = true;
                    }
                }
            }
        } else if (srSwapchain != XR_NULL_HANDLE) {
            destroySrSwapchain();
        }

        const bool useSr = wantSrGpu && srSwapchain != XR_NULL_HANDLE && srHasFrame;
        const XrSwapchain activeVidSc = useSr ? srSwapchain : videoSwapchain;

        auto dimScale = xrMake<XrCompositionLayerColorScaleBiasKHR>(XR_TYPE_COMPOSITION_LAYER_COLOR_SCALE_BIAS_KHR);
        dimScale.colorScale = {0.7f, 0.7f, 0.7f, 1.0f};
        dimScale.colorBias = {0.0f, 0.0f, 0.0f, 0.0f};
        void* videoDimNext = (hasColorScaleExt && ctrl.mode == prism::Mode::PlayingHud) ? (void*)&dimScale : nullptr;

        auto vidSettings = xrMake<XrCompositionLayerSettingsFB>(XR_TYPE_COMPOSITION_LAYER_SETTINGS_FB);
        void* vidSettingsNext = videoDimNext;
        if (hasLayerSettingsExt) {
            if (useSr) {
                vidSettings.layerFlags = XR_COMPOSITION_LAYER_SETTINGS_QUALITY_SUPER_SAMPLING_BIT_FB;
                vidSettings.next = videoDimNext;
                vidSettingsNext = &vidSettings;
            } else if (snap.superResMode != prism::kSuperResOff) {
                vidSettings.layerFlags = XR_COMPOSITION_LAYER_SETTINGS_QUALITY_SUPER_SAMPLING_BIT_FB |
                                         XR_COMPOSITION_LAYER_SETTINGS_QUALITY_SHARPENING_BIT_FB;
                vidSettings.next = videoDimNext;
                vidSettingsNext = &vidSettings;
            }
        }

        auto vidImgLayout = xrMake<XrCompositionLayerImageLayoutFB>(XR_TYPE_COMPOSITION_LAYER_IMAGE_LAYOUT_FB);
        vidImgLayout.next = vidSettingsNext;
        vidImgLayout.flags = XR_COMPOSITION_LAYER_IMAGE_LAYOUT_VERTICAL_FLIP_BIT_FB;
        const void* videoNext = (hasImgLayoutExt && !useSr) ? (const void*)&vidImgLayout : (const void*)vidSettingsNext;

        auto subSettings = xrMake<XrCompositionLayerSettingsFB>(XR_TYPE_COMPOSITION_LAYER_SETTINGS_FB);
        void* subSettingsNext = videoDimNext;
        if (hasLayerSettingsExt) {
            subSettings.layerFlags = XR_COMPOSITION_LAYER_SETTINGS_QUALITY_SUPER_SAMPLING_BIT_FB;
            subSettings.next = videoDimNext;
            subSettingsNext = &subSettings;
        }
        auto subImgLayout = xrMake<XrCompositionLayerImageLayoutFB>(XR_TYPE_COMPOSITION_LAYER_IMAGE_LAYOUT_FB);
        subImgLayout.next = subSettingsNext;
        subImgLayout.flags = XR_COMPOSITION_LAYER_IMAGE_LAYOUT_VERTICAL_FLIP_BIT_FB;
        const void* subNext = hasImgLayoutExt ? (const void*)&subImgLayout : (const void*)subSettingsNext;

        auto uiSettings = xrMake<XrCompositionLayerSettingsFB>(XR_TYPE_COMPOSITION_LAYER_SETTINGS_FB);
        uiSettings.layerFlags = XR_COMPOSITION_LAYER_SETTINGS_QUALITY_SUPER_SAMPLING_BIT_FB;
        const void* uiNext = hasLayerSettingsExt ? (const void*)&uiSettings : nullptr;

        XrCompositionLayerEquirect2KHR eqLayers[2];
        XrCompositionLayerQuad flatLayers[2];
        XrCompositionLayerCylinderKHR cylVidLayers[2];
        auto glowLayer = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
        auto vignetteQuadLayer = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
        auto vignetteCylLayer = xrMake<XrCompositionLayerCylinderKHR>(XR_TYPE_COMPOSITION_LAYER_CYLINDER_KHR);
        XrQuaternionf lastVidYaw = qFromAxisAngle({0, 1, 0}, baseYaw);
        XrQuaternionf lastVidOrient = qMul(lastVidYaw, qFromAxisAngle({1, 0, 0}, snap.pitchDeg * kPi / 180.0f));
        float lastFlatW = 0.0f;
        float lastFlatH = 0.0f;
        XrPosef lastFlatPose{};
        bool usedCurvedCinema = false;
        prism::CurvedCinemaParams lastCurvedParams{};

        if (frameState.shouldRender && snap.inPlayer && activeVidSc != XR_NULL_HANDLE) {
            XrQuaternionf qVidOrient = lastVidOrient;

            if (snap.proj == 0 && glowSwapchain != XR_NULL_HANDLE && ptOpacity < 0.45f) {
                Vec3 dir = qRotate(qVidOrient, {0, 0, -1});
                float glowDist = std::clamp(snap.distance + 0.14f, 1.15f, 4.8f);
                glowLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                glowLayer.space = localSpace;
                glowLayer.eyeVisibility = XR_EYE_VISIBILITY_BOTH;
                glowLayer.subImage.swapchain = glowSwapchain;
                glowLayer.subImage.imageRect = {{0, 0}, {kGlowPx, kGlowPx}};
                glowLayer.subImage.imageArrayIndex = 0;
                glowLayer.pose = {qVidOrient, {
                    baseAnchor.x + dir.x * glowDist,
                    baseAnchor.y + dir.y * glowDist,
                    baseAnchor.z + dir.z * glowDist
                }};
                glowLayer.size = {5.4f, 3.6f};
                pushLayer((const XrCompositionLayerBaseHeader*)&glowLayer);
            }

            const bool suppressStereoForUi = uiLayerVisible || snap.forceMono;
            const int eyes = (snap.stereo == 0 || suppressStereoForUi) ? 1 : 2;
            const bool wantCurved = (snap.proj == 0 && snap.cinemaCurved && hasCylinderExt);
            prism::CurvedCinemaParams cp = prism::computeCurvedCinema(snap.distance, snap.videoW, snap.videoH, snap.stereo);
            const int texW = useSr ? srOutW : 4096;
            const int texH = useSr ? srOutH : 2048;

            for (int eye = 0; eye < eyes; eye++) {
                int srcEye = snap.swapEyes ? (1 - eye) : eye;
                XrRect2Di rect{{0, 0}, {texW, texH}};
                if (snap.stereo == 1) {
                    int halfW = texW / 2;
                    rect = {{srcEye * halfW, 0}, {halfW, texH}};
                } else if (snap.stereo == 2) {
                    int halfH = texH / 2;
                    int yOff = useSr ? ((1 - srcEye) * halfH) : (srcEye * halfH);
                    rect = {{0, yOff}, {texW, halfH}};
                }
                XrEyeVisibility vis = (eyes == 1) ? XR_EYE_VISIBILITY_BOTH
                        : (eye == 0 ? XR_EYE_VISIBILITY_LEFT : XR_EYE_VISIBILITY_RIGHT);

                if (snap.proj == 1 || snap.proj == 2) {
                    auto& eq = eqLayers[eye];
                    eq = xrMake<XrCompositionLayerEquirect2KHR>(XR_TYPE_COMPOSITION_LAYER_EQUIRECT2_KHR);
                    eq.next = videoNext;
                    eq.layerFlags = 0;
                    eq.space = localSpace;
                    eq.eyeVisibility = vis;
                    eq.subImage.swapchain = activeVidSc;
                    eq.subImage.imageRect = rect;
                    eq.subImage.imageArrayIndex = 0;
                    constexpr float kDomeRadius = 5.0f;
                    float zOffset = std::clamp((snap.distance - 2.4f) * 1.35f, -2.5f, 2.8f);
                    Vec3 dir = qRotate(qVidOrient, {0, 0, -1});
                    eq.pose = {qVidOrient, {
                        headPos.x + dir.x * zOffset,
                        headPos.y + dir.y * zOffset,
                        headPos.z + dir.z * zOffset
                    }};
                    eq.radius = kDomeRadius;
                    eq.centralHorizontalAngle = (snap.proj == 1) ? kPi : (2.0f * kPi);
                    eq.upperVerticalAngle = kPi * 0.5f;
                    eq.lowerVerticalAngle = -kPi * 0.5f;
                    pushLayer((const XrCompositionLayerBaseHeader*)&eq);
                } else if (wantCurved) {
                    auto& cy = cylVidLayers[eye];
                    cy = xrMake<XrCompositionLayerCylinderKHR>(XR_TYPE_COMPOSITION_LAYER_CYLINDER_KHR);
                    cy.next = videoNext;
                    cy.layerFlags = 0;
                    cy.space = localSpace;
                    cy.eyeVisibility = vis;
                    cy.subImage.swapchain = activeVidSc;
                    cy.subImage.imageRect = rect;
                    cy.subImage.imageArrayIndex = 0;
                    cy.pose = {qVidOrient, {baseAnchor.x, baseAnchor.y, baseAnchor.z}};
                    cy.radius = cp.radius;
                    cy.centralAngle = cp.centralAngle;
                    cy.aspectRatio = cp.aspectRatio;
                    usedCurvedCinema = true;
                    lastCurvedParams = cp;
                    pushLayer((const XrCompositionLayerBaseHeader*)&cy);
                } else {
                    auto& fl = flatLayers[eye];
                    fl = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
                    fl.next = videoNext;
                    fl.layerFlags = 0;
                    fl.space = localSpace;
                    fl.eyeVisibility = vis;
                    fl.subImage.swapchain = activeVidSc;
                    fl.subImage.imageRect = rect;
                    fl.subImage.imageArrayIndex = 0;
                    Vec3 dir = qRotate(qVidOrient, {0, 0, -1});
                    fl.pose = {qVidOrient, {
                        baseAnchor.x + dir.x * snap.distance,
                        baseAnchor.y + dir.y * snap.distance,
                        baseAnchor.z + dir.z * snap.distance
                    }};
                    constexpr float kFlatBaseDist = 2.4f;
                    float quadW = kFlatBaseDist * 1.45f;
                    float quadH = quadW / cp.aspectRatio;
                    float maxH = kFlatBaseDist * 1.25f;
                    if (quadH > maxH) {
                        quadH = maxH;
                        quadW = quadH * cp.aspectRatio;
                    }
                    fl.size = {quadW, quadH};
                    lastFlatW = quadW;
                    lastFlatH = quadH;
                    lastFlatPose = fl.pose;
                    pushLayer((const XrCompositionLayerBaseHeader*)&fl);
                }
            }

            if (snap.proj == 0 && snap.softEdge && vignetteSwapchain != XR_NULL_HANDLE) {
                if (usedCurvedCinema) {
                    vignetteCylLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                    vignetteCylLayer.space = localSpace;
                    vignetteCylLayer.eyeVisibility = XR_EYE_VISIBILITY_BOTH;
                    vignetteCylLayer.subImage.swapchain = vignetteSwapchain;
                    vignetteCylLayer.subImage.imageRect = {{0, 0}, {kVignettePx, kVignettePx}};
                    vignetteCylLayer.subImage.imageArrayIndex = 0;
                    vignetteCylLayer.pose = {qVidOrient, {baseAnchor.x, baseAnchor.y, baseAnchor.z}};
                    vignetteCylLayer.radius = std::max(0.95f, lastCurvedParams.radius - 0.006f);
                    vignetteCylLayer.centralAngle = lastCurvedParams.centralAngle + 0.008f;
                    vignetteCylLayer.aspectRatio = lastCurvedParams.aspectRatio;
                    pushLayer((const XrCompositionLayerBaseHeader*)&vignetteCylLayer);
                } else if (lastFlatW > 0.1f && lastFlatH > 0.1f) {
                    Vec3 normal = qRotate(lastFlatPose.orientation, {0, 0, 1});
                    vignetteQuadLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                    vignetteQuadLayer.space = localSpace;
                    vignetteQuadLayer.eyeVisibility = XR_EYE_VISIBILITY_BOTH;
                    vignetteQuadLayer.subImage.swapchain = vignetteSwapchain;
                    vignetteQuadLayer.subImage.imageRect = {{0, 0}, {kVignettePx, kVignettePx}};
                    vignetteQuadLayer.subImage.imageArrayIndex = 0;
                    vignetteQuadLayer.pose = {lastFlatPose.orientation, {
                        lastFlatPose.position.x + normal.x * 0.004f,
                        lastFlatPose.position.y + normal.y * 0.004f,
                        lastFlatPose.position.z + normal.z * 0.004f
                    }};
                    vignetteQuadLayer.size = {lastFlatW + 0.008f, lastFlatH + 0.008f};
                    pushLayer((const XrCompositionLayerBaseHeader*)&vignetteQuadLayer);
                }
            }
        }

        if (snap.inPlayer && !prevInPlayerForSub) {
            subYaw = baseYaw;
            liveSubDist = std::clamp(snap.autoSubDist > 0.1f ? snap.autoSubDist : snap.subDist, 0.20f, 3.80f);
        }
        prevInPlayerForSub = snap.inPlayer;
        if (snap.inPlayer) {
            subYaw = prism::stepSubtitleFollowYaw(subYaw, headYaw, baseYaw, snap.subFollow != 0, (float)dtSec);
            if (snap.subFocusMode == prism::kSubFocusAuto) {
                float targetD = (snap.autoSubDist > 0.1f) ? snap.autoSubDist : snap.subDist;
                liveSubDist = prism::stepSubtitleDepth(liveSubDist, targetD, true, (float)dtSec);
            } else if (snap.subFocusMode == prism::kSubFocusManual) {
                liveSubDist = prism::stepSubtitleDepth(liveSubDist, snap.subDist, false, (float)dtSec);
            }
        }

        auto subQuadLayer = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
        auto subCylLayer = xrMake<XrCompositionLayerCylinderKHR>(XR_TYPE_COMPOSITION_LAYER_CYLINDER_KHR);
        if (frameState.shouldRender && snap.inPlayer && snap.subEnabled && subHasVisibleFrame && subSwapchain != XR_NULL_HANDLE) {
            const float aspect = (float)kSubPxH / (float)kSubPxW;
            const float scaleClamped = std::clamp(snap.subScale, 0.65f, 1.6f);
            const XrEyeVisibility subEyeVis =
                (snap.subFocusMode == prism::kSubFocusSingleEye && (snap.stereo != 0 || snap.proj == 1 || snap.proj == 2))
                    ? XR_EYE_VISIBILITY_RIGHT
                    : XR_EYE_VISIBILITY_BOTH;
            if (snap.proj == 1 || snap.proj == 2) {
                float dist = (snap.subFocusMode == prism::kSubFocusSingleEye)
                    ? 1.60f
                    : std::clamp(liveSubDist, 0.20f, 4.50f);
                float pitchTot = std::clamp(snap.pitchDeg + snap.subHeightDeg, -78.0f, 75.0f);
                XrQuaternionf qSubYaw = qFromAxisAngle({0, 1, 0}, subYaw);
                XrQuaternionf qSubPitch = qFromAxisAngle({1, 0, 0}, pitchTot * kPi / 180.0f);
                XrQuaternionf qSubOrient = qMul(qSubYaw, qSubPitch);
                if (hasCylinderExt) {
                    subCylLayer.next = subNext;
                    subCylLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                    subCylLayer.space = localSpace;
                    subCylLayer.eyeVisibility = subEyeVis;
                    subCylLayer.subImage.swapchain = subSwapchain;
                    subCylLayer.subImage.imageRect = {{0, 0}, {kSubPxW, kSubPxH}};
                    subCylLayer.subImage.imageArrayIndex = 0;
                    subCylLayer.pose = {qSubOrient, {headPos.x, headPos.y, headPos.z}};
                    subCylLayer.radius = dist;
                    subCylLayer.centralAngle = std::clamp(0.58f * scaleClamped, 0.30f, 1.05f);
                    subCylLayer.aspectRatio = (float)kSubPxW / (float)kSubPxH;
                    pushLayer((const XrCompositionLayerBaseHeader*)&subCylLayer);
                } else {
                    subQuadLayer.next = subNext;
                    subQuadLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                    subQuadLayer.space = localSpace;
                    subQuadLayer.eyeVisibility = subEyeVis;
                    subQuadLayer.subImage.swapchain = subSwapchain;
                    subQuadLayer.subImage.imageRect = {{0, 0}, {kSubPxW, kSubPxH}};
                    subQuadLayer.subImage.imageArrayIndex = 0;
                    Vec3 subDir = qRotate(qSubOrient, {0, 0, -1});
                    subQuadLayer.pose = {qSubOrient, {
                        headPos.x + subDir.x * dist,
                        headPos.y + subDir.y * dist,
                        headPos.z + subDir.z * dist
                    }};
                    float subW = dist * 0.64f * scaleClamped;
                    subQuadLayer.size = {subW, subW * aspect};
                    pushLayer((const XrCompositionLayerBaseHeader*)&subQuadLayer);
                }
            } else if (usedCurvedCinema && hasCylinderExt) {
                float pitchOff = std::clamp(snap.pitchDeg + (snap.subHeightDeg + 4.0f) * 0.55f, -72.0f, 70.0f);
                XrQuaternionf qSubOrient = qMul(lastVidYaw, qFromAxisAngle({1, 0, 0}, pitchOff * kPi / 180.0f));
                subCylLayer.next = subNext;
                subCylLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                subCylLayer.space = localSpace;
                subCylLayer.eyeVisibility = subEyeVis;
                subCylLayer.subImage.swapchain = subSwapchain;
                subCylLayer.subImage.imageRect = {{0, 0}, {kSubPxW, kSubPxH}};
                subCylLayer.subImage.imageArrayIndex = 0;
                subCylLayer.pose = {qSubOrient, {baseAnchor.x, baseAnchor.y, baseAnchor.z}};
                subCylLayer.radius = std::max(0.92f, lastCurvedParams.radius - 0.03f);
                subCylLayer.centralAngle = std::clamp(lastCurvedParams.centralAngle * 0.72f * scaleClamped, 0.32f, 1.30f);
                subCylLayer.aspectRatio = (float)kSubPxW / (float)kSubPxH;
                pushLayer((const XrCompositionLayerBaseHeader*)&subCylLayer);
            } else if (lastFlatW > 0.1f && lastFlatH > 0.1f) {
                subQuadLayer.next = subNext;
                subQuadLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                subQuadLayer.space = localSpace;
                subQuadLayer.eyeVisibility = subEyeVis;
                subQuadLayer.subImage.swapchain = subSwapchain;
                subQuadLayer.subImage.imageRect = {{0, 0}, {kSubPxW, kSubPxH}};
                subQuadLayer.subImage.imageArrayIndex = 0;
                float subW = std::min(lastFlatW * 0.90f, snap.distance * 0.95f) * scaleClamped;
                float subH = subW * aspect;
                Vec3 up = qRotate(lastFlatPose.orientation, {0, 1, 0});
                Vec3 normal = qRotate(lastFlatPose.orientation, {0, 0, 1});
                float heightBias = (snap.subHeightDeg + 16.0f) * 0.014f;
                float yOff = -lastFlatH * 0.38f + heightBias;
                subQuadLayer.pose = {lastFlatPose.orientation, {
                    lastFlatPose.position.x + up.x * yOff + normal.x * 0.008f,
                    lastFlatPose.position.y + up.y * yOff + normal.y * 0.008f,
                    lastFlatPose.position.z + up.z * yOff + normal.z * 0.008f
                }};
                subQuadLayer.size = {subW, subH};
                if (subQuadLayer.size.width > 0.01f) {
                    pushLayer((const XrCompositionLayerBaseHeader*)&subQuadLayer);
                }
            }
        }

        auto uiLayer = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
        if (frameState.shouldRender && uiLayerVisible && uiHasFrame && uiSwapchain != XR_NULL_HANDLE) {
            uiLayer.next = uiNext;
            uiLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
            uiLayer.space = localSpace;
            uiLayer.eyeVisibility = XR_EYE_VISIBILITY_BOTH;
            uiLayer.subImage.swapchain = uiSwapchain;
            uiLayer.subImage.imageRect = {{0, 0}, {kUiPxW, kUiPxH}};
            uiLayer.subImage.imageArrayIndex = 0;
            uiLayer.pose = panelPose;
            uiLayer.size = {panelW, panelH};
            pushLayer((const XrCompositionLayerBaseHeader*)&uiLayer);
        }

        auto rayLayer = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
        auto rayDimScale = xrMake<XrCompositionLayerColorScaleBiasKHR>(XR_TYPE_COMPOSITION_LAYER_COLOR_SCALE_BIAS_KHR);
        rayDimScale.colorScale = {0.8f, 0.85f, 1.0f, 0.45f};
        rayDimScale.colorBias = {0.0f, 0.0f, 0.0f, 0.0f};
        if (frameState.shouldRender && uiLayerVisible && raySwapchain != XR_NULL_HANDLE) {
            int rh = static_cast<int>(ctrl.activeHand);
            if (!aimPoseValid[rh] && aimPoseValid[1 - rh]) rh = 1 - rh;
            if (aimPoseValid[rh]) {
                Vec3 dir = vNorm(aimDirPerHand[rh]);
                Vec3 rayStart = vAdd(aimOrigPerHand[rh], vMul(dir, 0.035f));
                bool hitPanel = act.uiPointerActive && (rh == static_cast<int>(ctrl.activeHand));
                Vec3 rayEnd = hitPanel ? hitWorldPerHand[rh] : vAdd(aimOrigPerHand[rh], vMul(dir, 1.35f));
                Vec3 seg = vSub(rayEnd, rayStart);
                float rayLen = vLen(seg);
                if (rayLen > 0.04f) {
                    Vec3 axisY = vMul(seg, 1.0f / rayLen);
                    Vec3 mid = vAdd(rayStart, vMul(seg, 0.5f));
                    Vec3 toHead = vSub(headPos, mid);
                    Vec3 axisX = vCross(axisY, toHead);
                    if (vLen(axisX) < 1e-4f) axisX = vCross(axisY, {0.0f, 1.0f, 0.0f});
                    axisX = vNorm(axisX);
                    Vec3 axisZ = vNorm(vCross(axisX, axisY));
                    rayLayer.next = (!hitPanel && hasColorScaleExt) ? &rayDimScale : nullptr;
                    rayLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
                    rayLayer.space = localSpace;
                    rayLayer.eyeVisibility = XR_EYE_VISIBILITY_BOTH;
                    rayLayer.subImage.swapchain = raySwapchain;
                    rayLayer.subImage.imageRect = {{0, 0}, {kRayPxW, kRayPxH}};
                    rayLayer.subImage.imageArrayIndex = 0;
                    rayLayer.pose = {quatFromBasis(axisX, axisY, axisZ), {mid.x, mid.y, mid.z}};
                    rayLayer.size = {hitPanel ? 0.0055f : 0.0040f, rayLen};
                    pushLayer((const XrCompositionLayerBaseHeader*)&rayLayer);
                }
            }
        }

        auto dotLayer = xrMake<XrCompositionLayerQuad>(XR_TYPE_COMPOSITION_LAYER_QUAD);
        if (frameState.shouldRender && uiLayerVisible && act.uiPointerActive && dotSwapchain != XR_NULL_HANDLE) {
            int ah = static_cast<int>(ctrl.activeHand);
            Vec3 normal = qRotate(panelPose.orientation, {0, 0, 1});
            Vec3 dotPos = vAdd(hitWorldPerHand[ah], vMul(normal, 0.004f));
            dotLayer.layerFlags = XR_COMPOSITION_LAYER_BLEND_TEXTURE_SOURCE_ALPHA_BIT;
            dotLayer.space = localSpace;
            dotLayer.eyeVisibility = XR_EYE_VISIBILITY_BOTH;
            dotLayer.subImage.swapchain = dotSwapchain;
            dotLayer.subImage.imageRect = {{0, 0}, {kDotPx, kDotPx}};
            dotLayer.subImage.imageArrayIndex = 0;
            dotLayer.pose = {panelPose.orientation, {dotPos.x, dotPos.y, dotPos.z}};
            dotLayer.size = {0.018f, 0.018f};
            pushLayer((const XrCompositionLayerBaseHeader*)&dotLayer);
        }

        auto endInfo = xrMake<XrFrameEndInfo>(XR_TYPE_FRAME_END_INFO);
        endInfo.displayTime = frameState.predictedDisplayTime;
        endInfo.environmentBlendMode = XR_ENVIRONMENT_BLEND_MODE_OPAQUE;
        endInfo.layerCount = layerCount;
        endInfo.layers = layers;
        XrResult endRes = xrEndFrame(session, &endInfo);
        static int lastEndRes = 99999;
        static uint32_t lastLayerCount = 999;
        static int lastProjLog = -1;
        if ((int)endRes != lastEndRes || endInfo.layerCount != lastLayerCount || (snap.inPlayer && snap.proj != lastProjLog)) {
            LOGI("xrEndFrame res=%d layers=%u inPlayer=%d proj=%d stereo=%d shouldRender=%d uiHas=%d vidSc=%llu",
                 (int)endRes, endInfo.layerCount, snap.inPlayer ? 1 : 0, snap.proj, snap.stereo,
                 frameState.shouldRender ? 1 : 0, uiHasFrame ? 1 : 0, (unsigned long long)videoSwapchain);
            lastEndRes = (int)endRes;
            lastLayerCount = endInfo.layerCount;
            lastProjLog = snap.proj;
        }
    }

    prism_invar_shutdown();
    destroySrSwapchain();
    fsr.destroy();
    if (srMatArr) env->DeleteLocalRef(srMatArr);
    env->CallVoidMethod(g_activity, g_mSurfaceDestroyed);
    if (!uiFbos.empty()) glDeleteFramebuffers((GLsizei)uiFbos.size(), uiFbos.data());
    if (!dotFbos.empty()) glDeleteFramebuffers((GLsizei)dotFbos.size(), dotFbos.data());
    if (!rayFbos.empty()) glDeleteFramebuffers((GLsizei)rayFbos.size(), rayFbos.data());
    if (!subFbos.empty()) glDeleteFramebuffers((GLsizei)subFbos.size(), subFbos.data());
    if (!vignetteFbos.empty()) glDeleteFramebuffers((GLsizei)vignetteFbos.size(), vignetteFbos.data());
    if (!glowFbos.empty()) glDeleteFramebuffers((GLsizei)glowFbos.size(), glowFbos.data());
    if (ptLayer && pfnDestroyPtLayer) pfnDestroyPtLayer(ptLayer);
    if (ptHandle && pfnDestroyPt) pfnDestroyPt(ptHandle);
    for (int h = 0; h < 2; h++) {
        if (handTrackers[h] && pfnDestroyHandTracker) pfnDestroyHandTracker(handTrackers[h]);
    }
    if (videoSwapchain) xrDestroySwapchain(videoSwapchain);
    if (uiSwapchain) xrDestroySwapchain(uiSwapchain);
    if (dotSwapchain) xrDestroySwapchain(dotSwapchain);
    if (raySwapchain) xrDestroySwapchain(raySwapchain);
    if (subSwapchain) xrDestroySwapchain(subSwapchain);
    if (vignetteSwapchain) xrDestroySwapchain(vignetteSwapchain);
    if (glowSwapchain) xrDestroySwapchain(glowSwapchain);
    for (int h = 0; h < 2; h++) if (aimSpaces[h]) xrDestroySpace(aimSpaces[h]);
    if (actionSet) xrDestroyActionSet(actionSet);
    if (localSpace) xrDestroySpace(localSpace);
    if (viewSpace) xrDestroySpace(viewSpace);
    xrDestroySession(session);
    xrDestroyInstance(instance);

    eglMakeCurrent(eglDisplay, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
    eglDestroySurface(eglDisplay, eglSurface);
    eglDestroyContext(eglDisplay, eglContext);
    eglTerminate(eglDisplay);
    g_vm->DetachCurrentThread();
}

extern "C" {

JNIEXPORT jint JNI_OnLoad(JavaVM* vm, void*) {
    g_vm = vm;
    return JNI_VERSION_1_6;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeStart(JNIEnv* env, jobject thiz, jobject activity) {
    (void)thiz;
    if (g_running.exchange(true)) return;
    prism_invar_preload_classes(env);
    g_activity = env->NewGlobalRef(activity);
    jclass cls = env->GetObjectClass(activity);
    g_mSurfaceCreated = env->GetMethodID(cls, "onVideoSurfaceCreated", "(Landroid/view/Surface;)V");
    g_mSurfaceDestroyed = env->GetMethodID(cls, "onVideoSurfaceDestroyed", "()V");
    g_mUiCommand = env->GetMethodID(cls, "onUiCommand", "(IIDLjava/lang/String;Ljava/lang/String;Ljava/lang/String;)V");
    g_mCtrlAction = env->GetMethodID(cls, "onControllerAction", "(ID)V");
    g_mActualHz = env->GetMethodID(cls, "onActualHzChanged", "(I)V");
    g_mCompOverrun = env->GetMethodID(cls, "onCompositorOverrun", "(I)V");
    g_mSrOesReady = env->GetMethodID(cls, "onSrOesTextureReady", "(I)V");
    g_mUpdateSrTex = env->GetMethodID(cls, "updateSrTexImage", "([F)Z");
    g_xrThread = std::thread(xrThreadMain);
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeStop(JNIEnv* env, jobject) {
    if (!g_running.exchange(false)) return;
    if (g_xrThread.joinable()) g_xrThread.join();
    if (g_activity) {
        env->DeleteGlobalRef(g_activity);
        g_activity = nullptr;
    }
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetPlaybackConfig(
    JNIEnv*, jobject, jint proj, jint stereo, jfloat distance, jfloat pitchDeg, jboolean swapEyes, jboolean forceMono) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.proj = proj;
    g_shared.stereo = stereo;
    g_shared.distance = distance;
    g_shared.pitchDeg = pitchDeg;
    g_shared.swapEyes = (swapEyes == JNI_TRUE);
    g_shared.forceMono = (forceMono == JNI_TRUE);
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetHzMode(JNIEnv*, jobject, jint hzMode) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.hzMode = hzMode;
    g_shared.hzDirty = true;
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetVideoFps(JNIEnv*, jobject, jfloat fps) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.videoFps = fps;
    g_shared.hzDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetVideoSize(JNIEnv*, jobject, jint w, jint h) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.videoW = w;
    g_shared.videoH = h;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetPlayerActive(
    JNIEnv*, jobject, jboolean inPlayer, jboolean playing, jdouble posSec, jdouble durSec,
    jboolean showRestartHint, jboolean stutterAlert, jboolean hasStutterPill) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.inPlayer = (inPlayer == JNI_TRUE);
    g_shared.playing = (playing == JNI_TRUE);
    g_shared.posSec = posSec;
    g_shared.durSec = durSec;
    g_shared.showRestartHint = (showRestartHint == JNI_TRUE);
    g_shared.stutterAlert = (stutterAlert == JNI_TRUE);
    g_shared.hasStutterPill = (hasStutterPill == JNI_TRUE);
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativePushUiState(
    JNIEnv* env, jobject,
    jboolean serverOnline,
    jint pcConnState,
    jint viewMode,
    jint hzMode,
    jstring statusMsg,
    jstring rootsRaw,
    jstring curRoot,
    jstring curPath,
    jstring nowTitle,
    jstring itemsRaw,
    jstring recentRaw,
    jstring partLabel,
    jstring diagLine,
    jstring stutterShort,
    jstring stutterPill,
    jstring connInfo,
    jstring subTracksRaw,
    jstring subJobMsg,
    jstring scrubBaseUrl,
    jstring updateInfoRaw) {
    auto pushStr = [&](int slot, jstring js) {
        if (!js) {
            return;
        }
        const char* utf = env->GetStringUTFChars(js, nullptr);
        prism_invar_set_snapshot_text(slot, utf ? utf : "");
        if (utf) env->ReleaseStringUTFChars(js, utf);
    };
    {
        std::lock_guard<std::mutex> lk(g_sharedMu);
        g_shared.serverOnline = (serverOnline == JNI_TRUE);
        g_shared.pcConnState = pcConnState;
        g_shared.viewMode = viewMode;
        g_shared.hzMode = hzMode;
        g_shared.scalarDirty = true;
    }
    pushStr(1, statusMsg);
    pushStr(2, rootsRaw);
    pushStr(3, curRoot);
    pushStr(4, curPath);
    pushStr(5, nowTitle);
    pushStr(6, itemsRaw);
    pushStr(7, recentRaw);
    pushStr(8, partLabel);
    pushStr(9, diagLine);
    pushStr(10, stutterShort);
    pushStr(11, stutterPill);
    pushStr(12, connInfo);
    pushStr(13, subTracksRaw);
    pushStr(14, subJobMsg);
    pushStr(15, scrubBaseUrl);
    pushStr(16, updateInfoRaw);
    prism_invar_commit_snapshot();
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetVisionConfig(
    JNIEnv*, jobject, jint envMode, jfloat immersion, jboolean cinemaCurved, jint seatPreset, jboolean softEdge) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.envMode = std::clamp((int)envMode, 0, 2);
    g_shared.immersion = std::clamp((float)immersion, 0.0f, 1.0f);
    g_shared.cinemaCurved = (cinemaCurved == JNI_TRUE);
    g_shared.seatPreset = std::clamp((int)seatPreset, 0, 3);
    g_shared.softEdge = (softEdge == JNI_TRUE);
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetSuperResConfig(
    JNIEnv*, jobject, jint mode, jboolean gpuActive, jfloat sharpness) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.superResMode = std::clamp((int)mode, 0, 2);
    g_shared.srGpuActive = (gpuActive == JNI_TRUE);
    g_shared.srSharpness = std::clamp((float)sharpness, 0.0f, 1.5f);
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeMarkSrFrameAvailable(JNIEnv*, jobject) {
    g_srFrameReady.store(true);
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetSubtitleConfig(
    JNIEnv*, jobject,
    jboolean enabled, jint trackIdx, jfloat dist, jfloat heightDeg,
    jfloat scale, jfloat offsetSec, jint jobProgress, jboolean aiReady,
    jint langMode, jboolean isEn, jint subStyle, jint subFollow,
    jint subFocusMode, jfloat autoSubDist) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.subEnabled = (enabled == JNI_TRUE);
    g_shared.subTrackIdx = trackIdx;
    g_shared.subDist = dist;
    g_shared.subHeightDeg = heightDeg;
    g_shared.subScale = scale;
    g_shared.subOffsetSec = offsetSec;
    g_shared.subJobProgress = jobProgress;
    g_shared.subAiReady = (aiReady == JNI_TRUE);
    g_shared.langMode = langMode;
    g_shared.isEn = (isEn == JNI_TRUE);
    g_shared.subStyle = std::clamp((int)subStyle, 0, 2);
    g_shared.subFollow = (subFollow != 0) ? 1 : 0;
    g_shared.subFocusMode = std::clamp((int)subFocusMode, 0, 2);
    g_shared.autoSubDist = std::clamp((float)autoSubDist, 0.0f, 4.5f);
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeUpdateSubtitleBitmap(
    JNIEnv* env, jobject, jbyteArray rgbaBytes, jint w, jint h, jboolean visible) {
    std::lock_guard<std::mutex> lk(g_subMu);
    if (visible != JNI_TRUE || !rgbaBytes || w != kSubPxW || h != kSubPxH) {
        g_subVisible = false;
        g_subDirty = true;
        return;
    }
    jsize len = env->GetArrayLength(rgbaBytes);
    const size_t expected = (size_t)kSubPxW * kSubPxH * 4;
    if ((size_t)len < expected) {
        g_subVisible = false;
        g_subDirty = true;
        return;
    }
    g_subRgba.resize(expected);
    env->GetByteArrayRegion(rgbaBytes, 0, (jsize)expected, reinterpret_cast<jbyte*>(g_subRgba.data()));
    g_subVisible = true;
    g_subDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSetPopover(JNIEnv*, jobject, jboolean open) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.pendingPopoverChange = true;
    g_shared.pendingPopoverVal = (open == JNI_TRUE);
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeHideHud(JNIEnv*, jobject) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.pendingHideHud = true;
    g_shared.scalarDirty = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeRecenter(JNIEnv*, jobject) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.pendingRecenter = true;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeRequestUiShot(JNIEnv* env, jobject, jstring path) {
    if (!path) return;
    const char* utf = env->GetStringUTFChars(path, nullptr);
    if (utf) {
        prism_invar_request_shot(utf);
        env->ReleaseStringUTFChars(path, utf);
    }
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_MainActivity_nativeSimInput(
    JNIEnv*, jobject, jint kind, jint hand, jfloat x, jfloat y, jfloat durSec) {
    std::lock_guard<std::mutex> lk(g_sharedMu);
    g_shared.simKind = kind;
    g_shared.simHand = hand;
    g_shared.simX = x;
    g_shared.simY = y;
    g_shared.simDurSec = durSec;
    g_shared.simSeq++;
}

}
