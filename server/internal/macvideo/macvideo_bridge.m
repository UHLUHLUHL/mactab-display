#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <VideoToolbox/VideoToolbox.h>
#import <CoreMedia/CoreMedia.h>
#include <mach/mach_time.h>
#include <stdatomic.h>
#include "macvideo_bridge.h"

// Encodes submitted but not yet output. Encoding takes ~1–2 ms, so the second slot only
// absorbs an occasional slow frame instead of dropping the next screen.
// VideoToolbox low-latency rate control. Off: on the M5 it made HEVC 2960×1848 take
// ~12.7 ms per frame (≤ 96 fps) where the normal rate control with no frame delay takes
// ~1.5 ms and keeps 120 fps; H.264 1920×1198 was also faster without it (TestCaptureRate).
#ifndef MV_LOW_LATENCY_RC
#define MV_LOW_LATENCY_RC 0
#endif
// Longest stretch between two encodes the rate control is shown (see encode:).
#ifndef MV_MAX_GAP_US
#define MV_MAX_GAP_US 50000
#endif
#ifndef MV_MAX_INFLIGHT
#define MV_MAX_INFLIGHT 2
#endif

extern int goMVShouldEncode(uintptr_t handle);
extern void goMVFrame(uintptr_t handle, uint8_t *data, int len, int keyframe, int64_t captureUs);

// ---------------------------------------------------------------------
// CGVirtualDisplay (private CoreGraphics classes, looked up at runtime so
// the binary still links if they move).

@interface CGVirtualDisplayDescriptor : NSObject
@property(retain, nonatomic) dispatch_queue_t queue;
@property(retain, nonatomic) NSString *name;
@property(nonatomic) unsigned int maxPixelsHigh;
@property(nonatomic) unsigned int maxPixelsWide;
@property(nonatomic) CGSize sizeInMillimeters;
@property(nonatomic) unsigned int serialNum;
@property(nonatomic) unsigned int productID;
@property(nonatomic) unsigned int vendorID;
@property(copy, nonatomic) void (^terminationHandler)(id, id);
@end

@interface CGVirtualDisplayMode : NSObject
- (instancetype)initWithWidth:(unsigned long long)width height:(unsigned long long)height refreshRate:(double)refreshRate;
@end

@interface CGVirtualDisplaySettings : NSObject
@property(retain, nonatomic) NSArray *modes;
@property(nonatomic) unsigned int hiDPI;
@end

@interface CGVirtualDisplay : NSObject
- (instancetype)initWithDescriptor:(CGVirtualDisplayDescriptor *)descriptor;
- (BOOL)applySettings:(CGVirtualDisplaySettings *)settings;
@property(readonly, nonatomic) unsigned int displayID;
@end

void MVDisplayInfoNow(uint32_t displayID, MVDisplayInfo *info) {
    info->displayID = displayID;
    CGRect b = CGDisplayBounds(displayID);
    info->x = b.origin.x;
    info->y = b.origin.y;
    info->widthPt = b.size.width;
    info->heightPt = b.size.height;
    CGDisplayModeRef m = CGDisplayCopyDisplayMode(displayID);
    if (m) {
        info->pixelsWide = (int)CGDisplayModeGetPixelWidth(m);
        info->pixelsHigh = (int)CGDisplayModeGetPixelHeight(m);
        info->refresh = CGDisplayModeGetRefreshRate(m);
        CGDisplayModeRelease(m);
    }
}

