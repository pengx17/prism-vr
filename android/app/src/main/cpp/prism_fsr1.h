#pragma once

#include <GLES3/gl3.h>
#include <GLES2/gl2ext.h>
#include <android/log.h>
#include <cmath>

namespace prism {

struct Fsr1Pipeline {
    GLuint vao = 0;
    GLuint progEasu = 0;
    GLuint progRcas = 0;
    GLuint oesTex = 0;
    GLuint midTex = 0;
    GLuint midFbo = 0;
    int midW = 0;
    int midH = 0;
    bool ready = false;

    GLint uEasuTex = -1;
    GLint uEasuTexMat = -1;
    GLint uEasuSrcSize = -1;
    GLint uEasuStereo = -1;

    GLint uRcasTex = -1;
    GLint uRcasInvSize = -1;
    GLint uRcasSharpness = -1;
    GLint uRcasStereo = -1;

    static GLuint compileShader(GLenum type, const char* src) {
        GLuint sh = glCreateShader(type);
        glShaderSource(sh, 1, &src, nullptr);
        glCompileShader(sh);
        GLint ok = 0;
        glGetShaderiv(sh, GL_COMPILE_STATUS, &ok);
        if (!ok) {
            char log[1024];
            glGetShaderInfoLog(sh, sizeof(log), nullptr, log);
            __android_log_print(ANDROID_LOG_ERROR, "PrismFSR1", "shader compile err (%u): %s", type, log);
            glDeleteShader(sh);
            return 0;
        }
        return sh;
    }

    static GLuint linkProgram(const char* vsSrc, const char* fsSrc) {
        GLuint vs = compileShader(GL_VERTEX_SHADER, vsSrc);
        if (!vs) return 0;
        GLuint fs = compileShader(GL_FRAGMENT_SHADER, fsSrc);
        if (!fs) {
            glDeleteShader(vs);
            return 0;
        }
        GLuint prog = glCreateProgram();
        glAttachShader(prog, vs);
        glAttachShader(prog, fs);
        glLinkProgram(prog);
        glDeleteShader(vs);
        glDeleteShader(fs);
        GLint ok = 0;
        glGetProgramiv(prog, GL_LINK_STATUS, &ok);
        if (!ok) {
            char log[1024];
            glGetProgramInfoLog(prog, sizeof(log), nullptr, log);
            __android_log_print(ANDROID_LOG_ERROR, "PrismFSR1", "program link err: %s", log);
            glDeleteProgram(prog);
            return 0;
        }
        return prog;
    }

    bool init() {
        static const char* kVs = R"(#version 300 es
precision highp float;
out vec2 vUv;
void main() {
    vec2 pos = vec2((gl_VertexID == 1) ? 3.0 : -1.0, (gl_VertexID == 2) ? 3.0 : -1.0);
    vUv = pos * 0.5 + 0.5;
    gl_Position = vec4(pos, 0.0, 1.0);
}
)";

