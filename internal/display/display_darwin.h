#ifndef LANKVM_DISPLAY_DARWIN_H
#define LANKVM_DISPLAY_DARWIN_H

#include <stdbool.h>
#include <stdint.h>

typedef void (*display_frame_cb)(uint8_t *data, int len);
typedef void (*display_viewer_closed_cb)(void);

// Host: creates a real macOS CGVirtualDisplay and streams hardware-encoded H.264 Annex-B frames.
// Returns 0 on success, negative error code on failure.
int  display_host_start(int width, int height, int phys_w_mm, int phys_h_mm, int fps, display_frame_cb cb);
void display_host_stop(void);

// Viewer: opens a hardware-accelerated AVSampleBufferDisplayLayer window and renders H.264 Annex-B.
void display_viewer_open(const char *title, int width, int height, display_viewer_closed_cb on_close);
void display_viewer_push(const uint8_t *data, int len);
void display_viewer_close(void);

#endif
