#pragma once

#include <GLES3/gl3.h>
#include <jni.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    int32_t kind;
    int32_t a;
    double b;
    char root[128];
    char path[512];
    char title[512];
} PrismUiCmd;

#define PRISM_CMD_PLAY 100
#define PRISM_CMD_LIST 101

int prism_invar_preload_classes(JNIEnv* env);
int prism_invar_init(JNIEnv* env, jobject activity);
void prism_invar_shutdown(void);

int prism_invar_needs_render(void);
void prism_invar_mark_dirty(void);
int prism_invar_render_into(JNIEnv* env, GLuint fbo, int px_w, int px_h, double scale, double now_ms);

void prism_invar_pointer(int32_t kind, double x, double y, int32_t button);
void prism_invar_wheel(double x, double y, double dx, double dy, int32_t phase);

#define PRISM_SCALAR_COUNT 32

void prism_invar_set_snapshot_scalars(const double vals[PRISM_SCALAR_COUNT]);
void prism_invar_set_snapshot_text(int32_t slot, const char* utf8);
void prism_invar_commit_snapshot(void);

int prism_invar_pop_cmd(PrismUiCmd* out);
void prism_invar_request_shot(const char* path);
int prism_invar_shot_pending(void);

#ifdef __cplusplus
}
#endif
