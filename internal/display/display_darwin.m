//go:build darwin

#import "display_darwin.h"
#import <AppKit/AppKit.h>
#import <AVFoundation/AVFoundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <IOKit/pwr_mgt/IOPMLib.h>
#import <IOSurface/IOSurface.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <VideoToolbox/VideoToolbox.h>
#import <objc/message.h>
#import <objc/runtime.h>
#import <string.h>

// ============================================================================
// PART 1: macOS Virtual Display Host (CGVirtualDisplay + VideoToolbox H.264)
// ============================================================================

static id g_virtualDisplay = nil;
static SCStream *g_scStream = nil;
static id g_scDelegate = nil;
static VTCompressionSessionRef g_encSession = NULL;
static dispatch_queue_t g_capQueue = nil;
static display_frame_cb g_frameCB = NULL;
static int64_t g_frameIndex = 0;
static int g_captureFPS = 60;

@interface OwlScreenOutput : NSObject <SCStreamOutput>
@end

@implementation OwlScreenOutput
- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type {
    (void)stream;
    if (type != SCStreamOutputTypeScreen || !sampleBuffer || !CMSampleBufferDataIsReady(sampleBuffer) || !g_encSession) {
        return;
    }
    CVImageBufferRef imgBuf = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!imgBuf) return;
    CMTime pts = CMTimeMake(g_frameIndex++, g_captureFPS > 0 ? g_captureFPS : 60);
    VTCompressionSessionEncodeFrame(g_encSession, imgBuf, pts, kCMTimeInvalid, NULL, NULL, NULL);
}
@end

static void vt_output_callback(void *outputCallbackRefCon,
                               void *sourceFrameRefCon,
                               OSStatus status,
                               VTEncodeInfoFlags infoFlags,
                               CMSampleBufferRef sampleBuffer) {
    (void)outputCallbackRefCon;
    (void)sourceFrameRefCon;
    (void)infoFlags;
    if (status != noErr || !sampleBuffer || !CMSampleBufferDataIsReady(sampleBuffer)) {
        return;
    }
    display_frame_cb cb = g_frameCB;
    if (!cb) return;

    // Check if keyframe
    bool isKeyframe = false;
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (attachments && CFArrayGetCount(attachments) > 0) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
        CFBooleanRef notSync = (CFBooleanRef)CFDictionaryGetValue(dict, kCMSampleAttachmentKey_NotSync);
        isKeyframe = (notSync == NULL || !CFBooleanGetValue(notSync));
    }

    NSMutableData *annexB = [NSMutableData dataWithCapacity:65536];
    static const uint8_t startCode[4] = {0x00, 0x00, 0x00, 0x01};

    if (isKeyframe) {
        CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sampleBuffer);
        if (fmt) {
            size_t spsLen = 0, ppsLen = 0;
            const uint8_t *sps = NULL, *pps = NULL;
            if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 0, &sps, &spsLen, NULL, NULL) == noErr && sps && spsLen > 0) {
                [annexB appendBytes:startCode length:4];
                [annexB appendBytes:sps length:spsLen];
            }
            if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 1, &pps, &ppsLen, NULL, NULL) == noErr && pps && ppsLen > 0) {
                [annexB appendBytes:startCode length:4];
                [annexB appendBytes:pps length:ppsLen];
            }
        }
    }

    CMBlockBufferRef dataBuf = CMSampleBufferGetDataBuffer(sampleBuffer);
    if (!dataBuf) return;

    size_t totalLen = 0;
    char *dataPtr = NULL;
    if (CMBlockBufferGetDataPointer(dataBuf, 0, NULL, &totalLen, &dataPtr) != kCMBlockBufferNoErr || !dataPtr) {
        return;
    }

    size_t offset = 0;
    while (offset + 4 <= totalLen) {
        uint32_t nalLen = 0;
        memcpy(&nalLen, dataPtr + offset, 4);
        nalLen = CFSwapInt32BigToHost(nalLen);
        offset += 4;
        if (nalLen == 0 || offset + nalLen > totalLen) break;
        [annexB appendBytes:startCode length:4];
        [annexB appendBytes:dataPtr + offset length:nalLen];
        offset += nalLen;
    }

    if (annexB.length > 0) {
        // Append H.264 Access Unit Delimiter (AUD) so downstream parsers (h264parse)
        // immediately flush this frame to the GPU decoder with 0-frame buffering lag.
        static const uint8_t audNal[6] = {0x00, 0x00, 0x00, 0x01, 0x09, 0xF0};
        [annexB appendBytes:audNal length:sizeof(audNal)];
        cb((uint8_t *)annexB.mutableBytes, (int)annexB.length);
    }
}

