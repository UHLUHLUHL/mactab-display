#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>
#include <dlfcn.h>
#include <dispatch/dispatch.h>
#include <mach/mach_time.h>
#include <math.h>
#include <string.h>
#include "tablet_bridge.h"

// The design doc forbids posing as a real vendor's device (the upstream
// code used Wacom's 0x056A), so the vendor ID is left unset.
static const int64_t kMTVendorID = 0;

// Capability bits as defined in Wacom's TabletEvents.h, which macOS tablet
// clients read: device ID, absolute X, absolute Y, buttons, tilt X,
// tilt Y, pressure. The upstream mask 0x00FE did not include pressure.
static const int64_t kMTCapabilities =
    0x0001 | 0x0002 | 0x0004 | 0x0040 | 0x0080 | 0x0100 | 0x0400;

// Each tool is a separate transducer so apps can keep separate brush
// settings for the pen and the eraser end.
static int64_t MTDeviceFor(int tool) { return tool == 2 ? 2 : 1; }

// NSPointingDeviceType: 1 pen, 3 eraser.
static int64_t MTPointerTypeFor(int tool) { return tool == 2 ? 3 : 1; }

bool MTAccessibilityTrusted(void) { return AXIsProcessTrusted(); }

uint32_t MTMainDisplay(void) { return CGMainDisplayID(); }

MTRect MTDisplayBounds(uint32_t displayID) {
    CGRect r = CGDisplayBounds(displayID);
    MTRect out = {r.origin.x, r.origin.y, r.size.width, r.size.height};
    return out;
}

int MTDisplayRotation(uint32_t displayID) {
    return (int)lround(CGDisplayRotation(displayID));
}

void MTPostProximity(bool enter, int tool) {
    CGEventRef e = CGEventCreate(NULL);
    if (!e) return;
    int64_t dev = MTDeviceFor(tool);
    CGEventSetType(e, kCGEventTabletProximity);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventVendorID, kMTVendorID);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventTabletID, 1);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventPointerID, dev);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventDeviceID, dev);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventSystemTabletID, 1);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventVendorPointerType, 0);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventVendorPointerSerialNumber, dev);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventVendorUniqueID, dev);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventCapabilityMask, kMTCapabilities);
    CGEventSetIntegerValueField(e, kCGTabletProximityEventPointerType, MTPointerTypeFor(tool));
    CGEventSetIntegerValueField(e, kCGTabletProximityEventEnterProximity, enter ? 1 : 0);
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}

void MTPostPoint(int kind, double x, double y, double pressure,
                 double tiltX, double tiltY, uint32_t buttons, int tool, int clicks) {
    CGEventType type;
    switch (kind) {
    case 1: type = kCGEventLeftMouseDown; break;
    case 2: type = kCGEventLeftMouseDragged; break;
    case 3: type = kCGEventLeftMouseUp; break;
    default: type = kCGEventMouseMoved; break;
    }
    CGPoint pt = CGPointMake(x, y);
    // Posting at the HID tap moves the cursor, so no CGWarpMouseCursorPosition
    // per event (the upstream code warped on every sample).
    CGEventRef e = CGEventCreateMouseEvent(NULL, type, pt, kCGMouseButtonLeft);
    if (!e) return;
    CGEventSetIntegerValueField(e, kCGMouseEventSubtype, kCGEventMouseSubtypeTabletPoint);
    if (kind != 0) {
        CGEventSetIntegerValueField(e, kCGMouseEventClickState, clicks);
    }
    CGEventSetDoubleValueField(e, kCGMouseEventPressure, pressure);
    CGEventSetIntegerValueField(e, kCGTabletEventPointX, (int64_t)llround(x));
    CGEventSetIntegerValueField(e, kCGTabletEventPointY, (int64_t)llround(y));
    CGEventSetIntegerValueField(e, kCGTabletEventPointButtons, buttons);
    // Documented as a double from 0.0 (none) to 1.0 (maximum).
    CGEventSetDoubleValueField(e, kCGTabletEventPointPressure, pressure);
    CGEventSetDoubleValueField(e, kCGTabletEventTiltX, tiltX);
    CGEventSetDoubleValueField(e, kCGTabletEventTiltY, tiltY);
    CGEventSetIntegerValueField(e, kCGTabletEventDeviceID, MTDeviceFor(tool));
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}

