//go:build darwin

#import "gaze_darwin.h"
#import <AVFoundation/AVFoundation.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <Foundation/Foundation.h>
#import <Vision/Vision.h>
#import <os/lock.h>
#import <sys/time.h>

static int64_t now_ms(void) {
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return (int64_t)tv.tv_sec * 1000LL + (int64_t)tv.tv_usec / 1000LL;
}

static bool region_center(VNFaceLandmarkRegion2D *reg, double *cx, double *cy) {
    if (!reg || reg.pointCount < 1) {
        return false;
    }
    const CGPoint *pts = reg.normalizedPoints;
    double sx = 0.0, sy = 0.0;
    for (NSUInteger i = 0; i < reg.pointCount; i++) {
        sx += (double)pts[i].x;
        sy += (double)pts[i].y;
    }
    *cx = sx / (double)reg.pointCount;
    *cy = sy / (double)reg.pointCount;
    return true;
}

static bool compute_eye_pupil_offset(VNFaceLandmarkRegion2D *eye, VNFaceLandmarkRegion2D *pupil, double *ox, double *oy) {
    if (!eye || !pupil || eye.pointCount < 2 || pupil.pointCount < 1) {
        return false;
    }
    const CGPoint *pts = eye.normalizedPoints;
    CGFloat minX = pts[0].x, maxX = pts[0].x;
    CGFloat minY = pts[0].y, maxY = pts[0].y;
    for (NSUInteger i = 1; i < eye.pointCount; i++) {
        if (pts[i].x < minX) minX = pts[i].x;
        if (pts[i].x > maxX) maxX = pts[i].x;
        if (pts[i].y < minY) minY = pts[i].y;
        if (pts[i].y > maxY) maxY = pts[i].y;
    }
    CGFloat w = maxX - minX;
    CGFloat h = maxY - minY;
    if (w < 1e-4 || h < 1e-4) {
        return false;
    }
    CGPoint p = pupil.normalizedPoints[0];
    CGFloat cx = (minX + maxX) * 0.5;
    CGFloat cy = (minY + maxY) * 0.5;
    // Normalize into roughly [-1, 1] relative to eye center
    *ox = (double)((p.x - cx) / (w * 0.5));
    *oy = (double)((p.y - cy) / (h * 0.5));
    return true;
}

@interface LanKVMGazeCapture : NSObject <AVCaptureVideoDataOutputSampleBufferDelegate>
@property (nonatomic, strong) AVCaptureSession *session;
@property (nonatomic, strong) dispatch_queue_t queue;
@property (nonatomic, assign) int64_t minIntervalMs;
@property (nonatomic, assign) int64_t lastProcessedMs;
@end

static LanKVMGazeCapture *g_capture = nil;
static os_unfair_lock g_lock = OS_UNFAIR_LOCK_INIT;
static GazeSample g_sample = {0};

// Face recognition (on-device Vision feature prints)
static NSArray<VNFeaturePrintObservation *> *g_enrolledPrints = nil;
static double g_matchThreshold = 0.72;
static int64_t g_lastMatchMs = 0;
static bool g_lastOwnerMatched = false;
static double g_lastFaceDistance = 9.99;

static BOOL g_enrolling = NO;
static int g_enrollTarget = 0;
static NSMutableArray<VNFeaturePrintObservation *> *g_enrollBuf = nil;
static int64_t g_lastEnrollCaptureMs = 0;

@implementation LanKVMGazeCapture