static id create_virtual_display(int width, int height, int phys_w_mm, int phys_h_mm, int fps, CGDirectDisplayID *outDisplayID) {
    Class descCls = NSClassFromString(@"CGVirtualDisplayDescriptor");
    Class dispCls = NSClassFromString(@"CGVirtualDisplay");
    Class settingsCls = NSClassFromString(@"CGVirtualDisplaySettings");
    Class modeCls = NSClassFromString(@"CGVirtualDisplayMode");
    if (!descCls || !dispCls || !settingsCls || !modeCls) {
        return nil;
    }

    if (phys_w_mm <= 0 || phys_h_mm <= 0) {
        phys_h_mm = 310;
        phys_w_mm = (int)((double)phys_h_mm * ((double)width / (double)height));
    }

    id desc = [[descCls alloc] init];
    [desc setValue:@"OwlKVM Extended Display" forKey:@"name"];
    [desc setValue:@(width) forKey:@"maxPixelsWide"];
    [desc setValue:@(height) forKey:@"maxPixelsHigh"];
    [desc setValue:[NSValue valueWithSize:NSMakeSize((CGFloat)phys_w_mm, (CGFloat)phys_h_mm)] forKey:@"sizeInMillimeters"];
    [desc setValue:@(0x1337) forKey:@"vendorID"];
    [desc setValue:@(0x0042) forKey:@"productID"];
    [desc setValue:@(1) forKey:@"serialNum"];
    dispatch_queue_t q = dispatch_queue_create("com.owlkvm.vdisp", DISPATCH_QUEUE_SERIAL);
    [desc setValue:q forKey:@"queue"];

    SEL initDescSel = NSSelectorFromString(@"initWithDescriptor:");
    if (![dispCls instancesRespondToSelector:initDescSel]) {
        return nil;
    }
    id disp = ((id (*)(id, SEL, id))objc_msgSend)([dispCls alloc], initDescSel, desc);
    if (!disp) {
        return nil;
    }

    SEL initModeSel = NSSelectorFromString(@"initWithWidth:height:refreshRate:");
    NSMutableArray *modes = [NSMutableArray array];
    // Primary native resolution mode first (macOS treats index 0 as Default!)
    id nativeMode = ((id (*)(id, SEL, NSUInteger, NSUInteger, double))objc_msgSend)(
        [modeCls alloc], initModeSel, (NSUInteger)width, (NSUInteger)height, (double)fps);
    if (nativeMode) [modes addObject:nativeMode];

    // Add proportional scaled modes matching the exact monitor aspect ratio
    double scales[] = {0.85, 0.75};
    for (int i = 0; i < 2; i++) {
        int sw = ((int)(width * scales[i])) & ~1;
        int sh = ((int)(height * scales[i])) & ~1;
        if (sw >= 1280 && sh >= 720) {
            id sm = ((id (*)(id, SEL, NSUInteger, NSUInteger, double))objc_msgSend)(
                [modeCls alloc], initModeSel, (NSUInteger)sw, (NSUInteger)sh, (double)fps);
            if (sm) [modes addObject:sm];
        }
    }

    id settings = [[settingsCls alloc] init];
    [settings setValue:@(1) forKey:@"hiDPI"];
    [settings setValue:modes forKey:@"modes"];

    SEL applySel = NSSelectorFromString(@"applySettings:");
    ((BOOL (*)(id, SEL, id))objc_msgSend)(disp, applySel, settings);

    NSNumber *didNum = [disp valueForKey:@"displayID"];
    if (outDisplayID && didNum) {
        *outDisplayID = (CGDirectDisplayID)[didNum unsignedIntValue];
    }
    return disp;
}

