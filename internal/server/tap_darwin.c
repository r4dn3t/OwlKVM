//go:build darwin

#include "tap_darwin.h"
#include <CoreGraphics/CoreGraphics.h>
#include <ApplicationServices/ApplicationServices.h>
#include <pthread.h>
#include <stdatomic.h>

static tap_event_cb g_tap_cb = NULL;
static CFMachPortRef g_tap_port = NULL;
static CFRunLoopRef g_tap_loop = NULL;
static pthread_t g_tap_thread;
static atomic_bool g_tap_running = false;
static atomic_bool g_tap_grabbed = false;
static pthread_mutex_t g_start_mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t g_start_cv = PTHREAD_COND_INITIALIZER;
static int g_start_result = -99;

static CGEventRef tap_callback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *refcon) {
    (void)proxy;
    (void)refcon;

    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        if (g_tap_port) {
            CGEventTapEnable(g_tap_port, true);
        }
        return event;
    }
    if (!g_tap_cb) {
        return event;
    }

    bool suppress = false;
    switch (type) {
        case kCGEventKeyDown: {
            uint16_t vk = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
            int32_t rep = (int32_t)CGEventGetIntegerValueField(event, kCGKeyboardEventAutorepeat);
            suppress = g_tap_cb(TAP_EV_KEY_DOWN, vk, rep ? 2 : 1, 0, 0, 0, 0);
            break;
        }
        case kCGEventKeyUp: {
            uint16_t vk = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
            suppress = g_tap_cb(TAP_EV_KEY_UP, vk, 0, 0, 0, 0, 0);
            break;
        }
        case kCGEventFlagsChanged: {
            uint16_t vk = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
            CGEventFlags flags = CGEventGetFlags(event);
            suppress = g_tap_cb(TAP_EV_FLAGS, vk, (int32_t)(flags & 0xFFFFFFFF), 0, 0, 0, 0);
            break;
        }
        case kCGEventMouseMoved:
        case kCGEventLeftMouseDragged:
        case kCGEventRightMouseDragged:
        case kCGEventOtherMouseDragged: {
            int32_t dx = (int32_t)CGEventGetIntegerValueField(event, kCGMouseEventDeltaX);
            int32_t dy = (int32_t)CGEventGetIntegerValueField(event, kCGMouseEventDeltaY);
            CGPoint loc = CGEventGetLocation(event);
            if (dx != 0 || dy != 0) {
                suppress = g_tap_cb(TAP_EV_MOUSE_MOVE, 0, 0, dx, dy, loc.x, loc.y);
            } else {
                suppress = atomic_load(&g_tap_grabbed);
            }
            break;
        }
        case kCGEventLeftMouseDown:
            suppress = g_tap_cb(TAP_EV_MOUSE_BTN, 272, 1, 0, 0, 0, 0);
            break;
        case kCGEventLeftMouseUp:
            suppress = g_tap_cb(TAP_EV_MOUSE_BTN, 272, 0, 0, 0, 0, 0);
            break;
        case kCGEventRightMouseDown:
            suppress = g_tap_cb(TAP_EV_MOUSE_BTN, 273, 1, 0, 0, 0, 0);
            break;
        case kCGEventRightMouseUp:
            suppress = g_tap_cb(TAP_EV_MOUSE_BTN, 273, 0, 0, 0, 0, 0);
            break;
        case kCGEventOtherMouseDown:
        case kCGEventOtherMouseUp: {
            int32_t btn = (int32_t)CGEventGetIntegerValueField(event, kCGMouseEventButtonNumber);
            uint16_t linuxBtn = 274; // BTN_MIDDLE
            if (btn == 3) linuxBtn = 275;
            else if (btn == 4) linuxBtn = 276;
            int32_t val = (type == kCGEventOtherMouseDown) ? 1 : 0;
            suppress = g_tap_cb(TAP_EV_MOUSE_BTN, linuxBtn, val, 0, 0, 0, 0);
            break;
        }
        case kCGEventScrollWheel: {
            int32_t dy = (int32_t)CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis1);
            int32_t dx = (int32_t)CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis2);
            suppress = g_tap_cb(TAP_EV_SCROLL, 0, 0, dx, dy, 0, 0);
            break;
        }
        default:
            break;
    }
    return suppress ? NULL : event;
}