- (void)captureOutput:(AVCaptureOutput *)output
didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer
       fromConnection:(AVCaptureConnection *)connection {
    (void)output;
    (void)connection;

    int64_t t = now_ms();
    if (t - self.lastProcessedMs < self.minIntervalMs) {
        return;
    }
    self.lastProcessedMs = t;

    CVPixelBufferRef pixelBuffer = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!pixelBuffer) {
        return;
    }

    @autoreleasepool {
        VNDetectFaceLandmarksRequest *req = [[VNDetectFaceLandmarksRequest alloc] init];
        VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCVPixelBuffer:pixelBuffer
                                                                                   orientation:kCGImagePropertyOrientationUpMirrored
                                                                                       options:@{}];
        NSError *err = nil;
        if (![handler performRequests:@[req] error:&err]) {
            return;
        }

        GazeSample s;
        s.face_found = false;
        s.yaw = 0.0;
        s.pitch = 0.0;
        s.pupil_x = 0.0;
        s.pupil_y = 0.0;
        s.face_enrolled = false;
        s.owner_matched = false;
        s.face_distance = 9.99;
        s.timestamp_ms = t;

        NSArray<VNFaceObservation *> *results = req.results;
        if (results.count > 0) {
            // Pick the largest (closest) face
            VNFaceObservation *best = results[0];
            CGFloat bestArea = best.boundingBox.size.width * best.boundingBox.size.height;
            for (NSUInteger i = 1; i < results.count; i++) {
                VNFaceObservation *cand = results[i];
                CGFloat area = cand.boundingBox.size.width * cand.boundingBox.size.height;
                if (area > bestArea) {
                    best = cand;
                    bestArea = area;
                }
            }

            s.face_found = true;
            // Start with Vision's coarse yaw/pitch as fallback, then override with
            // continuous landmark-derived yaw & pitch (no 45-degree quantization!).
            if (best.yaw != nil) {
                s.yaw = [best.yaw doubleValue];
            }
            if (@available(macOS 12.0, *)) {
                if (best.pitch != nil) {
                    s.pitch = [best.pitch doubleValue];
                }
            }

            VNFaceLandmarks2D *lm = best.landmarks;
            if (lm) {
                double lex = 0, ley = 0, rex = 0, rey = 0, nx = 0, ny = 0;
                bool hasLE = region_center(lm.leftEye, &lex, &ley);
                bool hasRE = region_center(lm.rightEye, &rex, &rey);
                bool hasNose = region_center(lm.nose, &nx, &ny);
                if (hasLE && hasRE && hasNose) {
                    double eyeMidX = 0.5 * (lex + rex);
                    double eyeMidY = 0.5 * (ley + rey);
                    double eyeSpan = fabs(rex - lex);
                    if (eyeSpan > 0.05) {
                        // Continuous head yaw: nose horizontal shift relative to eye midpoint.
                        s.yaw = (nx - eyeMidX) / eyeSpan;
                        // Continuous head pitch: nose vertical ratio relative to eye line + face vertical position.
                        double faceCenterY = (double)(best.boundingBox.origin.y + 0.5 * best.boundingBox.size.height);
                        s.pitch = ((ny - eyeMidY) / eyeSpan) + 0.5 * (faceCenterY - 0.5);
                    }
                }

                double lx = 0, ly = 0, rx = 0, ry = 0;
                int count = 0;
                if (compute_eye_pupil_offset(lm.leftEye, lm.leftPupil, &lx, &ly)) {
                    s.pupil_x += lx;
                    s.pupil_y += ly;
                    count++;
                }
                if (compute_eye_pupil_offset(lm.rightEye, lm.rightPupil, &rx, &ry)) {
                    s.pupil_x += rx;
                    s.pupil_y += ry;
                    count++;
                }
                if (count > 0) {
                    s.pupil_x /= (double)count;
                    s.pupil_y /= (double)count;
                }
            }

            // On-device face-print enrollment or matching (~1 Hz to keep CPU tiny)
            os_unfair_lock_lock(&g_lock);
            BOOL doEnroll = g_enrolling && (t - g_lastEnrollCaptureMs >= 250);
            NSArray<VNFeaturePrintObservation *> *enrolled = g_enrolledPrints;
            double thresh = g_matchThreshold;
            BOOL doMatch = (!doEnroll && enrolled.count > 0 && (t - g_lastMatchMs >= 900));
            os_unfair_lock_unlock(&g_lock);

            if (doEnroll || doMatch) {
                VNGenerateImageFeaturePrintRequest *fpReq = [[VNGenerateImageFeaturePrintRequest alloc] init];
                fpReq.regionOfInterest = best.boundingBox;
                NSError *fpErr = nil;
                if ([handler performRequests:@[fpReq] error:&fpErr] && fpReq.results.count > 0) {
                    VNFeaturePrintObservation *obs = fpReq.results.firstObject;
                    if (doEnroll) {
                        os_unfair_lock_lock(&g_lock);
                        if (g_enrolling && g_enrollBuf) {
                            [g_enrollBuf addObject:obs];
                            g_lastEnrollCaptureMs = t;
                            if ((int)g_enrollBuf.count >= g_enrollTarget) {
                                g_enrolling = NO;
                            }
                        }
                        os_unfair_lock_unlock(&g_lock);
                    } else if (doMatch) {
                        float minDist = 9.99f;
                        for (VNFeaturePrintObservation *ref in enrolled) {
                            float d = 9.99f;
                            NSError *dErr = nil;
                            if ([obs computeDistance:&d toFeaturePrintObservation:ref error:&dErr]) {
                                if (d < minDist) minDist = d;
                            }
                        }
                        os_unfair_lock_lock(&g_lock);
                        g_lastMatchMs = t;
                        g_lastFaceDistance = (double)minDist;
                        g_lastOwnerMatched = ((double)minDist <= thresh);
                        os_unfair_lock_unlock(&g_lock);
                    }
                }
            }

            os_unfair_lock_lock(&g_lock);
            s.face_enrolled = (g_enrolledPrints.count > 0);
            s.owner_matched = g_lastOwnerMatched;
            s.face_distance = g_lastFaceDistance;
            os_unfair_lock_unlock(&g_lock);
        } else {
            os_unfair_lock_lock(&g_lock);
            s.face_enrolled = (g_enrolledPrints.count > 0);
            s.owner_matched = false;
            s.face_distance = 9.99;
            os_unfair_lock_unlock(&g_lock);
        }

        os_unfair_lock_lock(&g_lock);
        g_sample = s;
        os_unfair_lock_unlock(&g_lock);
    }
}