void *MVCreateDisplay(int widthPt, int heightPt, double refresh, double mmWide, double mmHigh, MVDisplayInfo *info) {
    memset(info, 0, sizeof(*info));
    @autoreleasepool {
        Class D = NSClassFromString(@"CGVirtualDisplay");
        Class Desc = NSClassFromString(@"CGVirtualDisplayDescriptor");
        Class Mode = NSClassFromString(@"CGVirtualDisplayMode");
        Class Set = NSClassFromString(@"CGVirtualDisplaySettings");
        if (!D || !Desc || !Mode || !Set) {
            snprintf(info->err, sizeof(info->err), "CGVirtualDisplay classes not found on this macOS");
            return NULL;
        }
        CGVirtualDisplayDescriptor *desc = [[Desc alloc] init];
        desc.queue = dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0);
        desc.name = @"MacTab";
        // Square limits so the same display can later turn portrait (MVSetDisplayMode).
        int longest = widthPt > heightPt ? widthPt : heightPt;
        desc.maxPixelsWide = (unsigned int)(longest * 2);
        desc.maxPixelsHigh = (unsigned int)(longest * 2);
        desc.sizeInMillimeters = CGSizeMake(mmWide, mmHigh);
        desc.vendorID = 0x4D54; // "MT"
        desc.productID = 0x0002;
        desc.serialNum = 0x0001;
        desc.terminationHandler = ^(id a, id b) { NSLog(@"mactab: virtual display terminated"); };

        CGVirtualDisplay *d = [[D alloc] initWithDescriptor:desc];
        if (!d || d.displayID == 0) {
            snprintf(info->err, sizeof(info->err), "CGVirtualDisplay creation failed");
            return NULL;
        }
        CGVirtualDisplayMode *mode = [[Mode alloc] initWithWidth:widthPt height:heightPt refreshRate:refresh];
        CGVirtualDisplaySettings *s = [[Set alloc] init];
        s.hiDPI = 1;
        s.modes = @[ mode ];
        if (![d applySettings:s]) {
            snprintf(info->err, sizeof(info->err), "applySettings failed for %dx%d@%.0f", widthPt, heightPt, refresh);
            return NULL;
        }
        // The display comes online asynchronously; wait up to 2 s for its
        // mode so the caller can log what was actually applied (6, step 1).
        for (int i = 0; i < 40; i++) {
            MVDisplayInfoNow(d.displayID, info);
            if (info->widthPt > 0 && info->refresh > 0) break;
            usleep(50000);
        }
        info->displayID = d.displayID;
        return (__bridge_retained void *)d;
    }
}

int MVSetDisplayMode(void *display, int widthPt, int heightPt, double refresh, MVDisplayInfo *info) {
    memset(info, 0, sizeof(*info));
    @autoreleasepool {
        CGVirtualDisplay *d = (__bridge CGVirtualDisplay *)display;
        CGVirtualDisplayMode *mode = [[NSClassFromString(@"CGVirtualDisplayMode") alloc] initWithWidth:widthPt
                                                                                                height:heightPt
                                                                                           refreshRate:refresh];
        CGVirtualDisplaySettings *s = [[NSClassFromString(@"CGVirtualDisplaySettings") alloc] init];
        s.hiDPI = 1;
        s.modes = @[ mode ];
        if (![d applySettings:s]) {
            snprintf(info->err, sizeof(info->err), "applySettings failed for %dx%d@%.0f", widthPt, heightPt, refresh);
            return 0;
        }
        for (int i = 0; i < 40; i++) {
            MVDisplayInfoNow(d.displayID, info);
            if ((int)info->widthPt == widthPt && (int)info->heightPt == heightPt) break;
            usleep(50000);
        }
        info->displayID = d.displayID;
        return 1;
    }
}

void MVDestroyDisplay(void *display) {
    if (!display) return;
    @autoreleasepool {
        id d = (__bridge_transfer id)display;
        (void)d;
    }
}

int MVScreenCaptureAllowed(int request) {
    if (CGPreflightScreenCaptureAccess()) return 1;
    if (request) return CGRequestScreenCaptureAccess() ? 1 : 0;
    return 0;
}

// ---------------------------------------------------------------------
// Pipeline: SCStream → one pending slot → VTCompressionSession.

static int64_t continuousMicros(uint64_t continuousTicks) {
    static mach_timebase_info_data_t tb;
    if (tb.denom == 0) mach_timebase_info(&tb);
    return (int64_t)(continuousTicks * tb.numer / tb.denom / 1000);
}