void MTPostMouse(int kind, double x, double y, int clicks) {
    CGEventType type;
    CGMouseButton button = kCGMouseButtonLeft;
    switch (kind) {
    case 1: type = kCGEventLeftMouseDown; break;
    case 2: type = kCGEventLeftMouseDragged; break;
    case 3: type = kCGEventLeftMouseUp; break;
    case 4: type = kCGEventRightMouseDown; button = kCGMouseButtonRight; break;
    case 5: type = kCGEventRightMouseUp; button = kCGMouseButtonRight; break;
    default: type = kCGEventMouseMoved; break;
    }
    CGEventRef e = CGEventCreateMouseEvent(NULL, type, CGPointMake(x, y), button);
    if (!e) return;
    if (kind != 0) CGEventSetIntegerValueField(e, kCGMouseEventClickState, clicks);
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}

// Scroll deltas carried between events. A scroll event holds whole points (PointDelta is an integer
// field: 3.4 reads back as 3), lines as fixed point (FixedPtDelta, a tenth of the points, as
// CGEventCreateScrollWheelEvent2 sets it) and whole lines (DeltaAxis, which it sets to at least 1
// for any movement). Posting each finger step as it came lost fractions of a point, and setting
// FixedPtDelta to the points made apps that read lines scroll ten times too far, a line or more per
// step, like a mouse wheel. Here the fractions carry over, so the points and lines an app adds up
// match the fingers; a gesture or glide starts from zero.
typedef struct { double px, py, lx, ly; } MTScrollCarry;
static MTScrollCarry gFingerCarry, gGlideCarry;

static CGEventRef MTScrollEvent(MTScrollCarry *c, double dx, double dy) {
    c->px += dx; c->py += dy;
    int32_t ix = (int32_t)c->px, iy = (int32_t)c->py; // toward zero; the rest carries
    c->px -= ix; c->py -= iy;
    c->lx += ix / 10.0; c->ly += iy / 10.0;
    int64_t lx = (int64_t)c->lx, ly = (int64_t)c->ly;
    c->lx -= lx; c->ly -= ly;
    CGEventRef e = CGEventCreateScrollWheelEvent2(NULL, kCGScrollEventUnitPixel, 2, iy, ix, 0);
    if (!e) return NULL;
    // The whole-line fields first: setting them clears the point and fixed point fields.
    CGEventSetIntegerValueField(e, kCGScrollWheelEventDeltaAxis1, ly);
    CGEventSetIntegerValueField(e, kCGScrollWheelEventDeltaAxis2, lx);
    CGEventSetIntegerValueField(e, kCGScrollWheelEventIsContinuous, 1);
    CGEventSetIntegerValueField(e, kCGScrollWheelEventPointDeltaAxis1, iy);
    CGEventSetIntegerValueField(e, kCGScrollWheelEventPointDeltaAxis2, ix);
    CGEventSetDoubleValueField(e, kCGScrollWheelEventFixedPtDeltaAxis1, iy / 10.0);
    CGEventSetDoubleValueField(e, kCGScrollWheelEventFixedPtDeltaAxis2, ix / 10.0);
    return e;
}

// Scroll events enter at the session tap, after the HID-level taps of mouse utilities. Posted at
// kCGHIDEventTap, LinearMouse on the user's Mac took them for its mouse scheme ("3 lines,
// reversed"): every event with movement reached apps as a non-continuous wheel tick of 3 lines
// (24 points) the other way, whatever its deltas, so Chrome scrolled about five times too fast in
// animated notches and no momentum arrived (seen with a listen-only tap, 2026-11-14). At the
// session tap the same event arrives as posted.
static const CGEventTapLocation MTScrollTap = kCGSessionEventTap;

