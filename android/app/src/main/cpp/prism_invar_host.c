#include "prism_invar_host.h"

#include <GLES3/gl3.h>
#include <android/log.h>
#include <math.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <zlib.h>

#define LOG(...) __android_log_print(ANDROID_LOG_INFO, "PrismInvar", __VA_ARGS__)

typedef unsigned char* moonbit_bytes_t;
static inline int32_t Moonbit_array_length(const void* p) {
    (void)p;
    return 0;
}

#define MB_STREAM_TEX 4194304
#define MB_VIEW_TEX 8388608

typedef struct {
    GLuint tex;
    int32_t w;
    int32_t h;
    int32_t state;
} PrismImgSlot;

#define PRISM_MAX_IMAGES 2048
static PrismImgSlot g_imgs[PRISM_MAX_IMAGES];
static pthread_mutex_t g_img_mu = PTHREAD_MUTEX_INITIALIZER;

static GLuint image_tex(int id) {
    if (id <= 0 || id >= PRISM_MAX_IMAGES) return 0;
    return g_imgs[id].tex;
}

static void view_parts_in(int tid, int32_t start, int32_t end) {
    (void)tid;
    (void)start;
    (void)end;
}

#include "corner_sl.h"
#include "gles_render.h"

extern int32_t invar_main(void);

typedef void (*xr_frame_fn)(double, double, double, double);
typedef void (*xr_pointer_fn)(int32_t, double, double, int32_t);
typedef void (*xr_wheel_fn)(double, double, double, double, int32_t);
typedef void (*xr_key_fn)(int32_t, int32_t);
typedef void (*xr_text_fn)(int32_t, const char*, int32_t, int32_t);
typedef void (*xr_outside_fn)(int32_t, int32_t, int32_t);

static xr_frame_fn g_cb_frame = NULL;
static xr_pointer_fn g_cb_pointer = NULL;
static xr_wheel_fn g_cb_wheel = NULL;
static xr_key_fn g_cb_key = NULL;
static xr_text_fn g_cb_text = NULL;
static xr_outside_fn g_cb_outside = NULL;

static JNIEnv* g_gl_env = NULL;
static jclass g_text_cls = NULL;
static jclass g_images_cls = NULL;
static jmethodID g_m_set_atlases = NULL;
static jmethodID g_m_set_scale = NULL;
static jmethodID g_m_font_metrics = NULL;
static jmethodID g_m_shape = NULL;
static jmethodID g_m_text_key = NULL;
static jmethodID g_m_glyph = NULL;
static jmethodID g_m_glyph_put = NULL;
static jmethodID g_m_atlas_gen = NULL;
static jmethodID g_m_text_flush = NULL;
static jmethodID g_m_text_reset = NULL;
static jmethodID g_m_img_load = NULL;
static jmethodID g_m_img_free = NULL;
static jmethodID g_m_img_pump = NULL;
static jmethodID g_m_img_reset = NULL;

static jdoubleArray g_shape_buf = NULL;
static int32_t g_shape_buf_cap = 0;
static jdoubleArray g_small_buf = NULL;

static volatile int g_frame_wanted = 1;
static int g_presented_this_tick = 0;
static int g_has_presented_once = 0;
static int g_initialized = 0;
static double g_pointer_x = -1.0;

double prism_app_pointer_x(void) {
    return g_pointer_x;
}

static pthread_mutex_t g_snap_mu = PTHREAD_MUTEX_INITIALIZER;
static int32_t g_snap_gen = 1;
static double g_snap_vals[PRISM_SCALAR_COUNT];
#define PRISM_TEXT_SLOTS 20
static char* g_snap_texts[PRISM_TEXT_SLOTS];

#define PRISM_CMD_CAP 32
static pthread_mutex_t g_cmd_mu = PTHREAD_MUTEX_INITIALIZER;
static PrismUiCmd g_cmd_ring[PRISM_CMD_CAP];
static int g_cmd_head = 0;
static int g_cmd_tail = 0;

static pthread_mutex_t g_shot_mu = PTHREAD_MUTEX_INITIALIZER;
static char g_shot_path[512];
static volatile int g_shot_pending = 0;