@interface MVPipeline : NSObject <SCStreamOutput, SCStreamDelegate>
@end

@implementation MVPipeline {
@public
    uintptr_t _handle;
    MVPipelineConfig _cfg;
    dispatch_queue_t _q; // capture output and all slot state
    SCStream *_stream;
    VTCompressionSessionRef _vt;
    // Slot state, only touched on _q.
    CVPixelBufferRef _pending;
    int64_t _pendingUs;
    CVPixelBufferRef _last;
    int64_t _lastUs;
    int _inflight;
    BOOL _forceKey;
    BOOL _retryScheduled;
    BOOL _stopped;
    int64_t _lastPTS;
    int64_t _lastReal; // wall time of the last encode, µs
@public
    _Atomic uint64_t _nCallbacks, _nComplete, _nEncodes, _nEncoded, _nErrors;
    _Atomic int64_t _lastStatus;
    _Atomic uint64_t _encUsSum, _encUsMax;
    _Atomic uint64_t _nIdle, _nSkipped; // idle outputs; refreshes between consecutive new screens
    int64_t _prevDisplayUs;             // display time of the previous new screen (on _q)
}

static void vtOutput(void *refcon, void *frameRefcon, OSStatus status, VTEncodeInfoFlags flags, CMSampleBufferRef sb);

// A hard cap over one second at 1.5× the average, so the rate control cannot spend a
// scene change's worth of bits in a burst the Wi-Fi link then queues for many frames.
static NSArray *dataRateLimits(int bitrate) {
    return @[ @((long long)bitrate * 3 / 16), @1 ]; // bytes, seconds
}

- (void)setBitrate:(int)bitrate {
    if (_stopped || !_vt || bitrate == _cfg.bitrate) return;
    _cfg.bitrate = bitrate;
    OSStatus e = VTSessionSetProperty(_vt, kVTCompressionPropertyKey_AverageBitRate, (__bridge CFTypeRef)@(bitrate));
    if (e == noErr) e = VTSessionSetProperty(_vt, kVTCompressionPropertyKey_DataRateLimits,
                                             (__bridge CFTypeRef)dataRateLimits(bitrate));
    if (e != noErr) NSLog(@"mactab: bitrate %d failed: %d", bitrate, (int)e);
}

- (BOOL)setupEncoder:(char *)err len:(int)errLen {
    NSDictionary *spec = @{
        (__bridge NSString *)kVTVideoEncoderSpecification_EnableLowLatencyRateControl : @(MV_LOW_LATENCY_RC),
        (__bridge NSString *)kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder : @YES,
    };
    OSStatus st = VTCompressionSessionCreate(NULL, _cfg.width, _cfg.height,
                                             _cfg.hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264,
                                             (__bridge CFDictionaryRef)spec, NULL, NULL, vtOutput,
                                             (__bridge void *)self, &_vt);
    if (st != noErr) {
        snprintf(err, errLen, "VTCompressionSessionCreate %s %dx%d failed: %d", _cfg.hevc ? "HEVC" : "H.264",
                 _cfg.width, _cfg.height, (int)st);
        return NO;
    }
    // Property errors are logged, not fatal: some keys differ per encoder.
#define SETP(k, v) do { OSStatus e = VTSessionSetProperty(_vt, k, (__bridge CFTypeRef)(v)); \
    if (e != noErr) NSLog(@"mactab: encoder property %@ = %@ failed: %d", k, v, (int)e); } while (0)
    SETP(kVTCompressionPropertyKey_RealTime, @YES);
    SETP(kVTCompressionPropertyKey_ProfileLevel, _cfg.hevc ? (__bridge NSString *)kVTProfileLevel_HEVC_Main_AutoLevel
                                                           : (__bridge NSString *)kVTProfileLevel_H264_High_AutoLevel);
    SETP(kVTCompressionPropertyKey_AllowFrameReordering, @NO);
    SETP(kVTCompressionPropertyKey_MaxFrameDelayCount, @0); // no frames held back for rate control
    // No periodic keyframes (6). 0 ("no limit") still gave about one keyframe a second with
    // HEVC at 2960×1848 (M5 trial), so both limits are set far out instead.
    SETP(kVTCompressionPropertyKey_MaxKeyFrameInterval, @(INT32_MAX));
    SETP(kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, @(1e9));
    SETP(kVTCompressionPropertyKey_AverageBitRate, @(_cfg.bitrate));
    SETP(kVTCompressionPropertyKey_DataRateLimits, dataRateLimits(_cfg.bitrate));
    SETP(kVTCompressionPropertyKey_ExpectedFrameRate, @(_cfg.fps));
    SETP(kVTCompressionPropertyKey_ColorPrimaries, (__bridge NSString *)kCVImageBufferColorPrimaries_ITU_R_709_2);
    SETP(kVTCompressionPropertyKey_TransferFunction, (__bridge NSString *)kCVImageBufferTransferFunction_ITU_R_709_2);
    SETP(kVTCompressionPropertyKey_YCbCrMatrix, (__bridge NSString *)kCVImageBufferYCbCrMatrix_ITU_R_709_2);