int display_host_start(int width, int height, int phys_w_mm, int phys_h_mm, int fps, display_frame_cb cb) {
    display_host_stop();
    if (width <= 0) width = 1920;
    if (height <= 0) height = 1080;
    if (fps <= 0) fps = 60;
    g_frameCB = cb;
    g_frameIndex = 0;

    @autoreleasepool {
        CGDirectDisplayID displayID = 0;
        g_virtualDisplay = create_virtual_display(width, height, phys_w_mm, phys_h_mm, fps, &displayID);
        if (!g_virtualDisplay || displayID == 0) {
            return -1;
        }

        // Create hardware VideoToolbox H.264 encoder with Apple's Low-Latency Rate Control
        // (same zero-buffer mode used by Sidecar/AirPlay for smooth Wi-Fi streaming).
        CFMutableDictionaryRef encSpec = CFDictionaryCreateMutable(
            kCFAllocatorDefault, 1, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        CFDictionarySetValue(encSpec, kVTVideoEncoderSpecification_EnableLowLatencyRateControl, kCFBooleanTrue);

        OSStatus st = VTCompressionSessionCreate(
            kCFAllocatorDefault,
            width,
            height,
            kCMVideoCodecType_H264,
            encSpec,
            NULL,
            NULL,
            vt_output_callback,
            NULL,
            &g_encSession
        );
        CFRelease(encSpec);
        if (st != noErr || !g_encSession) {
            display_host_stop();
            return -2;
        }

        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_ProfileLevel, kVTProfileLevel_H264_High_AutoLevel);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);

        int maxDelay = 0;
        CFNumberRef delayRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &maxDelay);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_MaxFrameDelayCount, delayRef);
        CFRelease(delayRef);

        CFNumberRef fpsRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &fps);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_ExpectedFrameRate, fpsRef);
        CFRelease(fpsRef);

        // Longer GOP (4s) reduces giant IDR bursts over Wi-Fi since TCP is lossless
        int keyInterval = fps * 4;
        CFNumberRef keyRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &keyInterval);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_MaxKeyFrameInterval, keyRef);
        CFRelease(keyRef);

        // Scale Wi-Fi bitrate cleanly to pixel count (8 Mbps @ 1080p, 11 Mbps @ 1440p, 13 Mbps @ 3440x1440)
        long pixels = (long)width * (long)height;
        int bitrate = 8000000;
        if (pixels > 4000000) {
            bitrate = 13000000;
        } else if (pixels > 2500000) {
            bitrate = 11000000;
        }
        CFNumberRef brRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberIntType, &bitrate);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_AverageBitRate, brRef);
        CFRelease(brRef);

        // Hard DataRateLimits cap prevents multi-hundred-KB keyframe bursts from choking Wi-Fi
        int64_t byteLimit = (int64_t)(bitrate / 8) * 5 / 4; // 1.25x average per second
        double durationSec = 1.0;
        CFNumberRef byteLimitRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt64Type, &byteLimit);
        CFNumberRef durRef = CFNumberCreate(kCFAllocatorDefault, kCFNumberDoubleType, &durationSec);
        const void *limitsVals[2] = { byteLimitRef, durRef };
        CFArrayRef limitsArr = CFArrayCreate(kCFAllocatorDefault, limitsVals, 2, &kCFTypeArrayCallBacks);
        VTSessionSetProperty(g_encSession, kVTCompressionPropertyKey_DataRateLimits, limitsArr);
        CFRelease(limitsArr);
        CFRelease(byteLimitRef);
        CFRelease(durRef);

        VTCompressionSessionPrepareToEncodeFrames(g_encSession);

        // Give WindowServer a brief moment to register the new virtual display
        usleep(350000);
        g_captureFPS = fps;
        g_capQueue = dispatch_queue_create("com.owlkvm.capture", DISPATCH_QUEUE_SERIAL);

        // Locate the new virtual display via ScreenCaptureKit and start SCStream
        __block SCDisplay *targetDisplay = nil;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *content, NSError *err) {
            if (!err && content) {
                for (SCDisplay *d in content.displays) {
                    if (d.displayID == displayID) {
                        targetDisplay = d;
                        break;
                    }
                }
            }
            dispatch_semaphore_signal(sem);
        }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC));
        if (!targetDisplay) {
            display_host_stop();
            return -3;
        }

        SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:targetDisplay excludingWindows:@[]];
        SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
        cfg.width = (size_t)width;
        cfg.height = (size_t)height;
        cfg.minimumFrameInterval = CMTimeMake(1, fps);
        // Capture directly in native NV12 (420v) — 2.7x less memory bandwidth & zero BGRA->NV12 conversion!
        cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
        cfg.showsCursor = YES;
        cfg.queueDepth = 2;

        g_scDelegate = [[OwlScreenOutput alloc] init];
        g_scStream = [[SCStream alloc] initWithFilter:filter configuration:cfg delegate:nil];
        NSError *addErr = nil;
        if (![g_scStream addStreamOutput:g_scDelegate type:SCStreamOutputTypeScreen sampleHandlerQueue:g_capQueue error:&addErr]) {
            display_host_stop();
            return -4;
        }

        __block BOOL started = NO;
        dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
        [g_scStream startCaptureWithCompletionHandler:^(NSError *err) {
            started = (err == nil);
            dispatch_semaphore_signal(startSem);
        }];
        dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC));
        if (!started) {
            display_host_stop();
            return -5;
        }
        return 0;
    }
}