@end

int gaze_camera_auth_status(void) {
    AVAuthorizationStatus st = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
    if (st == AVAuthorizationStatusAuthorized) return 2;
    if (st == AVAuthorizationStatusNotDetermined) return 0;
    return 1;
}

bool gaze_request_camera_access(void) {
    __block BOOL granted = NO;
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    [AVCaptureDevice requestAccessForMediaType:AVMediaTypeVideo completionHandler:^(BOOL g) {
        granted = g;
        dispatch_semaphore_signal(sem);
    }];
    dispatch_semaphore_wait(sem, DISPATCH_TIME_FOREVER);
    return granted ? true : false;
}

int gaze_start(int target_fps) {
    if (g_capture != nil) {
        return 0;
    }
    if (target_fps <= 0) target_fps = 6;

    @autoreleasepool {
        AVCaptureDevice *device = [AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeVideo];
        if (!device) {
            return -1;
        }
        NSError *err = nil;
        AVCaptureDeviceInput *input = [AVCaptureDeviceInput deviceInputWithDevice:device error:&err];
        if (!input || err) {
            return -2;
        }

        AVCaptureSession *session = [[AVCaptureSession alloc] init];
        if ([session canSetSessionPreset:AVCaptureSessionPreset640x480]) {
            session.sessionPreset = AVCaptureSessionPreset640x480;
        }
        if (![session canAddInput:input]) {
            return -3;
        }
        [session addInput:input];

        AVCaptureVideoDataOutput *output = [[AVCaptureVideoDataOutput alloc] init];
        output.alwaysDiscardsLateVideoFrames = YES;
        output.videoSettings = @{
            (NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_420YpCbCr8BiPlanarFullRange)
        };
        if (![session canAddOutput:output]) {
            return -4;
        }
        [session addOutput:output];

        LanKVMGazeCapture *cap = [[LanKVMGazeCapture alloc] init];
        cap.session = session;
        dispatch_queue_attr_t attr = dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_UTILITY, 0);
        cap.queue = dispatch_queue_create("lankvm.gaze.queue", attr);
        cap.minIntervalMs = 1000 / target_fps;
        cap.lastProcessedMs = 0;

        [output setSampleBufferDelegate:cap queue:cap.queue];
        g_capture = cap;
        [session startRunning];
        return 0;
    }
}

