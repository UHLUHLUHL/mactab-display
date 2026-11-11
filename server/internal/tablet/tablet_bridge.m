#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>
#include <math.h>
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

void MTPostScroll(double dx, double dy, int phase) {
    // Pixel units with a gesture phase, like a trackpad: apps scroll smoothly and the
    // scroll goes to the view under the pointer. Wheel 1 is vertical, 2 horizontal.
    CGEventRef e = CGEventCreateScrollWheelEvent2(NULL, kCGScrollEventUnitPixel, 2,
                                                  (int32_t)lround(dy), (int32_t)lround(dx), 0);
    if (!e) return;
    CGEventSetIntegerValueField(e, kCGScrollWheelEventIsContinuous, 1);
    CGEventSetDoubleValueField(e, kCGScrollWheelEventPointDeltaAxis1, dy);
    CGEventSetDoubleValueField(e, kCGScrollWheelEventPointDeltaAxis2, dx);
    CGEventSetDoubleValueField(e, kCGScrollWheelEventFixedPtDeltaAxis1, dy);
    CGEventSetDoubleValueField(e, kCGScrollWheelEventFixedPtDeltaAxis2, dx);
    // kCGScrollPhaseBegan 1, Changed 2, Ended 4.
    int64_t ph = phase == 1 ? kCGScrollPhaseBegan : phase == 3 ? kCGScrollPhaseEnded : kCGScrollPhaseChanged;
    CGEventSetIntegerValueField(e, kCGScrollWheelEventScrollPhase, ph);
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}