        static const char* kEasuFs = R"(#version 300 es
#extension GL_OES_EGL_image_external_essl3 : require
precision highp float;

uniform samplerExternalOES uTex;
uniform mat4 uTexMatrix;
uniform vec2 uSrcSize;
uniform int uStereo;

in vec2 vUv;
out vec4 outColor;

vec4 eyeBounds(vec2 uv, vec2 invSrc) {
    vec2 halfPx = invSrc * 0.5;
    if (uStereo == 1) {
        return (uv.x < 0.5)
            ? vec4(halfPx.x, 0.5 - halfPx.x, halfPx.y, 1.0 - halfPx.y)
            : vec4(0.5 + halfPx.x, 1.0 - halfPx.x, halfPx.y, 1.0 - halfPx.y);
    }
    if (uStereo == 2) {
        return (uv.y < 0.5)
            ? vec4(halfPx.x, 1.0 - halfPx.x, halfPx.y, 0.5 - halfPx.y)
            : vec4(halfPx.x, 1.0 - halfPx.x, 0.5 + halfPx.y, 1.0 - halfPx.y);
    }
    return vec4(halfPx.x, 1.0 - halfPx.x, halfPx.y, 1.0 - halfPx.y);
}

vec3 sampleSrc(vec2 px, vec2 invSrc, vec4 bounds) {
    vec2 uv = clamp(px * invSrc, bounds.xz, bounds.yw);
    vec2 st = (uTexMatrix * vec4(uv, 0.0, 1.0)).xy;
    return texture(uTex, st).rgb;
}

float lumaOf(vec3 c) {
    return c.g * 0.5 + (c.r + c.b) * 0.25;
}

void easuSet(inout vec2 dir, inout float len, vec2 pp, bool biS, bool biT, bool biU, bool biV,
             float lA, float lB, float lC, float lD, float lE) {
    float w = 0.0;
    if (biS) w = (1.0 - pp.x) * (1.0 - pp.y);
    if (biT) w = pp.x * (1.0 - pp.y);
    if (biU) w = (1.0 - pp.x) * pp.y;
    if (biV) w = pp.x * pp.y;

    float dc = lD - lC;
    float cb = lC - lB;
    float lenX = max(abs(dc), abs(cb));
    lenX = (lenX > 1e-5) ? (1.0 / lenX) : 0.0;
    float dirX = lD - lB;
    dir.x += dirX * w;
    lenX = clamp(abs(dirX) * lenX, 0.0, 1.0);
    lenX *= lenX;
    len += lenX * w;

    float ec = lE - lC;
    float ca = lC - lA;
    float lenY = max(abs(ec), abs(ca));
    lenY = (lenY > 1e-5) ? (1.0 / lenY) : 0.0;
    float dirY = lE - lA;
    dir.y += dirY * w;
    lenY = clamp(abs(dirY) * lenY, 0.0, 1.0);
    lenY *= lenY;
    len += lenY * w;
}

void easuTap(inout vec3 aC, inout float aW, vec2 off, vec2 dir, vec2 len, float lob, float clp, vec3 c) {
    vec2 v;
    v.x = (off.x * dir.x) + (off.y * dir.y);
    v.y = (off.x * (-dir.y)) + (off.y * dir.x);
    v *= len;
    float d2 = min(dot(v, v), clp);
    float wB = (0.4 * d2) - 1.0;
    float wA = lob * d2 - 1.0;
    wB *= wB;
    wA *= wA;
    wB = 1.5625 * wB - 0.5625;
    float w = wB * wA;
    aC += c * w;
    aW += w;
}

void main() {
    vec2 invSrc = 1.0 / max(uSrcSize, vec2(1.0));
    vec4 bounds = eyeBounds(vUv, invSrc);

    vec2 pp = vUv * uSrcSize - vec2(0.5);
    vec2 fp = floor(pp);
    pp -= fp;
    vec2 p0 = fp + vec2(0.5);

    vec3 b = sampleSrc(p0 + vec2( 0.0, -1.0), invSrc, bounds);
    vec3 c = sampleSrc(p0 + vec2( 1.0, -1.0), invSrc, bounds);
    vec3 e = sampleSrc(p0 + vec2(-1.0,  0.0), invSrc, bounds);
    vec3 f = sampleSrc(p0 + vec2( 0.0,  0.0), invSrc, bounds);
    vec3 g = sampleSrc(p0 + vec2( 1.0,  0.0), invSrc, bounds);
    vec3 h = sampleSrc(p0 + vec2( 2.0,  0.0), invSrc, bounds);
    vec3 i = sampleSrc(p0 + vec2(-1.0,  1.0), invSrc, bounds);
    vec3 j = sampleSrc(p0 + vec2( 0.0,  1.0), invSrc, bounds);
    vec3 k = sampleSrc(p0 + vec2( 1.0,  1.0), invSrc, bounds);
    vec3 l = sampleSrc(p0 + vec2( 2.0,  1.0), invSrc, bounds);
    vec3 n = sampleSrc(p0 + vec2( 0.0,  2.0), invSrc, bounds);
    vec3 o = sampleSrc(p0 + vec2( 1.0,  2.0), invSrc, bounds);

    float lb = lumaOf(b), lc = lumaOf(c);
    float le = lumaOf(e), lf = lumaOf(f), lg = lumaOf(g), lh = lumaOf(h);
    float li = lumaOf(i), lj = lumaOf(j), lk = lumaOf(k), ll = lumaOf(l);
    float ln = lumaOf(n), lo = lumaOf(o);

    vec2 dir = vec2(0.0);
    float len = 0.0;
    easuSet(dir, len, pp, true,  false, false, false, lb, le, lf, lg, lj);
    easuSet(dir, len, pp, false, true,  false, false, lc, lf, lg, lh, lk);
    easuSet(dir, len, pp, false, false, true,  false, lf, li, lj, lk, ln);
    easuSet(dir, len, pp, false, false, false, true,  lg, lj, lk, ll, lo);

    float dirR = dot(dir, dir);
    bool zro = dirR < (1.0 / 32768.0);
    dirR = zro ? 1.0 : inversesqrt(dirR);
    dir = zro ? vec2(1.0, 0.0) : (dir * dirR);

    len = len * 0.5;
    len *= len;
    float stretch = (dir.x * dir.x + dir.y * dir.y) / max(abs(dir.x), abs(dir.y));
    vec2 len2 = vec2(1.0 + (stretch - 1.0) * len, 1.0 - 0.5 * len);
    float lob = 0.5 + ((1.0 / 4.0 - 0.04) - 0.5) * len;
    float clp = 1.0 / lob;

    vec3 min4 = min(min(f, g), min(j, k));
    vec3 max4 = max(max(f, g), max(j, k));

    vec3 aC = vec3(0.0);
    float aW = 0.0;
    easuTap(aC, aW, vec2( 0.0, -1.0) - pp, dir, len2, lob, clp, b);
    easuTap(aC, aW, vec2( 1.0, -1.0) - pp, dir, len2, lob, clp, c);
    easuTap(aC, aW, vec2(-1.0,  0.0) - pp, dir, len2, lob, clp, e);
    easuTap(aC, aW, vec2( 0.0,  0.0) - pp, dir, len2, lob, clp, f);
    easuTap(aC, aW, vec2( 1.0,  0.0) - pp, dir, len2, lob, clp, g);
    easuTap(aC, aW, vec2( 2.0,  0.0) - pp, dir, len2, lob, clp, h);
    easuTap(aC, aW, vec2(-1.0,  1.0) - pp, dir, len2, lob, clp, i);
    easuTap(aC, aW, vec2( 0.0,  1.0) - pp, dir, len2, lob, clp, j);
    easuTap(aC, aW, vec2( 1.0,  1.0) - pp, dir, len2, lob, clp, k);
    easuTap(aC, aW, vec2( 2.0,  1.0) - pp, dir, len2, lob, clp, l);
    easuTap(aC, aW, vec2( 0.0,  2.0) - pp, dir, len2, lob, clp, n);
    easuTap(aC, aW, vec2( 1.0,  2.0) - pp, dir, len2, lob, clp, o);

    vec3 rgb = clamp(aC / max(aW, 1e-5), min4, max4);
    outColor = vec4(rgb, 1.0);
}
)";