void display_host_stop(void) {
    g_frameCB = NULL;
    if (g_scStream) {
        SCStream *s = g_scStream;
        g_scStream = nil;
        [s stopCaptureWithCompletionHandler:^(NSError *err) { (void)err; }];
    }
    g_scDelegate = nil;
    if (g_encSession) {
        VTCompressionSessionInvalidate(g_encSession);
        CFRelease(g_encSession);
        g_encSession = NULL;
    }
    g_virtualDisplay = nil;
    g_capQueue = nil;
}

// ============================================================================
// PART 2: macOS Hardware H.264 Viewer (AVSampleBufferDisplayLayer)
// ============================================================================

static NSWindow *g_viewerWin = nil;
static AVSampleBufferDisplayLayer *g_videoLayer = nil;
static CMVideoFormatDescriptionRef g_fmtDesc = NULL;
static NSData *g_spsData = nil;
static NSData *g_ppsData = nil;
static display_viewer_closed_cb g_viewerCloseCB = NULL;
static IOPMAssertionID g_viewerSleepAssert = 0;

@interface OwlViewerDelegate : NSObject <NSWindowDelegate>
@end

@implementation OwlViewerDelegate
- (void)windowWillClose:(NSNotification *)notification {
    (void)notification;
    if (g_viewerCloseCB) {
        g_viewerCloseCB();
    }
}
@end

static OwlViewerDelegate *g_viewerDelegate = nil;

void display_viewer_open(const char *title, int width, int height, display_viewer_closed_cb on_close) {
    NSString *winTitle = title ? [NSString stringWithUTF8String:title] : @"OwlKVM Extended Display";
    g_viewerCloseCB = on_close;
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!g_viewerWin) {
            NSRect frame = NSMakeRect(0, 0, width > 0 ? width : 1280, height > 0 ? height : 720);
            NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskResizable | NSWindowStyleMaskMiniaturizable;
            g_viewerWin = [[NSWindow alloc] initWithContentRect:frame
                                                      styleMask:style
                                                        backing:NSBackingStoreBuffered
                                                          defer:NO];
            g_viewerWin.releasedWhenClosed = NO;
            g_viewerWin.backgroundColor = [NSColor blackColor];
            g_viewerWin.collectionBehavior = NSWindowCollectionBehaviorFullScreenPrimary;
            g_viewerDelegate = [[OwlViewerDelegate alloc] init];
            g_viewerWin.delegate = g_viewerDelegate;

            NSView *cv = g_viewerWin.contentView;
            cv.wantsLayer = YES;
            g_videoLayer = [[AVSampleBufferDisplayLayer alloc] init];
            g_videoLayer.frame = cv.bounds;
            g_videoLayer.autoresizingMask = kCALayerWidthSizable | kCALayerHeightSizable;
            g_videoLayer.videoGravity = AVLayerVideoGravityResizeAspect;
            g_videoLayer.backgroundColor = CGColorGetConstantColor(kCGColorBlack);
            [cv.layer addSublayer:g_videoLayer];
            [g_viewerWin center];
        }
        g_viewerWin.title = winTitle;
        if (g_viewerSleepAssert == 0) {
            IOPMAssertionCreateWithName(
                kIOPMAssertionTypePreventUserIdleDisplaySleep,
                kIOPMAssertionLevelOn,
                CFSTR("OwlKVM Extended Display Active"),
                &g_viewerSleepAssert);
        }
        [NSApp activateIgnoringOtherApps:YES];
        [g_viewerWin makeKeyAndOrderFront:nil];
    });
}

