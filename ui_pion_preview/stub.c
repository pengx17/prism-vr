#include <stdint.h>
#include <stdlib.h>
#include <string.h>

void prism_app_cmd_play(const char *r, int64_t rl, const char *p, int64_t pl, const char *t, int64_t tl, int32_t proj, int32_t stereo, double resume) {
  (void)r; (void)rl; (void)p; (void)pl; (void)t; (void)tl; (void)proj; (void)stereo; (void)resume;
}
void prism_app_cmd_list(const char *r, int64_t rl, const char *p, int64_t pl) {
  (void)r; (void)rl; (void)p; (void)pl;
}
void prism_app_cmd_action(int32_t kind, int32_t a, double b) {
  (void)kind; (void)a; (void)b;
}
int32_t prism_app_state_gen(void) { return 0; }
void prism_app_state_snapshot(double *out) { if (out) memset(out, 0, sizeof(double) * 32); }
char *prism_app_state_text(int32_t slot) { (void)slot; char *s = (char *)malloc(1); s[0] = 0; return s; }
double prism_app_pointer_x(void) { return -1.0; }
