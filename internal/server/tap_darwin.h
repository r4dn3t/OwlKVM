#ifndef OWLKVM_TAP_DARWIN_H
#define OWLKVM_TAP_DARWIN_H

#include <stdbool.h>
#include <stdint.h>

enum {
    TAP_EV_KEY_DOWN    = 1,
    TAP_EV_KEY_UP      = 2,
    TAP_EV_FLAGS       = 3,
    TAP_EV_MOUSE_MOVE  = 4,
    TAP_EV_MOUSE_BTN   = 5,
    TAP_EV_SCROLL      = 6
};

typedef struct {
    int x;
    int y;
    int width;
    int height;
    bool primary;
} tap_display_rect;

// Callback returns true if the event should be suppressed on macOS (e.g. controlling remote Mac/Linux/Pi).
typedef bool (*tap_event_cb)(int kind, uint16_t code, int32_t value, int32_t dx, int32_t dy, double cx, double cy);

int  tap_start(tap_event_cb cb);
void tap_set_grabbed(bool grabbed);
void tap_stop(void);
int  tap_get_displays(tap_display_rect *out, int max_count);
void tap_warp_cursor(double norm_x, double norm_y);

#endif