#undef SETP
    CFBooleanRef hw = NULL;
    if (VTSessionCopyProperty(_vt, kVTCompressionPropertyKey_UsingHardwareAcceleratedVideoEncoder, NULL, &hw) == noErr && hw) {
        NSLog(@"mactab: hardware encoder %s", CFBooleanGetValue(hw) ? "on" : "off");
        CFRelease(hw);
    }
    VTCompressionSessionPrepareToEncodeFrames(_vt);
    return YES;
}

- (BOOL)startCapture:(uint32_t)displayID err:(char *)err len:(int)errLen {
    // A new virtual display can take a moment to show up in shareable content.
    __block SCDisplay *target = nil;
    __block NSError *lastErr = nil;
    for (int attempt = 0; attempt < 30 && !target; attempt++) {
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [SCShareableContent getShareableContentExcludingDesktopWindows:NO onScreenWindowsOnly:YES
                                                     completionHandler:^(SCShareableContent *c, NSError *e) {
            lastErr = e;
            for (SCDisplay *d in c.displays) {
                if (d.displayID == displayID) target = d;
            }
            dispatch_semaphore_signal(sem);
        }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
        if (!target) usleep(100000);
    }
    if (!target) {
        snprintf(err, errLen, "display %u not in ScreenCaptureKit content: %s", displayID,
                 lastErr ? lastErr.localizedDescription.UTF8String : "not found (screen recording permission?)");
        return NO;
    }
    SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:target excludingWindows:@[]];
    SCStreamConfiguration *c = [[SCStreamConfiguration alloc] init];
    c.width = _cfg.width;
    c.height = _cfg.height;
    // 3/4 of the frame period, not the period itself: refresh timing jitters, and a screen
    // arriving a hair under 1/fps after the previous one was dropped. At exactly 1/fps the
    // 120 Hz virtual display delivered ~108 of 120 screens (60 Hz: ~57 of 60); at 1/(2·fps)
    // and at 3/4 all of them. Still above half a period, so a display refreshing faster
    // than fps is not captured at its own rate.
    c.minimumFrameInterval = CMTimeMake(3, _cfg.fps * 4);
    c.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange; // '420v', limited range
    c.colorMatrix = kCGDisplayStreamYCbCrMatrix_ITU_R_709_2;
    c.colorSpaceName = kCGColorSpaceITUR_709;
    c.showsCursor = _cfg.showCursor != 0;
    // Documented default (design doc 6). Raising it to 6 did not change the ~105 of 120
    // screens per second captured under a 120 Hz animation (M5 trial).
    c.queueDepth = 3;
    c.scalesToFit = YES;
    c.capturesAudio = NO;

    _stream = [[SCStream alloc] initWithFilter:filter configuration:c delegate:self];
    NSError *addErr = nil;
    if (![_stream addStreamOutput:self type:SCStreamOutputTypeScreen sampleHandlerQueue:_q error:&addErr]) {
        snprintf(err, errLen, "addStreamOutput: %s", addErr.localizedDescription.UTF8String);
        return NO;
    }
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    __block NSError *startErr = nil;
    [_stream startCaptureWithCompletionHandler:^(NSError *e) {
        startErr = e;
        dispatch_semaphore_signal(sem);
    }];
    dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
    if (startErr) {
        snprintf(err, errLen, "startCapture: %s", startErr.localizedDescription.UTF8String);
        return NO;
    }
    return YES;
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    NSLog(@"mactab: capture stopped: %@", error.localizedDescription);
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sb ofType:(SCStreamOutputType)type {
    if (type != SCStreamOutputTypeScreen || _stopped) return;
    _nCallbacks++;
    CFArrayRef atts = CMSampleBufferGetSampleAttachmentsArray(sb, false);
    if (!atts || CFArrayGetCount(atts) == 0) return;
    NSDictionary *info = (__bridge NSDictionary *)CFArrayGetValueAtIndex(atts, 0);
    NSNumber *status = info[SCStreamFrameInfoStatus];
    _lastStatus = status ? status.integerValue : -2;
    if (status && status.integerValue == SCFrameStatusIdle) _nIdle++;
    if (!status || status.integerValue != SCFrameStatusComplete) return; // idle/blank: nothing new
    _nComplete++;
    CVPixelBufferRef pb = CMSampleBufferGetImageBuffer(sb);
    if (!pb) return;
    // displayTime is mach_absolute_time; the protocol clock is continuous
    // time (it keeps counting through sleep), so shift by their offset now.
    NSNumber *dt = info[SCStreamFrameInfoDisplayTime];
    uint64_t abs = dt ? dt.unsignedLongLongValue : mach_absolute_time();
    uint64_t cont = abs + (mach_continuous_time() - mach_absolute_time());
    int64_t displayUs = continuousMicros(cont);
    // Refreshes without a new screen between this one and the previous: how far below the
    // display rate capture runs, independent of whether outputs were idle or never came.
    if (_prevDisplayUs > 0 && _cfg.fps > 0) {
        double periods = (double)(displayUs - _prevDisplayUs) * _cfg.fps / 1e6;
        long missed = lround(periods) - 1;
        if (missed > 0) _nSkipped += (uint64_t)missed;
    }
    _prevDisplayUs = displayUs;
    [self offer:pb captureUs:displayUs];
}

// offer replaces the pending slot with the newest screen (design doc 6:
// keep only the latest unprocessed screen in front of the encoder).
- (void)offer:(CVPixelBufferRef)pb captureUs:(int64_t)us {
    if (_pending) CVPixelBufferRelease(_pending);
    _pending = CVPixelBufferRetain(pb);
    _pendingUs = us;
    [self pump];
}

- (void)pump {
    if (_stopped || !_pending || _inflight >= MV_MAX_INFLIGHT) return;
    if (!goMVShouldEncode(_handle)) {
        // The sender is behind; look again shortly instead of encoding a
        // frame that would only queue up.
        if (!_retryScheduled) {
            _retryScheduled = YES;
            dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_MSEC), _q, ^{
                self->_retryScheduled = NO;
                [self pump];
            });
        }
        return;
    }
    CVPixelBufferRef pb = _pending;
    int64_t us = _pendingUs;
    _pending = NULL;
    [self encode:pb captureUs:us];
    if (_last) CVPixelBufferRelease(_last);
    _last = pb; // keeps the reference taken in offer
    _lastUs = us;
}

