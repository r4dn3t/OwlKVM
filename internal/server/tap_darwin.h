#ifndef LANKVM_TAP_DARWIN_H
#define LANKVM_TAP_DARWIN_H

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

// Callback returns true if the event should be suppressed on macOS (e.g. controlling remote Linux/Pi).
typedef bool (*tap_event_cb)(int kind, uint16_t code, int32_t value, int32_t dx, int32_t dy);

int  tap_start(tap_event_cb cb);
void tap_set_grabbed(bool grabbed);
void tap_stop(void);

#endif