static void push_avcc_nal(const uint8_t *nal, size_t len) {
    if (!g_fmtDesc || !g_videoLayer || len == 0) return;

    uint32_t beLen = CFSwapInt32HostToBig((uint32_t)len);
    size_t total = 4 + len;
    uint8_t *buf = (uint8_t *)malloc(total);
    if (!buf) return;
    memcpy(buf, &beLen, 4);
    memcpy(buf + 4, nal, len);

    CMBlockBufferRef bb = NULL;
    if (CMBlockBufferCreateWithMemoryBlock(kCFAllocatorDefault, buf, total, kCFAllocatorMalloc, NULL, 0, total, 0, &bb) != kCMBlockBufferNoErr || !bb) {
        free(buf);
        return;
    }

    CMSampleBufferRef sb = NULL;
    size_t sampleSize = total;
    if (CMSampleBufferCreateReady(kCFAllocatorDefault, bb, g_fmtDesc, 1, 0, NULL, 1, &sampleSize, &sb) == noErr && sb) {
        CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sb, true);
        if (attachments && CFArrayGetCount(attachments) > 0) {
            CFMutableDictionaryRef dict = (CFMutableDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
            CFDictionarySetValue(dict, kCMSampleAttachmentKey_DisplayImmediately, kCFBooleanTrue);
        }
        dispatch_async(dispatch_get_main_queue(), ^{
            if (g_videoLayer) {
                if (g_videoLayer.status == AVQueuedSampleBufferRenderingStatusFailed) {
                    [g_videoLayer flush];
                }
                [g_videoLayer enqueueSampleBuffer:sb];
            }
            CFRelease(sb);
        });
    }
    CFRelease(bb);
}

void display_viewer_push(const uint8_t *data, int len) {
    if (!data || len < 5) return;
    // Parse Annex-B start codes (00 00 00 01 or 00 00 01)
    int i = 0;
    while (i < len) {
        int scLen = 0;
        if (i + 4 <= len && data[i] == 0 && data[i+1] == 0 && data[i+2] == 0 && data[i+3] == 1) {
            scLen = 4;
        } else if (i + 3 <= len && data[i] == 0 && data[i+1] == 0 && data[i+2] == 1) {
            scLen = 3;
        } else {
            i++;
            continue;
        }
        int nalStart = i + scLen;
        int j = nalStart;
        while (j < len) {
            if ((j + 4 <= len && data[j] == 0 && data[j+1] == 0 && data[j+2] == 0 && data[j+3] == 1) ||
                (j + 3 <= len && data[j] == 0 && data[j+1] == 0 && data[j+2] == 1)) {
                break;
            }
            j++;
        }
        size_t nalLen = (size_t)(j - nalStart);
        if (nalLen > 0) {
            uint8_t nalType = data[nalStart] & 0x1F;
            if (nalType == 7) { // SPS
                g_spsData = [NSData dataWithBytes:data + nalStart length:nalLen];
            } else if (nalType == 8) { // PPS
                g_ppsData = [NSData dataWithBytes:data + nalStart length:nalLen];
                if (g_spsData && g_ppsData) {
                    const uint8_t *ps[2] = { (const uint8_t *)g_spsData.bytes, (const uint8_t *)g_ppsData.bytes };
                    size_t psSizes[2] = { g_spsData.length, g_ppsData.length };
                    if (g_fmtDesc) {
                        CFRelease(g_fmtDesc);
                        g_fmtDesc = NULL;
                    }
                    CMVideoFormatDescriptionCreateFromH264ParameterSets(kCFAllocatorDefault, 2, ps, psSizes, 4, &g_fmtDesc);
                }
            } else if (nalType == 5 || nalType == 1) { // IDR or slice
                push_avcc_nal(data + nalStart, nalLen);
            }
        }
        i = j;
    }
}

void display_viewer_close(void) {
    g_viewerCloseCB = NULL;
    dispatch_async(dispatch_get_main_queue(), ^{
        if (g_videoLayer) {
            [g_videoLayer flushAndRemoveImage];
        }
        if (g_viewerWin) {
            [g_viewerWin orderOut:nil];
        }
        if (g_fmtDesc) {
            CFRelease(g_fmtDesc);
            g_fmtDesc = NULL;
        }
        if (g_viewerSleepAssert != 0) {
            IOPMAssertionRelease(g_viewerSleepAssert);
            g_viewerSleepAssert = 0;
        }
        g_spsData = nil;
        g_ppsData = nil;
    });
}