- (void)encode:(CVPixelBufferRef)pb captureUs:(int64_t)us {
    NSDictionary *opts = nil;
    if (_forceKey) {
        opts = @{(__bridge NSString *)kVTEncodeFrameOptionKey_ForceKeyFrame : @YES};
        _forceKey = NO;
    }
    // PTS must increase even when the last screen is re-encoded. The rate control budgets
    // by PTS, so a still screen (a frame every ~0.7 s) let it bank bits it then spent when
    // motion started: ~2 s of 130–170 KB P-frames, ~150 Mbps against 24.5 (M5, hotspot).
    // A gap counts for at most MV_MAX_GAP_US, so 30/60 fps video keeps its real timing.
    int64_t now = continuousMicros(mach_continuous_time());
    int64_t gap = _lastReal ? now - _lastReal : 0;
    _lastReal = now;
    if (gap > MV_MAX_GAP_US) gap = MV_MAX_GAP_US;
    if (gap < 1) gap = 1;
    int64_t pts = _lastPTS + gap;
    _lastPTS = pts;
    _inflight++;
    _nEncodes++;
    OSStatus st = VTCompressionSessionEncodeFrame(_vt, pb, CMTimeMake(pts, 1000000), kCMTimeInvalid,
                                                  (__bridge CFDictionaryRef)opts, (void *)(intptr_t)us, NULL);
    if (st != noErr) {
        _inflight--;
        _nErrors++;
        NSLog(@"mactab: encode failed: %d", (int)st);
    }
}