static jstring utf8_to_jstring(JNIEnv* env, const char* bytes, int64_t len) {
    if (!bytes || len <= 0) {
        jchar empty = 0;
        return (*env)->NewString(env, &empty, 0);
    }
    size_t cap = (size_t)len + 2;
    jchar stack_buf[256];
    jchar* u16 = cap <= 256 ? stack_buf : (jchar*)malloc(cap * sizeof(jchar));
    size_t out_n = 0;
    const unsigned char* s = (const unsigned char*)bytes;
    int64_t i = 0;
    while (i < len) {
        uint32_t cp = 0;
        unsigned char c = s[i];
        if (c < 0x80) {
            cp = c;
            i += 1;
        } else if ((c & 0xE0) == 0xC0 && i + 1 < len) {
            cp = ((uint32_t)(c & 0x1F) << 6) | (uint32_t)(s[i + 1] & 0x3F);
            i += 2;
        } else if ((c & 0xF0) == 0xE0 && i + 2 < len) {
            cp = ((uint32_t)(c & 0x0F) << 12) | ((uint32_t)(s[i + 1] & 0x3F) << 6) | (uint32_t)(s[i + 2] & 0x3F);
            i += 3;
        } else if ((c & 0xF8) == 0xF0 && i + 3 < len) {
            cp = ((uint32_t)(c & 0x07) << 18) | ((uint32_t)(s[i + 1] & 0x3F) << 12) |
                 ((uint32_t)(s[i + 2] & 0x3F) << 6) | (uint32_t)(s[i + 3] & 0x3F);
            i += 4;
        } else {
            cp = 0xFFFD;
            i += 1;
        }
        if (cp <= 0xFFFF) {
            u16[out_n++] = (jchar)cp;
        } else {
            cp -= 0x10000;
            u16[out_n++] = (jchar)(0xD800 + (cp >> 10));
            u16[out_n++] = (jchar)(0xDC00 + (cp & 0x3FF));
        }
    }
    jstring js = (*env)->NewString(env, u16, (jsize)out_n);
    if (u16 != stack_buf) free(u16);
    return js;
}

static void push_cmd(const PrismUiCmd* cmd) {
    pthread_mutex_lock(&g_cmd_mu);
    int next = (g_cmd_head + 1) % PRISM_CMD_CAP;
    if (next != g_cmd_tail) {
        g_cmd_ring[g_cmd_head] = *cmd;
        g_cmd_head = next;
    }
    pthread_mutex_unlock(&g_cmd_mu);
}

static void copy_slice(char* dst, size_t dst_cap, const char* src, int64_t len) {
    if (!dst || dst_cap == 0) return;
    if (!src || len <= 0) {
        dst[0] = '\0';
        return;
    }
    size_t n = (size_t)len;
    if (n >= dst_cap) n = dst_cap - 1;
    memcpy(dst, src, n);
    dst[n] = '\0';
}

static void wake_now_cb(void) {
    g_frame_wanted = 1;
}

void prism_host_run(void* frame, void* pointer, void* wheel, void* key, void* text) {
    g_cb_frame = (xr_frame_fn)frame;
    g_cb_pointer = (xr_pointer_fn)pointer;
    g_cb_wheel = (xr_wheel_fn)wheel;
    g_cb_key = (xr_key_fn)key;
    g_cb_text = (xr_text_fn)text;
    g_frame_wanted = 1;
}

double prism_host_now(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (double)ts.tv_sec * 1000.0 + (double)ts.tv_nsec * 1e-6;
}

double prism_host_wall_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return (double)ts.tv_sec * 1000.0 + (double)ts.tv_nsec * 1e-6;
}

void prism_host_request_frame(void) {
    g_frame_wanted = 1;
}

void* prism_host_wake_now_ptr(void) {
    return (void*)wake_now_cb;
}

void prism_host_present(const double* buf, int32_t count, double r, double g, double b) {
    if (g_gl_env && g_text_cls && g_m_text_flush) {
        (*g_gl_env)->CallStaticVoidMethod(g_gl_env, g_text_cls, g_m_text_flush);
    }
    gl_present(buf, count, r, g, b);
    g_presented_this_tick = 1;
    g_has_presented_once = 1;
}

void prism_host_render_dirty(double x, double y, double w, double h) {
    gl_dirty_add(x, y, w, h);
}

void prism_host_glass_light_angle(double rad) {
    gl_set_glass_light_angle(rad);
}

int32_t prism_host_groups_here(void) {
    return mb_host_groups_here();
}