static void *tap_thread_main(void *arg) {
    (void)arg;
    CGEventMask mask =
        CGEventMaskBit(kCGEventKeyDown) |
        CGEventMaskBit(kCGEventKeyUp) |
        CGEventMaskBit(kCGEventFlagsChanged) |
        CGEventMaskBit(kCGEventMouseMoved) |
        CGEventMaskBit(kCGEventLeftMouseDown) |
        CGEventMaskBit(kCGEventLeftMouseUp) |
        CGEventMaskBit(kCGEventRightMouseDown) |
        CGEventMaskBit(kCGEventRightMouseUp) |
        CGEventMaskBit(kCGEventOtherMouseDown) |
        CGEventMaskBit(kCGEventOtherMouseUp) |
        CGEventMaskBit(kCGEventLeftMouseDragged) |
        CGEventMaskBit(kCGEventRightMouseDragged) |
        CGEventMaskBit(kCGEventOtherMouseDragged) |
        CGEventMaskBit(kCGEventScrollWheel);

    CFMachPortRef port = CGEventTapCreate(
        kCGHIDEventTap,
        kCGHeadInsertEventTap,
        kCGEventTapOptionDefault,
        mask,
        tap_callback,
        NULL
    );

    pthread_mutex_lock(&g_start_mu);
    if (!port) {
        g_start_result = -1;
        pthread_cond_signal(&g_start_cv);
        pthread_mutex_unlock(&g_start_mu);
        return NULL;
    }
    g_tap_port = port;
    g_tap_loop = CFRunLoopGetCurrent();
    CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, port, 0);
    CFRunLoopAddSource(g_tap_loop, src, kCFRunLoopCommonModes);
    CGEventTapEnable(port, true);
    atomic_store(&g_tap_running, true);
    g_start_result = 0;
    pthread_cond_signal(&g_start_cv);
    pthread_mutex_unlock(&g_start_mu);

    CFRunLoopRun();

    CGAssociateMouseAndMouseCursorPosition(true);
    CGEventTapEnable(port, false);
    CFRunLoopRemoveSource(g_tap_loop, src, kCFRunLoopCommonModes);
    CFRelease(src);
    CFRelease(port);
    g_tap_port = NULL;
    g_tap_loop = NULL;
    atomic_store(&g_tap_running, false);
    return NULL;
}

int tap_start(tap_event_cb cb) {
    if (atomic_load(&g_tap_running)) {
        return 0;
    }
    g_tap_cb = cb;
    pthread_mutex_lock(&g_start_mu);
    g_start_result = -99;
    if (pthread_create(&g_tap_thread, NULL, tap_thread_main, NULL) != 0) {
        pthread_mutex_unlock(&g_start_mu);
        return -2;
    }
    while (g_start_result == -99) {
        pthread_cond_wait(&g_start_cv, &g_start_mu);
    }
    int res = g_start_result;
    pthread_mutex_unlock(&g_start_mu);
    return res;
}

void tap_set_grabbed(bool grabbed) {
    atomic_store(&g_tap_grabbed, grabbed);
    CGAssociateMouseAndMouseCursorPosition(!grabbed);
}

void tap_stop(void) {
    atomic_store(&g_tap_grabbed, false);
    CGAssociateMouseAndMouseCursorPosition(true);
    if (g_tap_loop) {
        CFRunLoopStop(g_tap_loop);
    }
    if (atomic_load(&g_tap_running)) {
        pthread_join(g_tap_thread, NULL);
    }
}

int tap_get_displays(tap_display_rect *out, int max_count) {
    CGDirectDisplayID ids[16];
    uint32_t count = 0;
    if (CGGetActiveDisplayList(16, ids, &count) != kCGErrorSuccess || count == 0) {
        return 0;
    }
    CGDirectDisplayID mainID = CGMainDisplayID();
    int n = (int)count;
    if (n > max_count) n = max_count;
    for (int i = 0; i < n; i++) {
        CGRect r = CGDisplayBounds(ids[i]);
        out[i].x = (int)r.origin.x;
        out[i].y = (int)r.origin.y;
        out[i].width = (int)r.size.width;
        out[i].height = (int)r.size.height;
        out[i].primary = (ids[i] == mainID);
    }
    return n;
}

void tap_warp_cursor(double norm_x, double norm_y) {
    CGDirectDisplayID ids[16];
    uint32_t count = 0;
    if (CGGetActiveDisplayList(16, ids, &count) != kCGErrorSuccess || count == 0) {
        return;
    }
    CGRect u = CGDisplayBounds(ids[0]);
    for (uint32_t i = 1; i < count; i++) {
        u = CGRectUnion(u, CGDisplayBounds(ids[i]));
    }
    double x = CGRectGetMinX(u) + norm_x;
    double y = CGRectGetMinY(u) + norm_y;
    if (x < CGRectGetMinX(u)) x = CGRectGetMinX(u);
    if (x > CGRectGetMaxX(u) - 1) x = CGRectGetMaxX(u) - 1;
    if (y < CGRectGetMinY(u)) y = CGRectGetMinY(u);
    if (y > CGRectGetMaxY(u) - 1) y = CGRectGetMaxY(u) - 1;
    CGWarpMouseCursorPosition(CGPointMake(x, y));
}