void MTPostScroll(double dx, double dy, int phase) {
    // Pixel units with a gesture phase, like a trackpad: apps scroll smoothly and the
    // scroll goes to the view under the pointer. Wheel 1 is vertical, 2 horizontal.
    if (phase == 1) gFingerCarry = (MTScrollCarry){0};
    CGEventRef e = MTScrollEvent(&gFingerCarry, dx, dy);
    if (!e) return;
    // kCGScrollPhaseBegan 1, Changed 2, Ended 4.
    int64_t ph = phase == 1 ? kCGScrollPhaseBegan : phase == 3 ? kCGScrollPhaseEnded : kCGScrollPhaseChanged;
    CGEventSetIntegerValueField(e, kCGScrollWheelEventScrollPhase, ph);
    CGEventPost(MTScrollTap, e);
    CFRelease(e);
}

void MTPostScrollMomentum(double dx, double dy, int mphase) {
    // What a trackpad sends after the fingers lift: no scroll phase, a momentum phase
    // (kCGMomentumScrollPhaseBegin 1, Continue 2, End 3).
    if (mphase == 1) gGlideCarry = (MTScrollCarry){0};
    CGEventRef e = MTScrollEvent(&gGlideCarry, dx, dy);
    if (!e) return;
    CGEventSetIntegerValueField(e, kCGScrollWheelEventMomentumPhase, mphase);
    CGEventPost(MTScrollTap, e);
    CFRelease(e);
}

// Gesture events have no public API. The fields below are what this Mac's trackpad
// produced (macOS 27, recorded with a listen-only event tap): event type 29
// (NSEventTypeGesture) or 30 (dock control), the IOHID event type in field 110, the
// phase in 132 (1 began, 2 changed, 4 ended). Some values are repeated as the bits of a
// float32, which is how the trackpad's events carry them.
enum { kMTGestureType = 29, kMTDockControlType = 30, kMTHIDZoom = 8, kMTHIDDockSwipe = 23 };
enum { kMTFieldType = 55, kMTFieldHIDType = 110, kMTFieldPhase = 132 };

static int64_t MTGesturePhase(int phase) { return phase == 1 ? 1 : phase == 3 ? 4 : 2; }
static int64_t MTFloatBits(float f) { int32_t i; memcpy(&i, &f, 4); return (int64_t)(uint32_t)i; }

void MTPostMagnify(double delta, int phase) {
    CGEventRef e = CGEventCreate(NULL);
    if (!e) return;
    CGEventSetType(e, kMTGestureType);
    CGEventSetIntegerValueField(e, kMTFieldType, kMTGestureType);
    CGEventSetIntegerValueField(e, kMTFieldHIDType, kMTHIDZoom);
    CGEventSetIntegerValueField(e, kMTFieldPhase, MTGesturePhase(phase));
    // 113..118 all carry the change; 115, 117 and 164 as float bits.
    for (int f = 113; f <= 118; f++) {
        if (f == 115 || f == 117) CGEventSetIntegerValueField(e, f, MTFloatBits((float)delta));
        else CGEventSetDoubleValueField(e, f, delta);
    }
    CGEventSetIntegerValueField(e, 164, MTFloatBits((float)delta));
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}

// A dock swipe (spaces left and right, Mission Control and App Exposé up and down) is
// read from the IOHIDEvent a type 30 event carries, not from its CGEvent fields: an event
// with only the fields does nothing on macOS 27. The layout below matches what this Mac's
// trackpad produced. The Dock also ignores the event without a real timestamp. Positive
// progress is fingers moving left or up.
typedef struct __IOHIDEvent *MTHIDEventRef;
extern MTHIDEventRef IOHIDEventCreate(CFAllocatorRef, uint32_t type, uint64_t timestamp, uint32_t options);
extern void IOHIDEventSetIntegerValue(MTHIDEventRef, uint32_t field, CFIndex value);
extern void IOHIDEventSetDoubleValue(MTHIDEventRef, uint32_t field, double value);
extern void IOHIDEventSetPhase(MTHIDEventRef, uint16_t phase);
extern void IOHIDEventAppendEvent(MTHIDEventRef, MTHIDEventRef child, uint32_t options);