void prism_host_group_set(int32_t id, const double* inst, const double* moves, int32_t n) {
    mb_host_group_set(id, (double*)inst, (double*)moves, n);
}

void prism_host_group_drop(int32_t id) {
    mb_host_group_drop(id);
}

void prism_host_font_metrics(double size, int32_t weight, int32_t style, double* out) {
    if (!g_gl_env || !g_text_cls || !g_m_font_metrics || !g_small_buf) return;
    (*g_gl_env)->CallStaticVoidMethod(g_gl_env, g_text_cls, g_m_font_metrics, size, weight, style, g_small_buf);
    (*g_gl_env)->GetDoubleArrayRegion(g_gl_env, g_small_buf, 0, 6, out);
}

int32_t prism_host_shape(const char* text, int64_t len, double size, int32_t weight, int32_t style, double* out, int32_t cap) {
    if (!g_gl_env || !g_text_cls || !g_m_shape || cap <= 0) return 0;
    if (!g_shape_buf || g_shape_buf_cap < cap) {
        if (g_shape_buf) (*g_gl_env)->DeleteGlobalRef(g_gl_env, g_shape_buf);
        jdoubleArray local = (*g_gl_env)->NewDoubleArray(g_gl_env, cap);
        g_shape_buf = (jdoubleArray)(*g_gl_env)->NewGlobalRef(g_gl_env, local);
        (*g_gl_env)->DeleteLocalRef(g_gl_env, local);
        g_shape_buf_cap = cap;
    }
    jstring js = utf8_to_jstring(g_gl_env, text, len);
    jint n = (*g_gl_env)->CallStaticIntMethod(g_gl_env, g_text_cls, g_m_shape, js, size, weight, style, g_shape_buf);
    (*g_gl_env)->DeleteLocalRef(g_gl_env, js);
    int32_t elems = n * 4;
    if (elems > cap) elems = cap;
    if (elems > 0) {
        (*g_gl_env)->GetDoubleArrayRegion(g_gl_env, g_shape_buf, 0, elems, out);
    }
    return n;
}

int32_t prism_host_text_key(const char* text, int64_t len, double size, int32_t weight, int32_t style) {
    if (!g_gl_env || !g_text_cls || !g_m_text_key) return 0;
    jstring js = utf8_to_jstring(g_gl_env, text, len);
    jint k = (*g_gl_env)->CallStaticIntMethod(g_gl_env, g_text_cls, g_m_text_key, js, size, weight, style);
    (*g_gl_env)->DeleteLocalRef(g_gl_env, js);
    return k;
}

void prism_host_glyph(int32_t key, double* out) {
    if (!g_gl_env || !g_text_cls || !g_m_glyph || !g_small_buf) return;
    (*g_gl_env)->CallStaticVoidMethod(g_gl_env, g_text_cls, g_m_glyph, key, g_small_buf);
    (*g_gl_env)->GetDoubleArrayRegion(g_gl_env, g_small_buf, 0, 7, out);
}

void prism_host_glyph_put(int32_t key, int32_t x, int32_t y) {
    if (!g_gl_env || !g_text_cls || !g_m_glyph_put) return;
    (*g_gl_env)->CallStaticVoidMethod(g_gl_env, g_text_cls, g_m_glyph_put, key, x, y);
}

int32_t prism_host_atlas_size(int32_t colour) {
    return colour ? MB_ATLAS_COLOR : MB_ATLAS;
}

int32_t prism_host_atlas_generation(void) {
    if (!g_gl_env || !g_text_cls || !g_m_atlas_gen) return 1;
    return (*g_gl_env)->CallStaticIntMethod(g_gl_env, g_text_cls, g_m_atlas_gen);
}

int32_t prism_host_image_load(const char* src, int64_t len, int32_t max_px) {
    if (!g_gl_env || !g_images_cls || !g_m_img_load || !src || len <= 0) return 0;
    jstring js = utf8_to_jstring(g_gl_env, src, len);
    jint id = (*g_gl_env)->CallStaticIntMethod(g_gl_env, g_images_cls, g_m_img_load, js, max_px);
    (*g_gl_env)->DeleteLocalRef(g_gl_env, js);
    if (id > 0 && id < PRISM_MAX_IMAGES) {
        pthread_mutex_lock(&g_img_mu);
        g_imgs[id].tex = 0;
        g_imgs[id].w = 0;
        g_imgs[id].h = 0;
        g_imgs[id].state = 0;
        pthread_mutex_unlock(&g_img_mu);
    }
    return id;
}

