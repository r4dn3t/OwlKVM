#ifndef LANKVM_CG_DARWIN_H
#define LANKVM_CG_DARWIN_H

#include <stdbool.h>
#include <stdint.h>

typedef struct {
    int x;
    int y;
    int width;
    int height;
    bool primary;
} cg_display_rect;

bool cg_is_accessibility_trusted(void);
bool cg_prompt_accessibility(void);
void cg_declare_user_activity(void);
bool cg_lock_screen(void);
void cg_sync_cursor(void);
int  cg_get_displays(cg_display_rect *out, int max_count);
void cg_warp_cursor(double norm_x, double norm_y);
int  cg_mouse_move(double dx, double dy, uint32_t buttons_mask, uint64_t flags, double *out_norm_x, double *out_norm_y);
void cg_mouse_button(int button, bool down, int click_count, uint64_t flags);
void cg_mouse_scroll(int32_t dy, int32_t dx, uint64_t flags);
void cg_key_event(uint16_t keycode, bool down, uint64_t flags);
void cg_flags_changed(uint16_t keycode, uint64_t flags);

#endif