        static const char* kRcasFs = R"(#version 300 es
precision highp float;

uniform sampler2D uTex;
uniform vec2 uInvSize;
uniform float uSharpness;
uniform int uStereo;

in vec2 vUv;
out vec4 outColor;

vec4 eyeBounds(vec2 uv, vec2 invSz) {
    vec2 halfPx = invSz * 0.5;
    if (uStereo == 1) {
        return (uv.x < 0.5)
            ? vec4(halfPx.x, 0.5 - halfPx.x, halfPx.y, 1.0 - halfPx.y)
            : vec4(0.5 + halfPx.x, 1.0 - halfPx.x, halfPx.y, 1.0 - halfPx.y);
    }
    if (uStereo == 2) {
        return (uv.y < 0.5)
            ? vec4(halfPx.x, 1.0 - halfPx.x, halfPx.y, 0.5 - halfPx.y)
            : vec4(halfPx.x, 1.0 - halfPx.x, 0.5 + halfPx.y, 1.0 - halfPx.y);
    }
    return vec4(halfPx.x, 1.0 - halfPx.x, halfPx.y, 1.0 - halfPx.y);
}

vec3 tap(vec2 uv, vec2 off, vec4 b) {
    return texture(uTex, clamp(uv + off, b.xz, b.yw)).rgb;
}

float lumaOf(vec3 c) {
    return c.g * 0.5 + (c.r + c.b) * 0.25;
}

void main() {
    vec4 bounds = eyeBounds(vUv, uInvSize);
    vec3 b = tap(vUv, vec2(0.0, -uInvSize.y), bounds);
    vec3 d = tap(vUv, vec2(-uInvSize.x, 0.0), bounds);
    vec3 e = tap(vUv, vec2(0.0, 0.0), bounds);
    vec3 f = tap(vUv, vec2(uInvSize.x, 0.0), bounds);
    vec3 h = tap(vUv, vec2(0.0, uInvSize.y), bounds);

    float bL = lumaOf(b);
    float dL = lumaOf(d);
    float eL = lumaOf(e);
    float fL = lumaOf(f);
    float hL = lumaOf(h);

    float nz = 0.25 * (bL + dL + fL + hL) - eL;
    float rangeL = max(max(max(bL, dL), max(eL, fL)), hL) - min(min(min(bL, dL), min(eL, fL)), hL);
    nz = clamp(abs(nz) / max(rangeL, 1e-4), 0.0, 1.0);
    nz = -0.5 * nz + 1.0;

    vec3 mn4 = min(min(b, d), min(f, h));
    vec3 mx4 = max(max(b, d), max(f, h));
    vec3 mn = min(mn4, e);
    vec3 mx = max(mx4, e);

    vec3 hitMin = mn / max(4.0 * mx4, vec3(1e-4));
    vec3 hitMax = (mx - vec3(1.0)) / min(4.0 * mn4 - vec3(4.0), vec3(-1e-4));
    vec3 lobeRGB = max(-hitMin, hitMax);
    float lobe = max(-0.1875, min(max(lobeRGB.r, max(lobeRGB.g, lobeRGB.b)), 0.0)) * uSharpness;
    lobe *= nz;

    vec3 rgb = (lobe * (b + d + f + h) + e) / (4.0 * lobe + 1.0);
    outColor = vec4(clamp(rgb, 0.0, 1.0), 1.0);
}
)";

        glGenVertexArrays(1, &vao);
        glGenTextures(1, &oesTex);
        glBindTexture(GL_TEXTURE_EXTERNAL_OES, oesTex);
        glTexParameteri(GL_TEXTURE_EXTERNAL_OES, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
        glTexParameteri(GL_TEXTURE_EXTERNAL_OES, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
        glTexParameteri(GL_TEXTURE_EXTERNAL_OES, GL_TEXTURE_WRAP_S, GL_CLAMP_TO_EDGE);
        glTexParameteri(GL_TEXTURE_EXTERNAL_OES, GL_TEXTURE_WRAP_T, GL_CLAMP_TO_EDGE);
        glBindTexture(GL_TEXTURE_EXTERNAL_OES, 0);

        progEasu = linkProgram(kVs, kEasuFs);
        progRcas = linkProgram(kVs, kRcasFs);
        if (!progEasu || !progRcas) {
            destroy();
            return false;
        }
        uEasuTex = glGetUniformLocation(progEasu, "uTex");
        uEasuTexMat = glGetUniformLocation(progEasu, "uTexMatrix");
        uEasuSrcSize = glGetUniformLocation(progEasu, "uSrcSize");
        uEasuStereo = glGetUniformLocation(progEasu, "uStereo");

        uRcasTex = glGetUniformLocation(progRcas, "uTex");
        uRcasInvSize = glGetUniformLocation(progRcas, "uInvSize");
        uRcasSharpness = glGetUniformLocation(progRcas, "uSharpness");
        uRcasStereo = glGetUniformLocation(progRcas, "uStereo");

        ready = true;
        __android_log_print(ANDROID_LOG_INFO, "PrismFSR1", "FSR1 shader compile OK oesTex=%u", oesTex);
        return true;
    }

    bool ensureIntermediate(int w, int h) {
        if (midTex != 0 && midFbo != 0 && midW == w && midH == h) return true;
        if (midFbo) {
            glDeleteFramebuffers(1, &midFbo);
            midFbo = 0;
        }
        if (midTex) {
            glDeleteTextures(1, &midTex);
            midTex = 0;
        }
        glGenTextures(1, &midTex);
        glBindTexture(GL_TEXTURE_2D, midTex);
        glTexStorage2D(GL_TEXTURE_2D, 1, GL_RGBA8, w, h);
        glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
        glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
        glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_S, GL_CLAMP_TO_EDGE);
        glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_T, GL_CLAMP_TO_EDGE);
        glBindTexture(GL_TEXTURE_2D, 0);

        glGenFramebuffers(1, &midFbo);
        glBindFramebuffer(GL_FRAMEBUFFER, midFbo);
        glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, midTex, 0);
        GLenum st = glCheckFramebufferStatus(GL_FRAMEBUFFER);
        glBindFramebuffer(GL_FRAMEBUFFER, 0);
        if (st != GL_FRAMEBUFFER_COMPLETE) {
            __android_log_print(ANDROID_LOG_ERROR, "PrismFSR1", "midFbo incomplete: 0x%x", st);
            return false;
        }
        midW = w;
        midH = h;
        return true;
    }

    void render(GLuint dstFbo, int outW, int outH, int srcW, int srcH, int stereo, float sharpness, const float texMat[16]) {
        if (!ready || outW <= 0 || outH <= 0 || srcW <= 0 || srcH <= 0) return;
        if (!ensureIntermediate(outW, outH)) return;

        glDisable(GL_BLEND);
        glDisable(GL_SCISSOR_TEST);
        glDisable(GL_DEPTH_TEST);
        glDisable(GL_CULL_FACE);
        glBindVertexArray(vao);
        glViewport(0, 0, outW, outH);

        glBindFramebuffer(GL_FRAMEBUFFER, midFbo);
        glUseProgram(progEasu);
        glActiveTexture(GL_TEXTURE0);
        glBindTexture(GL_TEXTURE_EXTERNAL_OES, oesTex);
        glUniform1i(uEasuTex, 0);
        glUniformMatrix4fv(uEasuTexMat, 1, GL_FALSE, texMat);
        glUniform2f(uEasuSrcSize, (float)srcW, (float)srcH);
        glUniform1i(uEasuStereo, stereo);
        glDrawArrays(GL_TRIANGLES, 0, 3);
        glBindTexture(GL_TEXTURE_EXTERNAL_OES, 0);

        glBindFramebuffer(GL_FRAMEBUFFER, dstFbo);
        glUseProgram(progRcas);
        glActiveTexture(GL_TEXTURE0);
        glBindTexture(GL_TEXTURE_2D, midTex);
        glUniform1i(uRcasTex, 0);
        glUniform2f(uRcasInvSize, 1.0f / (float)outW, 1.0f / (float)outH);
        float sharpScale = std::exp2(-sharpness);
        glUniform1f(uRcasSharpness, sharpScale);
        glUniform1i(uRcasStereo, stereo);
        glDrawArrays(GL_TRIANGLES, 0, 3);
        glBindTexture(GL_TEXTURE_2D, 0);

        glUseProgram(0);
        glBindVertexArray(0);
        glBindFramebuffer(GL_FRAMEBUFFER, 0);
    }

    void releaseIntermediate() {
        if (midFbo) {
            glDeleteFramebuffers(1, &midFbo);
            midFbo = 0;
        }
        if (midTex) {
            glDeleteTextures(1, &midTex);
            midTex = 0;
        }
        midW = 0;
        midH = 0;
    }

    void destroy() {
        releaseIntermediate();
        if (progEasu) { glDeleteProgram(progEasu); progEasu = 0; }
        if (progRcas) { glDeleteProgram(progRcas); progRcas = 0; }
        if (oesTex) { glDeleteTextures(1, &oesTex); oesTex = 0; }
        if (vao) { glDeleteVertexArrays(1, &vao); vao = 0; }
        ready = false;
    }
};

}