int32_t prism_host_image_info(int32_t id, double* out) {
    if (id <= 0 || id >= PRISM_MAX_IMAGES) return -1;
    pthread_mutex_lock(&g_img_mu);
    PrismImgSlot s = g_imgs[id];
    pthread_mutex_unlock(&g_img_mu);
    if (out) {
        out[0] = (double)s.w;
        out[1] = (double)s.h;
        out[2] = (double)s.w;
        out[3] = (double)s.h;
    }
    return s.state;
}

void prism_host_image_free(int32_t id) {
    if (id <= 0 || id >= PRISM_MAX_IMAGES) return;
    pthread_mutex_lock(&g_img_mu);
    g_imgs[id].tex = 0;
    g_imgs[id].w = 0;
    g_imgs[id].h = 0;
    g_imgs[id].state = 0;
    pthread_mutex_unlock(&g_img_mu);
    if (g_gl_env && g_images_cls && g_m_img_free) {
        (*g_gl_env)->CallStaticVoidMethod(g_gl_env, g_images_cls, g_m_img_free, id);
    }
}

int32_t prism_host_set_outside(void* fn) {
    g_cb_outside = (xr_outside_fn)fn;
    return 1;
}

void prism_host_log(const char* s, int64_t len) {
    if (!s || len <= 0) return;
    LOG("%.*s", (int)len, s);
}

void prism_app_cmd_play(
    const char* root, int64_t root_len,
    const char* path, int64_t path_len,
    const char* title, int64_t title_len,
    int32_t proj, int32_t stereo, double resume_sec) {
    PrismUiCmd cmd;
    memset(&cmd, 0, sizeof(cmd));
    cmd.kind = PRISM_CMD_PLAY;
    cmd.a = proj * 16 + stereo;
    cmd.b = resume_sec;
    copy_slice(cmd.root, sizeof(cmd.root), root, root_len);
    copy_slice(cmd.path, sizeof(cmd.path), path, path_len);
    copy_slice(cmd.title, sizeof(cmd.title), title, title_len);
    push_cmd(&cmd);
}

void prism_app_cmd_list(const char* root, int64_t root_len, const char* path, int64_t path_len) {
    PrismUiCmd cmd;
    memset(&cmd, 0, sizeof(cmd));
    cmd.kind = PRISM_CMD_LIST;
    copy_slice(cmd.root, sizeof(cmd.root), root, root_len);
    copy_slice(cmd.path, sizeof(cmd.path), path, path_len);
    push_cmd(&cmd);
}

void prism_app_cmd_action(int32_t kind, int32_t a, double b) {
    PrismUiCmd cmd;
    memset(&cmd, 0, sizeof(cmd));
    cmd.kind = kind;
    cmd.a = a;
    cmd.b = b;
    push_cmd(&cmd);
}

int32_t prism_app_state_gen(void) {
    pthread_mutex_lock(&g_snap_mu);
    int32_t g = g_snap_gen;
    pthread_mutex_unlock(&g_snap_mu);
    return g;
}

void prism_app_state_snapshot(double* out) {
    pthread_mutex_lock(&g_snap_mu);
    memcpy(out, g_snap_vals, sizeof(g_snap_vals));
    pthread_mutex_unlock(&g_snap_mu);
}