void gaze_stop(void) {
    if (g_capture == nil) {
        return;
    }
    @autoreleasepool {
        [g_capture.session stopRunning];
        g_capture = nil;
    }
}

GazeSample gaze_latest_sample(void) {
    GazeSample copy;
    os_unfair_lock_lock(&g_lock);
    copy = g_sample;
    os_unfair_lock_unlock(&g_lock);
    return copy;
}

int gaze_load_faceprints(const char *path, double match_threshold) {
    if (!path) return -1;
    @autoreleasepool {
        NSString *p = [NSString stringWithUTF8String:path];
        NSData *data = [NSData dataWithContentsOfFile:p];
        if (!data) {
            os_unfair_lock_lock(&g_lock);
            g_enrolledPrints = nil;
            g_matchThreshold = match_threshold > 0 ? match_threshold : 0.72;
            os_unfair_lock_unlock(&g_lock);
            return -2;
        }
        NSError *err = nil;
        NSSet *classes = [NSSet setWithObjects:[NSArray class], [NSMutableArray class], [VNFeaturePrintObservation class], nil];
        NSArray<VNFeaturePrintObservation *> *arr = [NSKeyedUnarchiver unarchivedObjectOfClasses:classes fromData:data error:&err];
        if (!arr || arr.count == 0) {
            return -3;
        }
        os_unfair_lock_lock(&g_lock);
        g_enrolledPrints = arr;
        g_matchThreshold = match_threshold > 0 ? match_threshold : 0.72;
        g_lastMatchMs = 0;
        os_unfair_lock_unlock(&g_lock);
        return (int)arr.count;
    }
}

int gaze_enrolled_count(void) {
    os_unfair_lock_lock(&g_lock);
    int n = (int)g_enrolledPrints.count;
    os_unfair_lock_unlock(&g_lock);
    return n;
}

int gaze_enroll_face_begin(int target_samples) {
    if (target_samples <= 0) target_samples = 5;
    os_unfair_lock_lock(&g_lock);
    g_enrollBuf = [NSMutableArray arrayWithCapacity:(NSUInteger)target_samples];
    g_enrollTarget = target_samples;
    g_lastEnrollCaptureMs = 0;
    g_enrolling = YES;
    os_unfair_lock_unlock(&g_lock);
    return 0;
}

int gaze_enroll_face_status(int *collected_out) {
    os_unfair_lock_lock(&g_lock);
    int count = (int)g_enrollBuf.count;
    BOOL active = g_enrolling;
    os_unfair_lock_unlock(&g_lock);
    if (collected_out) *collected_out = count;
    return active ? 1 : 0;
}

int gaze_enroll_face_save(const char *path, bool append_mode) {
    if (!path) return -1;
    @autoreleasepool {
        os_unfair_lock_lock(&g_lock);
        NSArray<VNFeaturePrintObservation *> *captured = [g_enrollBuf copy];
        NSArray<VNFeaturePrintObservation *> *existing = append_mode ? g_enrolledPrints : nil;
        g_enrolling = NO;
        os_unfair_lock_unlock(&g_lock);

        if (!captured || captured.count == 0) return -2;

        NSMutableArray<VNFeaturePrintObservation *> *merged = [NSMutableArray array];
        if (existing && existing.count > 0) {
            [merged addObjectsFromArray:existing];
        }
        [merged addObjectsFromArray:captured];
        while (merged.count > 36) {
            [merged removeObjectAtIndex:0];
        }

        NSArray<VNFeaturePrintObservation *> *finalArr = [merged copy];
        NSError *err = nil;
        NSData *data = [NSKeyedArchiver archivedDataWithRootObject:finalArr requiringSecureCoding:YES error:&err];
        if (!data || err) return -3;

        NSString *p = [NSString stringWithUTF8String:path];
        if (![data writeToFile:p atomically:YES]) return -4;

        os_unfair_lock_lock(&g_lock);
        g_enrolledPrints = finalArr;
        g_lastMatchMs = 0;
        g_lastOwnerMatched = true;
        os_unfair_lock_unlock(&g_lock);
        return (int)finalArr.count;
    }
}
