//go:build darwin

#import "pasteboard_darwin.h"
#import <AppKit/AppKit.h>
#import <stdlib.h>
#import <string.h>

static int copy_nsdata(NSData *data, uint8_t **out_data, size_t *out_len) {
    if (!data || data.length == 0) {
        return 0;
    }
    uint8_t *buf = (uint8_t *)malloc(data.length);
    if (!buf) {
        return 0;
    }
    memcpy(buf, data.bytes, data.length);
    *out_data = buf;
    *out_len = (size_t)data.length;
    return 1;
}

int pb_read(uint8_t **out_data, size_t *out_len) {
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) return 0;

        // Prefer PNG image if present (screenshots, copied images)
        NSData *png = [pb dataForType:NSPasteboardTypePNG];
        if (png && png.length > 0) {
            if (copy_nsdata(png, out_data, out_len)) {
                return 2;
            }
        }

        // Convert TIFF image (macOS Preview/Screenshot often puts TIFF) to PNG
        NSData *tiff = [pb dataForType:NSPasteboardTypeTIFF];
        if (tiff && tiff.length > 0) {
            NSBitmapImageRep *rep = [NSBitmapImageRep imageRepWithData:tiff];
            if (rep) {
                NSData *converted = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                if (converted && converted.length > 0 && copy_nsdata(converted, out_data, out_len)) {
                    return 2;
                }
            }
        }

        // Fallback to UTF-8 plain text
        NSString *str = [pb stringForType:NSPasteboardTypeString];
        if (str && str.length > 0) {
            NSData *utf8 = [str dataUsingEncoding:NSUTF8StringEncoding];
            if (copy_nsdata(utf8, out_data, out_len)) {
                return 1;
            }
        }
        return 0;
    }
}

int pb_write_text(const uint8_t *data, size_t len) {
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) return -1;
        NSString *str = [[NSString alloc] initWithBytes:data length:len encoding:NSUTF8StringEncoding];
        if (!str) return -2;
        [pb clearContents];
        return [pb setString:str forType:NSPasteboardTypeString] ? 0 : -3;
    }
}

int pb_write_png(const uint8_t *data, size_t len) {
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) return -1;
        NSData *nsd = [NSData dataWithBytes:data length:len];
        if (!nsd) return -2;
        [pb clearContents];
        return [pb setData:nsd forType:NSPasteboardTypePNG] ? 0 : -3;
    }
}
