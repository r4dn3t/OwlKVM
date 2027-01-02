//go:build darwin

#include "cg_darwin.h"
#include <CoreGraphics/CoreGraphics.h>
#include <ApplicationServices/ApplicationServices.h>
#include <IOKit/pwr_mgt/IOPMLib.h>
#include <dlfcn.h>
#include <sys/time.h>

static CGEventSourceRef g_event_source = NULL;
static CGEventSourceRef get_event_source(void) {
    if (!g_event_source) {
        g_event_source = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
    }
    return g_event_source;
}

static double g_pos_x = 0.0;
static double g_pos_y = 0.0;
static bool g_pos_valid = false;
static int64_t g_last_move_ms = 0;

static CGRect g_displays[16];
static uint32_t g_display_count = 0;
static CGRect g_union_rect;

static int64_t now_ms(void) {
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return (int64_t)tv.tv_sec * 1000LL + (int64_t)tv.tv_usec / 1000LL;
}

static CGPoint current_cursor_pos(void) {
    CGEventRef ev = CGEventCreate(NULL);
    CGPoint pt = CGEventGetLocation(ev);
    CFRelease(ev);
    return pt;
}

static void refresh_displays(void) {
    CGDirectDisplayID ids[16];
    uint32_t count = 0;
    if (CGGetActiveDisplayList(16, ids, &count) != kCGErrorSuccess || count == 0) {
        g_display_count = 0;
        return;
    }
    CGRect u = CGRectNull;
    for (uint32_t i = 0; i < count; i++) {
        g_displays[i] = CGDisplayBounds(ids[i]);
        u = CGRectUnion(u, g_displays[i]);
    }
    g_display_count = count;
    g_union_rect = u;
}

static CGPoint clamp_to_displays(CGPoint pt) {
    if (g_display_count == 0) {
        return pt;
    }
    for (uint32_t i = 0; i < g_display_count; i++) {
        if (CGRectContainsPoint(g_displays[i], pt)) {
            return pt;
        }
    }
    // Project onto the nearest actual display rect so differing display heights
    // (e.g. 1800x1169 Built-in next to 3440x1440 Extended) never trap the cursor in dead corners.
    double bestDist = 1e30;
    CGPoint bestPt = pt;
    for (uint32_t i = 0; i < g_display_count; i++) {
        CGRect r = g_displays[i];
        double cx = pt.x;
        double cy = pt.y;
        if (cx < CGRectGetMinX(r)) cx = CGRectGetMinX(r);
        if (cx > CGRectGetMaxX(r) - 1) cx = CGRectGetMaxX(r) - 1;
        if (cy < CGRectGetMinY(r)) cy = CGRectGetMinY(r);
        if (cy > CGRectGetMaxY(r) - 1) cy = CGRectGetMaxY(r) - 1;
        double dx = pt.x - cx;
        double dy = pt.y - cy;
        double d = dx * dx + dy * dy;
        if (d < bestDist) {
            bestDist = d;
            bestPt = CGPointMake(cx, cy);
        }
    }
    return bestPt;
}

void cg_sync_cursor(void) {
    CGPoint pt = current_cursor_pos();
    g_pos_x = pt.x;
    g_pos_y = pt.y;
    g_pos_valid = true;
    g_last_move_ms = now_ms();
    refresh_displays();
}