enum { kMTHIDVelocity = 9, kMTGestureFlavorDockPrimary = 3 };
#define MTHIDField(type, i) ((uint32_t)((type) << 16 | (i)))
enum { kMTSwipeMask = 0, kMTSwipeMotion = 1, kMTSwipeProgress = 2, kMTSwipeX = 3, kMTSwipeY = 4,
       kMTSwipeFlavor = 5 };

// SLEventSetIOHIDEvent is SkyLight's (CGEventCopyIOHIDEvent's counterpart is not exported
// by CoreGraphics), looked up once so a missing symbol only disables swipes.
static void (*MTSetHIDEvent)(CGEventRef, MTHIDEventRef);
static void MTLoadSetHIDEvent(void) {
    if (dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", RTLD_LAZY | RTLD_NOLOAD) ||
        dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", RTLD_LAZY))
        MTSetHIDEvent = (void (*)(CGEventRef, MTHIDEventRef))dlsym(RTLD_DEFAULT, "SLEventSetIOHIDEvent");
}

void MTPostDockSwipe(int axis, double progress, double step, double velocity, int phase) {
    static dispatch_once_t once;
    dispatch_once(&once, ^{ MTLoadSetHIDEvent(); });
    if (!MTSetHIDEvent) return;
    uint64_t now = mach_absolute_time();
    MTHIDEventRef h = IOHIDEventCreate(kCFAllocatorDefault, kMTHIDDockSwipe, now, 0);
    if (!h) return;
    if (phase == 1) {
        // The direction bits the trackpad sets as the swipe begins.
        CFIndex mask = axis == 1 ? (progress >= 0 ? 8 : 4) : (progress >= 0 ? 1 : 2);
        IOHIDEventSetIntegerValue(h, MTHIDField(kMTHIDDockSwipe, kMTSwipeMask), mask);
    }
    IOHIDEventSetIntegerValue(h, MTHIDField(kMTHIDDockSwipe, kMTSwipeMotion), axis); // 1 horizontal, 2 vertical
    IOHIDEventSetIntegerValue(h, MTHIDField(kMTHIDDockSwipe, kMTSwipeFlavor), kMTGestureFlavorDockPrimary);
    IOHIDEventSetDoubleValue(h, MTHIDField(kMTHIDDockSwipe, kMTSwipeProgress), progress);
    IOHIDEventSetDoubleValue(h, MTHIDField(kMTHIDDockSwipe, axis == 1 ? kMTSwipeX : kMTSwipeY), step);
    IOHIDEventSetPhase(h, (uint16_t)MTGesturePhase(phase));
    if (phase == 3) {
        // The exit speed decides whether the swipe completes or springs back.
        MTHIDEventRef v = IOHIDEventCreate(kCFAllocatorDefault, kMTHIDVelocity, now, 0);
        if (v) {
            IOHIDEventSetDoubleValue(v, MTHIDField(kMTHIDVelocity, 0), velocity);
            IOHIDEventSetDoubleValue(v, MTHIDField(kMTHIDVelocity, 1), velocity);
            IOHIDEventAppendEvent(h, v, 0);
            CFRelease(v);
        }
    }
    CGEventRef e = CGEventCreate(NULL);
    if (e) {
        CGEventSetType(e, kMTDockControlType);
        CGEventSetTimestamp(e, now);
        MTSetHIDEvent(e, h);
        CGEventPost(kCGHIDEventTap, e);
        CFRelease(e);
    }
    CFRelease(h);
}