char* prism_app_state_text(int32_t slot) {
    if (slot < 0 || slot >= PRISM_TEXT_SLOTS) return strdup("");
    pthread_mutex_lock(&g_snap_mu);
    const char* s = g_snap_texts[slot] ? g_snap_texts[slot] : "";
    char* copy = strdup(s);
    pthread_mutex_unlock(&g_snap_mu);
    return copy;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_PrismImages_nativeImageQueued(JNIEnv* env, jclass cls) {
    (void)env;
    (void)cls;
    g_frame_wanted = 1;
}

JNIEXPORT void JNICALL Java_dev_pengx_prismvr_PrismImages_nativeImageReady(
    JNIEnv* env, jclass cls, jint id, jint glTex, jint w, jint h, jint ok) {
    (void)env;
    (void)cls;
    if (id > 0 && id < PRISM_MAX_IMAGES) {
        pthread_mutex_lock(&g_img_mu);
        g_imgs[id].tex = ok ? (GLuint)glTex : 0;
        g_imgs[id].w = w;
        g_imgs[id].h = h;
        g_imgs[id].state = ok ? 1 : -1;
        pthread_mutex_unlock(&g_img_mu);
        if (g_cb_outside) {
            g_cb_outside(1, id, ok ? 1 : -1);
        }
        g_frame_wanted = 1;
    }
}

int prism_invar_preload_classes(JNIEnv* env) {
    if (g_text_cls && g_images_cls) return 1;
    jclass tc = (*env)->FindClass(env, "dev/pengx/prismvr/PrismText");
    jclass ic = (*env)->FindClass(env, "dev/pengx/prismvr/PrismImages");
    if (!tc || !ic) {
        LOG("Failed to find PrismText or PrismImages class");
        return 0;
    }
    g_text_cls = (jclass)(*env)->NewGlobalRef(env, tc);
    g_images_cls = (jclass)(*env)->NewGlobalRef(env, ic);
    (*env)->DeleteLocalRef(env, tc);
    (*env)->DeleteLocalRef(env, ic);

    g_m_set_atlases = (*env)->GetStaticMethodID(env, g_text_cls, "setAtlases", "(II)V");
    g_m_set_scale = (*env)->GetStaticMethodID(env, g_text_cls, "setScale", "(F)V");
    g_m_font_metrics = (*env)->GetStaticMethodID(env, g_text_cls, "fontMetrics", "(DII[D)V");
    g_m_shape = (*env)->GetStaticMethodID(env, g_text_cls, "shape", "(Ljava/lang/String;DII[D)I");
    g_m_text_key = (*env)->GetStaticMethodID(env, g_text_cls, "textKey", "(Ljava/lang/String;DII)I");
    g_m_glyph = (*env)->GetStaticMethodID(env, g_text_cls, "glyph", "(I[D)V");
    g_m_glyph_put = (*env)->GetStaticMethodID(env, g_text_cls, "glyphPut", "(III)V");
    g_m_atlas_gen = (*env)->GetStaticMethodID(env, g_text_cls, "atlasGeneration", "()I");
    g_m_text_flush = (*env)->GetStaticMethodID(env, g_text_cls, "flush", "()V");
    g_m_text_reset = (*env)->GetStaticMethodID(env, g_text_cls, "reset", "()V");

    g_m_img_load = (*env)->GetStaticMethodID(env, g_images_cls, "load", "(Ljava/lang/String;I)I");
    g_m_img_free = (*env)->GetStaticMethodID(env, g_images_cls, "free", "(I)V");
    g_m_img_pump = (*env)->GetStaticMethodID(env, g_images_cls, "pump", "()Z");
    g_m_img_reset = (*env)->GetStaticMethodID(env, g_images_cls, "resetAll", "()V");

    jdoubleArray sb = (*env)->NewDoubleArray(env, 8);
    g_small_buf = (jdoubleArray)(*env)->NewGlobalRef(env, sb);
    (*env)->DeleteLocalRef(env, sb);
    return 1;
}

int prism_invar_init(JNIEnv* env, jobject activity) {
    (void)activity;
    g_gl_env = env;
    if (!g_text_cls || !g_images_cls) {
        if (!prism_invar_preload_classes(env)) return 0;
    }

    gl_setup();
    (*env)->CallStaticVoidMethod(env, g_text_cls, g_m_set_atlases, (jint)atlas, (jint)catlas);
    (*env)->CallStaticVoidMethod(env, g_text_cls, g_m_set_scale, (jfloat)1.5f);
    (*env)->CallStaticVoidMethod(env, g_text_cls, g_m_text_reset);
    (*env)->CallStaticVoidMethod(env, g_images_cls, g_m_img_reset);

    if (!g_initialized) {
        g_initialized = 1;
        invar_main();
    }
    g_frame_wanted = 1;
    g_has_presented_once = 0;
    return 1;
}

void prism_invar_shutdown(void) {
    mb_render_trim();
    g_has_presented_once = 0;
    g_frame_wanted = 1;
}

int prism_invar_needs_render(void) {
    return g_frame_wanted || !g_has_presented_once || gl_adaptive_settling();
}

void prism_invar_mark_dirty(void) {
    g_frame_wanted = 1;
}

int prism_invar_render_into(JNIEnv* env, GLuint fbo, int px_w, int px_h, double scale, double now_ms) {
    g_gl_env = env;
    jboolean images_active = JNI_FALSE;
    if (g_images_cls && g_m_img_pump) {
        images_active = (*env)->CallStaticBooleanMethod(env, g_images_cls, g_m_img_pump);
    }

    target_fb = fbo;
    fb_w = px_w;
    fb_h = px_h;
    cur_scale = scale;
    cur_w = (double)px_w / scale;
    cur_h = (double)px_h / scale;
    over_other = 1;

    g_presented_this_tick = 0;
    if (g_cb_frame) {
        g_frame_wanted = 0;
        g_cb_frame(cur_w, cur_h, cur_scale, now_ms);
    }
    if (images_active) {
        g_frame_wanted = 1;
    }
    if (!g_presented_this_tick) {
        if (gl_adaptive_settling()) {
            gl_adaptive_step();
        } else if (kept_count > 0) {
            draw_kept();
        } else {
            glBindFramebuffer(GL_FRAMEBUFFER, fbo);
            glViewport(0, 0, px_w, px_h);
            glClearColor(0.0f, 0.0f, 0.0f, 0.0f);
            glClear(GL_COLOR_BUFFER_BIT);
        }
    }
    if (g_shot_pending) {
        char path_copy[512];
        pthread_mutex_lock(&g_shot_mu);
        strncpy(path_copy, g_shot_path, sizeof(path_copy) - 1);
        path_copy[sizeof(path_copy) - 1] = '\0';
        g_shot_pending = 0;
        pthread_mutex_unlock(&g_shot_mu);
        if (path_copy[0] != '\0') {
            int ok = gl_png(path_copy, fbo);
            LOG("ui shot %s ok=%d", path_copy, ok);
        }
    }
    return 1;
}

void prism_invar_request_shot(const char* path) {
    if (!path || !path[0]) return;
    pthread_mutex_lock(&g_shot_mu);
    strncpy(g_shot_path, path, sizeof(g_shot_path) - 1);
    g_shot_path[sizeof(g_shot_path) - 1] = '\0';
    g_shot_pending = 1;
    pthread_mutex_unlock(&g_shot_mu);
    g_frame_wanted = 1;
}

int prism_invar_shot_pending(void) {
    return g_shot_pending;
}

void prism_invar_pointer(int32_t kind, double x, double y, int32_t button) {
    g_pointer_x = (kind == 3) ? -1.0 : x;
    if (g_cb_pointer) {
        g_cb_pointer(kind, x, y, button);
        g_frame_wanted = 1;
    }
}

void prism_invar_wheel(double x, double y, double dx, double dy, int32_t phase) {
    if (g_cb_wheel) {
        g_cb_wheel(x, y, dx, dy, phase);
        g_frame_wanted = 1;
    }
}

void prism_invar_set_snapshot_scalars(const double vals[PRISM_SCALAR_COUNT]) {
    pthread_mutex_lock(&g_snap_mu);
    memcpy(g_snap_vals, vals, sizeof(g_snap_vals));
    pthread_mutex_unlock(&g_snap_mu);
}

void prism_invar_set_snapshot_text(int32_t slot, const char* utf8) {
    if (slot < 0 || slot >= PRISM_TEXT_SLOTS) return;
    char* copy = strdup(utf8 ? utf8 : "");
    pthread_mutex_lock(&g_snap_mu);
    free(g_snap_texts[slot]);
    g_snap_texts[slot] = copy;
    pthread_mutex_unlock(&g_snap_mu);
}

void prism_invar_commit_snapshot(void) {
    pthread_mutex_lock(&g_snap_mu);
    g_snap_gen++;
    pthread_mutex_unlock(&g_snap_mu);
    g_frame_wanted = 1;
}

int prism_invar_pop_cmd(PrismUiCmd* out) {
    int ok = 0;
    pthread_mutex_lock(&g_cmd_mu);
    if (g_cmd_tail != g_cmd_head) {
        *out = g_cmd_ring[g_cmd_tail];
        g_cmd_tail = (g_cmd_tail + 1) % PRISM_CMD_CAP;
        ok = 1;
    }
    pthread_mutex_unlock(&g_cmd_mu);
    return ok;
}