int cg_get_displays(cg_display_rect *out, int max_count) {
    refresh_displays();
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

void cg_warp_cursor(double norm_x, double norm_y) {
    refresh_displays();
    double ox = g_display_count > 0 ? CGRectGetMinX(g_union_rect) : 0.0;
    double oy = g_display_count > 0 ? CGRectGetMinY(g_union_rect) : 0.0;
    CGPoint pt = clamp_to_displays(CGPointMake(ox + norm_x, oy + norm_y));
    g_pos_x = pt.x;
    g_pos_y = pt.y;
    g_pos_valid = true;
    g_last_move_ms = now_ms();
    CGWarpMouseCursorPosition(pt);
}

bool cg_is_accessibility_trusted(void) {
    return AXIsProcessTrusted();
}

bool cg_prompt_accessibility(void) {
    const void *keys[] = { kAXTrustedCheckOptionPrompt };
    const void *values[] = { kCFBooleanTrue };
    CFDictionaryRef opts = CFDictionaryCreate(
        kCFAllocatorDefault, keys, values, 1,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks
    );
    bool trusted = AXIsProcessTrustedWithOptions(opts);
    if (opts) CFRelease(opts);
    return trusted;
}

void cg_declare_user_activity(void) {
    static IOPMAssertionID assertionID = 0;
    IOPMAssertionDeclareUserActivity(CFSTR("lankvm remote input"), kIOPMUserActiveLocal, &assertionID);
}

bool cg_lock_screen(void) {
    typedef void (*sac_lock_fn)(void);
    void *handle = dlopen("/System/Library/PrivateFrameworks/login.framework/Versions/Current/login", RTLD_LAZY);
    if (!handle) {
        return false;
    }
    sac_lock_fn fn = (sac_lock_fn)dlsym(handle, "SACLockScreenImmediate");
    if (!fn) {
        dlclose(handle);
        return false;
    }
    fn();
    return true;
}

int cg_mouse_move(double dx, double dy, uint32_t buttons_mask, uint64_t flags, double *out_norm_x, double *out_norm_y) {
    int64_t t = now_ms();
    // Re-sync from macOS if first move or idle > 250ms (e.g., user touched trackpad).
    if (!g_pos_valid || (t - g_last_move_ms) > 250) {
        cg_sync_cursor();
    }
    g_last_move_ms = t;

    CGPoint raw = CGPointMake(g_pos_x + dx, g_pos_y + dy);
    int hit_edge = 0;
    if (g_display_count > 0) {
        // Only trigger an edge-cross when pushing past the TRUE OUTER boundary of the
        // combined display union (so moving between Built-in & Extended Display across
        // an internal notch never fires a false edge-cross, while pushing past the outer
        // edge of either display smoothly exits to the neighboring computer!).
        double minX = CGRectGetMinX(g_union_rect);
        double maxX = CGRectGetMaxX(g_union_rect);
        double minY = CGRectGetMinY(g_union_rect);
        double maxY = CGRectGetMaxY(g_union_rect);
        if (raw.x < minX && dx < 0) {
            hit_edge = 1; // left
        } else if (raw.x >= maxX && dx > 0) {
            hit_edge = 2; // right
        } else if (raw.y < minY && dy < 0) {
            hit_edge = 3; // top
        } else if (raw.y >= maxY && dy > 0) {
            hit_edge = 4; // bottom
        }
    }

    CGPoint pt = clamp_to_displays(raw);
    g_pos_x = pt.x;
    g_pos_y = pt.y;

    if (out_norm_x && out_norm_y) {
        double ox = g_display_count > 0 ? CGRectGetMinX(g_union_rect) : 0.0;
        double oy = g_display_count > 0 ? CGRectGetMinY(g_union_rect) : 0.0;
        *out_norm_x = pt.x - ox;
        *out_norm_y = pt.y - oy;
    }

    CGEventType evType = kCGEventMouseMoved;
    CGMouseButton btn = kCGMouseButtonLeft;
    if (buttons_mask & (1u << 0)) {
        evType = kCGEventLeftMouseDragged;
        btn = kCGMouseButtonLeft;
    } else if (buttons_mask & (1u << 1)) {
        evType = kCGEventRightMouseDragged;
        btn = kCGMouseButtonRight;
    } else if (buttons_mask & (1u << 2)) {
        evType = kCGEventOtherMouseDragged;
        btn = kCGMouseButtonCenter;
    }

    CGEventRef ev = CGEventCreateMouseEvent(get_event_source(), evType, pt, btn);
    if (!ev) return hit_edge;
    CGEventSetIntegerValueField(ev, kCGMouseEventDeltaX, (int64_t)dx);
    CGEventSetIntegerValueField(ev, kCGMouseEventDeltaY, (int64_t)dy);
    CGEventSetFlags(ev, (CGEventFlags)flags);
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
    return hit_edge;
}

void cg_mouse_button(int button, bool down, int click_count, uint64_t flags) {
    int64_t t = now_ms();
    if (!g_pos_valid || (t - g_last_move_ms) > 250) {
        cg_sync_cursor();
    }
    CGPoint pt = CGPointMake(g_pos_x, g_pos_y);

    CGEventType evType;
    CGMouseButton cgBtn;

    switch (button) {
        case 0: // Left
            evType = down ? kCGEventLeftMouseDown : kCGEventLeftMouseUp;
            cgBtn = kCGMouseButtonLeft;
            break;
        case 1: // Right
            evType = down ? kCGEventRightMouseDown : kCGEventRightMouseUp;
            cgBtn = kCGMouseButtonRight;
            break;
        default: // Middle (2) or side buttons (3, 4)
            evType = down ? kCGEventOtherMouseDown : kCGEventOtherMouseUp;
            cgBtn = (CGMouseButton)button;
            break;
    }

    CGEventRef ev = CGEventCreateMouseEvent(get_event_source(), evType, pt, cgBtn);
    if (!ev) return;
    CGEventSetIntegerValueField(ev, kCGMouseEventClickState, click_count > 0 ? click_count : 1);
    if (button >= 2) {
        CGEventSetIntegerValueField(ev, kCGMouseEventButtonNumber, button);
    }
    CGEventSetFlags(ev, (CGEventFlags)flags);
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}

void cg_mouse_scroll(int32_t dy, int32_t dx, uint64_t flags) {
    CGEventRef ev = CGEventCreateScrollWheelEvent(get_event_source(), kCGScrollEventUnitLine, 2, dy, dx);
    if (!ev) return;
    CGEventSetFlags(ev, (CGEventFlags)flags);
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}

void cg_key_event(uint16_t keycode, bool down, uint64_t flags) {
    CGEventRef ev = CGEventCreateKeyboardEvent(get_event_source(), (CGKeyCode)keycode, down);
    if (!ev) return;
    CGEventSetFlags(ev, (CGEventFlags)flags);
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}

void cg_flags_changed(uint16_t keycode, uint64_t flags) {
    CGEventRef ev = CGEventCreateKeyboardEvent(get_event_source(), (CGKeyCode)keycode, true);
    if (!ev) return;
    CGEventSetType(ev, kCGEventFlagsChanged);
    CGEventSetFlags(ev, (CGEventFlags)flags);
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}