- (void)encoded {
    _inflight--;
    [self pump];
}

- (void)requestKeyframe {
    _forceKey = YES;
    // If the screen is static no new capture arrives; re-encode the last one.
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 30 * NSEC_PER_MSEC), _q, ^{
        if (self->_stopped || !self->_forceKey || !self->_last) return;
        if (self->_pending) return; // a new screen is waiting and will carry it
        self->_pending = CVPixelBufferRetain(self->_last);
        self->_pendingUs = self->_lastUs;
        [self pump];
    });
}

@end

static void appendAnnexB(NSMutableData *out, const uint8_t *p, size_t n) {
    static const uint8_t sc[4] = {0, 0, 0, 1};
    [out appendBytes:sc length:4];
    [out appendBytes:p length:n];
}

static void vtOutput(void *refcon, void *frameRefcon, OSStatus status, VTEncodeInfoFlags flags, CMSampleBufferRef sb) {
    MVPipeline *p = (__bridge MVPipeline *)refcon;
    if (status != noErr) p->_nErrors++;
    int64_t captureUs = (int64_t)(intptr_t)frameRefcon;
    if (status == noErr && sb && !(flags & kVTEncodeInfo_FrameDropped) && !p->_stopped) {
        BOOL key = YES;
        CFArrayRef atts = CMSampleBufferGetSampleAttachmentsArray(sb, false);
        if (atts && CFArrayGetCount(atts) > 0) {
            CFDictionaryRef a = CFArrayGetValueAtIndex(atts, 0);
            CFBooleanRef notSync = CFDictionaryGetValue(a, kCMSampleAttachmentKey_NotSync);
            key = !(notSync && CFBooleanGetValue(notSync));
        }
        NSMutableData *au = [NSMutableData dataWithCapacity:CMSampleBufferGetTotalSampleSize(sb) + 256];
        int nalHeaderLen = 4;
        CMFormatDescriptionRef fd = CMSampleBufferGetFormatDescription(sb);
        size_t count = 0;
        BOOL hevc = p->_cfg.hevc != 0;
        if (fd) {
            if (hevc) CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(fd, 0, NULL, NULL, &count, &nalHeaderLen);
            else CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fd, 0, NULL, NULL, &count, &nalHeaderLen);
        }
        if (key && fd) { // HEVC: VPS, SPS, PPS in that order
            for (size_t i = 0; i < count; i++) {
                const uint8_t *ps = NULL;
                size_t n = 0;
                OSStatus e = hevc ? CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(fd, i, &ps, &n, NULL, NULL)
                                  : CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fd, i, &ps, &n, NULL, NULL);
                if (e == noErr) appendAnnexB(au, ps, n);
            }
        }
        CMBlockBufferRef bb = CMSampleBufferGetDataBuffer(sb);
        size_t total = 0;
        char *data = NULL;
        if (bb && CMBlockBufferGetDataPointer(bb, 0, NULL, &total, &data) == noErr) {
            NSMutableData *flat = nil;
            if (!CMBlockBufferIsRangeContiguous(bb, 0, total)) {
                flat = [NSMutableData dataWithLength:total];
                CMBlockBufferCopyDataBytes(bb, 0, total, flat.mutableBytes);
                data = flat.mutableBytes;
            }
            size_t off = 0;
            while (off + nalHeaderLen <= total) {
                uint32_t n = 0;
                for (int i = 0; i < nalHeaderLen; i++) n = (n << 8) | (uint8_t)data[off + i];
                off += nalHeaderLen;
                if (n > total - off) break;
                appendAnnexB(au, (const uint8_t *)data + off, n);
                off += n;
            }
            p->_nEncoded++;
            int64_t took = continuousMicros(mach_continuous_time()) - captureUs; // display time → encoded
            if (took > 0) {
                p->_encUsSum += (uint64_t)took;
                uint64_t m = p->_encUsMax;
                while ((uint64_t)took > m && !atomic_compare_exchange_weak(&p->_encUsMax, &m, (uint64_t)took)) {}
            }
            goMVFrame(p->_handle, au.mutableBytes, (int)au.length, key ? 1 : 0, captureUs);
        }
    }
    dispatch_async(p->_q, ^{ [p encoded]; });
}

