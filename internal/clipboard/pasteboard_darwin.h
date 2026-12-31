#ifndef LANKVM_PASTEBOARD_DARWIN_H
#define LANKVM_PASTEBOARD_DARWIN_H

#include <stddef.h>
#include <stdint.h>

// Reads clipboard: returns 1 for UTF-8 text, 2 for PNG image, 0 if empty/unsupported.
// Caller must free(*out_data) when return > 0.
int pb_read(uint8_t **out_data, size_t *out_len);

// Writes UTF-8 text or PNG image to macOS general pasteboard. Returns 0 on success.
int pb_write_text(const uint8_t *data, size_t len);
int pb_write_png(const uint8_t *data, size_t len);

#endif
