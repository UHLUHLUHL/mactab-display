// Native half of the extend-monitor pipeline: CGVirtualDisplay,
// ScreenCaptureKit capture and a VideoToolbox low-latency H.264 encoder.
// Pixel buffers never leave this file; Go only receives encoded access
// units (design doc 6, buffer policy).
#pragma once
#include <stdint.h>
#include <CoreGraphics/CoreGraphics.h>

typedef struct {
    uint32_t displayID;
    double x, y;                  // CGDisplayBounds origin (global points)
    double widthPt, heightPt;     // CGDisplayBounds size
    int pixelsWide, pixelsHigh;   // current mode backing size
    double refresh;               // current mode refresh rate, 0 if unknown
    char err[256];
} MVDisplayInfo;

// MVCreateDisplay creates a HiDPI virtual display whose single mode is
// widthPt×heightPt points (2× pixels) at refresh Hz. It returns NULL and
// fills info->err on failure.
void *MVCreateDisplay(int widthPt, int heightPt, double refresh, double mmWide, double mmHigh, MVDisplayInfo *info);
void MVDestroyDisplay(void *display);
// MVSetDisplayMode replaces the display's mode, e.g. to turn it portrait. It returns 0 and
// fills info->err on failure; otherwise info holds the new bounds (waited for up to 2 s).
int MVSetDisplayMode(void *display, int widthPt, int heightPt, double refresh, MVDisplayInfo *info);
// MVDisplayInfoNow refreshes bounds and mode of an existing display.
void MVDisplayInfoNow(uint32_t displayID, MVDisplayInfo *info);

typedef struct {
    int width, height, fps;
    int bitrate;      // average bits per second
    int showCursor;
    int hevc;         // 1: HEVC Main (VPS/SPS/PPS on keyframes), 0: H.264 High
} MVPipelineConfig;

// MVStartPipeline starts capture of displayID and encoding. Every access
// unit goes to goMVFrame(handle, ...); before each encode
// goMVShouldEncode(handle) may defer the frame. It returns NULL and fills
// err on failure. It may block for a few seconds while the new display
// appears in ScreenCaptureKit.
void *MVStartPipeline(uint32_t displayID, MVPipelineConfig cfg, uintptr_t handle, char *err, int errLen);
// MVRequestKeyframe makes the next encoded frame an IDR, re-encoding the
// last captured screen if no new screen arrives soon (static screen).
void MVRequestKeyframe(void *pipeline);
// MVSetBitrate changes the average bitrate (and its one-second cap) of a running encoder.
void MVSetBitrate(void *pipeline, int bitrate);
// MVStopPipeline stops capture and encoding; no callback runs after it returns.
void MVStopPipeline(void *pipeline);

typedef struct {
    uint64_t callbacks;   // capture outputs of any status
    uint64_t complete;    // outputs with a new screen
    uint64_t encodes;     // frames submitted to the encoder
    uint64_t encoded;     // access units handed to Go
    uint64_t encodeErrors;
    int64_t lastStatus;   // SCFrameStatus of the last output, -1 if none
    uint64_t encodeUsSum; // capture display time → encoded output, summed over encoded frames
    uint64_t encodeUsMax; // largest since the previous MVPipelineStats call (reset by it)
    uint64_t idle;        // outputs with status idle (no new screen)
    uint64_t skippedRefreshes; // display refreshes between consecutive new screens
} MVStats;
void MVPipelineStats(void *pipeline, MVStats *out);

int MVScreenCaptureAllowed(int request);