void *MVStartPipeline(uint32_t displayID, MVPipelineConfig cfg, uintptr_t handle, char *err, int errLen) {
    @autoreleasepool {
        MVPipeline *p = [[MVPipeline alloc] init];
        p->_handle = handle;
        p->_cfg = cfg;
        p->_q = dispatch_queue_create("mactab.capture", dispatch_queue_attr_make_with_qos_class(
                                          DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0));
        p->_forceKey = YES; // the first frame is an IDR
        p->_lastStatus = -1;
        if (![p setupEncoder:err len:errLen]) return NULL;
        if (![p startCapture:displayID err:err len:errLen]) {
            VTCompressionSessionInvalidate(p->_vt);
            CFRelease(p->_vt);
            return NULL;
        }
        return (__bridge_retained void *)p;
    }
}

void MVPipelineStats(void *pipeline, MVStats *out) {
    MVPipeline *p = (__bridge MVPipeline *)pipeline;
    out->callbacks = p->_nCallbacks;
    out->complete = p->_nComplete;
    out->encodes = p->_nEncodes;
    out->encoded = p->_nEncoded;
    out->encodeErrors = p->_nErrors;
    out->lastStatus = p->_lastStatus;
    out->encodeUsSum = p->_encUsSum;
    out->idle = p->_nIdle;
    out->skippedRefreshes = p->_nSkipped;
    out->encodeUsMax = atomic_exchange(&p->_encUsMax, 0);
}

void MVRequestKeyframe(void *pipeline) {
    MVPipeline *p = (__bridge MVPipeline *)pipeline;
    dispatch_async(p->_q, ^{ [p requestKeyframe]; });
}

void MVSetBitrate(void *pipeline, int bitrate) {
    MVPipeline *p = (__bridge MVPipeline *)pipeline;
    dispatch_async(p->_q, ^{ [p setBitrate:bitrate]; });
}

void MVStopPipeline(void *pipeline) {
    if (!pipeline) return;
    @autoreleasepool {
        MVPipeline *p = (__bridge_transfer MVPipeline *)pipeline;
        dispatch_sync(p->_q, ^{ p->_stopped = YES; });
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [p->_stream stopCaptureWithCompletionHandler:^(NSError *e) { dispatch_semaphore_signal(sem); }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC));
        // Flush so no output callback runs after we return.
        VTCompressionSessionCompleteFrames(p->_vt, kCMTimeInvalid);
        VTCompressionSessionInvalidate(p->_vt);
        CFRelease(p->_vt);
        p->_vt = NULL;
        dispatch_sync(p->_q, ^{
            if (p->_pending) CVPixelBufferRelease(p->_pending);
            if (p->_last) CVPixelBufferRelease(p->_last);
            p->_pending = p->_last = NULL;
        });
    }
}
