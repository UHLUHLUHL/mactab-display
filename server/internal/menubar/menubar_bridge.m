#import <AppKit/AppKit.h>
#import <ServiceManagement/ServiceManagement.h>
#include "menubar_bridge.h"
#include "_cgo_export.h"

@interface MBTarget : NSObject
- (void)pick:(NSMenuItem *)item;
@end
@implementation MBTarget
- (void)pick:(NSMenuItem *)item {
    NSArray *av = item.representedObject;
    mbAction((char *)[av[0] UTF8String], (char *)[av[1] UTF8String]);
}
@end

static NSStatusItem *gItem;
static MBTarget *gTarget;
static NSString *gPendingMenu;
static int gIcon;

static void mbAddSmoothClosedPath(CGMutablePathRef path, const CGPoint *pts, size_t n) {
    if (n < 3) return;
    CGPoint mid0 = CGPointMake((pts[n - 1].x + pts[0].x) * 0.5, (pts[n - 1].y + pts[0].y) * 0.5);
    CGPathMoveToPoint(path, NULL, mid0.x, mid0.y);
    for (size_t i = 0; i < n; i++) {
        CGPoint cur = pts[i];
        CGPoint next = pts[(i + 1) % n];
        CGPoint mid = CGPointMake((cur.x + next.x) * 0.5, (cur.y + next.y) * 0.5);
        CGPathAddQuadCurveToPoint(path, NULL, cur.x, cur.y, mid.x, mid.y);
    }
    CGPathCloseSubpath(path);
}

static NSImage *statusIconFor(int state) {
    // Monochrome line-art silhouette of MacTab's Apple + Android icon at 18x18pt.
    // Template rendering lets macOS tint the alpha mask cleanly (white on dark menu bars).
    NSImage *img = [NSImage imageWithSize:NSMakeSize(18.0, 18.0) flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
        static const CGPoint appleBody[] = {
            {11.14, 1.01}, {12.05, 1.41}, {12.95, 2.50}, {12.50, 2.42}, {11.95, 2.53}, {11.55, 2.92},
            {11.46, 3.48}, {11.88, 4.10}, {13.20, 4.86}, {13.22, 5.20}, {12.32, 6.54}, {12.04, 7.61},
            {12.28, 9.12}, {13.22, 10.52}, {13.22, 10.75}, {11.42, 11.87}, {11.25, 12.28}, {11.40, 12.86},
            {11.11, 12.94}, {10.29, 12.85}, {8.91, 12.16}, {8.14, 12.03}, {6.14, 12.94}, {4.91, 13.02},
            {4.16, 12.81}, {3.09, 12.12}, {2.34, 11.29}, {1.81, 10.37}, {1.44, 9.18}, {1.38, 8.02},
            {1.98, 5.68}, {3.48, 2.95}, {4.59, 1.58}, {5.52, 1.02}, {6.16, 1.02}, {7.67, 1.65},
            {8.59, 1.73}, {10.25, 1.11}, {11.13, 1.00}
        };
        static const CGPoint appleLeaf[] = {
            {8.26, 12.75}, {9.19, 12.96}, {10.14, 13.56}, {10.90, 14.41}, {11.51, 15.55}, {11.70, 16.58},
            {11.58, 17.00}, {10.55, 16.85}, {9.39, 16.14}, {8.58, 15.25}, {8.02, 14.19}, {7.91, 12.97},
            {8.01, 12.76}, {8.25, 12.74}
        };
        static const CGPoint androidBody[] = {
            {12.49, 2.45}, {13.41, 2.83}, {14.17, 3.57}, {14.32, 4.22}, {14.13, 4.67}, {15.25, 5.85},
            {15.72, 6.85}, {15.92, 8.06}, {15.70, 9.28}, {15.22, 10.15}, {14.06, 11.18}, {14.17, 11.78},
            {13.91, 12.30}, {12.55, 13.22}, {12.12, 13.28}, {11.60, 13.09}, {11.27, 12.56}, {11.48, 11.81},
            {12.85, 10.96}, {13.48, 10.77}, {12.39, 9.33}, {12.04, 7.78}, {12.19, 6.92}, {12.54, 6.13},
            {13.63, 4.92}, {13.26, 4.87}, {11.90, 4.10}, {11.59, 3.78}, {11.46, 3.38}, {11.75, 2.68},
            {12.48, 2.44}
        };

        CGContextRef c = [[NSGraphicsContext currentContext] CGContext];
        CGContextSaveGState(c);
        CGMutablePathRef outline = CGPathCreateMutable();
        mbAddSmoothClosedPath(outline, appleBody, sizeof(appleBody) / sizeof(appleBody[0]));
        mbAddSmoothClosedPath(outline, appleLeaf, sizeof(appleLeaf) / sizeof(appleLeaf[0]));
        mbAddSmoothClosedPath(outline, androidBody, sizeof(androidBody) / sizeof(androidBody[0]));

        CGContextSetRGBStrokeColor(c, 0.0, 0.0, 0.0, 1.0);
        CGContextSetRGBFillColor(c, 0.0, 0.0, 0.0, 1.0);
        CGContextSetLineWidth(c, 1.22);
        CGContextSetLineJoin(c, kCGLineJoinRound);
        CGContextSetLineCap(c, kCGLineCapRound);
        CGContextAddPath(c, outline);
        CGContextStrokePath(c);
        CGPathRelease(outline);

        // Android antennae
        CGContextMoveToPoint(c, 15.22, 10.02);
        CGContextAddLineToPoint(c, 16.58, 10.92);
        CGContextMoveToPoint(c, 15.22, 6.12);
        CGContextAddLineToPoint(c, 16.58, 5.22);
        CGContextStrokePath(c);

        // Android eyes
        const CGFloat eyeR = 0.64;
        CGContextFillEllipseInRect(c, CGRectMake(14.05 - eyeR, 9.26 - eyeR, eyeR * 2.0, eyeR * 2.0));
        CGContextFillEllipseInRect(c, CGRectMake(14.05 - eyeR, 6.89 - eyeR, eyeR * 2.0, eyeR * 2.0));

        // Attention indicator (! badge in upper-left empty corner) when permissions or errors need action
        if (state == 2) {
            CGContextSetLineWidth(c, 1.45);
            CGContextMoveToPoint(c, 2.2, 16.6);
            CGContextAddLineToPoint(c, 2.2, 14.3);
            CGContextStrokePath(c);
            const CGFloat dotR = 0.72;
            CGContextFillEllipseInRect(c, CGRectMake(2.2 - dotR, 12.6 - dotR, dotR * 2.0, dotR * 2.0));
        }

        CGContextRestoreGState(c);
        return YES;
    }];
    img.template = YES;
    return img;
}

static void applyIcon(void) {
    NSImage *img = statusIconFor(gIcon);
    gItem.button.image = img;
}

static NSColor *toneColor(NSString *tone) {
    if ([tone isEqual:@"ok"]) return NSColor.systemGreenColor;
    if ([tone isEqual:@"warn"]) return NSColor.systemOrangeColor;
    return [NSColor.labelColor colorWithAlphaComponent:0.6];
}

// The menu's header: a round badge in the state's colour, the state in bold and one line under it.
// Everything is drawn in drawRect so the system colours follow the menu's light or dark appearance.
@interface MBStatusView : NSView
@property(nonatomic, copy) NSString *title, *detail, *tone, *symbol;
@end
@implementation MBStatusView
static const CGFloat kStatusPad = 14, kStatusBadge = 30, kStatusGap = 10, kStatusHeight = 52;
+ (NSFont *)titleFont { return [NSFont systemFontOfSize:13 weight:NSFontWeightSemibold]; }
+ (NSFont *)detailFont { return [NSFont systemFontOfSize:11]; }
- (instancetype)initWithInfo:(NSDictionary *)d {
    NSString *title = d[@"title"] ?: @"", *detail = d[@"detail"] ?: @"";
    CGFloat text = MAX([title sizeWithAttributes:@{NSFontAttributeName: MBStatusView.titleFont}].width,
                       [detail sizeWithAttributes:@{NSFontAttributeName: MBStatusView.detailFont}].width);
    CGFloat w = MAX(250.0, ceil(kStatusPad + kStatusBadge + kStatusGap + text + kStatusPad));
    if ((self = [super initWithFrame:NSMakeRect(0, 0, w, kStatusHeight)])) {
        _title = title; _detail = detail; _tone = d[@"tone"] ?: @""; _symbol = d[@"symbol"] ?: @"";
        self.autoresizingMask = NSViewWidthSizable;
    }
    return self;
}
- (void)drawRect:(NSRect)dirty {
    NSColor *tone = toneColor(_tone);
    BOOL idle = !_tone.length;
    NSRect badge = NSMakeRect(kStatusPad, (kStatusHeight - kStatusBadge) / 2, kStatusBadge, kStatusBadge);
    [(idle ? [NSColor.labelColor colorWithAlphaComponent:0.08] : [tone colorWithAlphaComponent:0.18]) setFill];
    [[NSBezierPath bezierPathWithOvalInRect:badge] fill];
    NSImageSymbolConfiguration *cfg = [[NSImageSymbolConfiguration configurationWithPointSize:14 weight:NSFontWeightMedium]
        configurationByApplyingConfiguration:[NSImageSymbolConfiguration configurationWithPaletteColors:@[tone]]];
    NSImage *im = [[NSImage imageWithSystemSymbolName:_symbol accessibilityDescription:nil] imageWithSymbolConfiguration:cfg];
    if (im) {
        NSSize s = im.size;
        [im drawInRect:NSMakeRect(NSMidX(badge) - s.width / 2, NSMidY(badge) - s.height / 2, s.width, s.height)];
    }
    CGFloat x = NSMaxX(badge) + kStatusGap;
    NSDictionary *ta = @{NSFontAttributeName: MBStatusView.titleFont, NSForegroundColorAttributeName: NSColor.labelColor};
    NSDictionary *da = @{NSFontAttributeName: MBStatusView.detailFont, NSForegroundColorAttributeName: NSColor.secondaryLabelColor};
    if (_detail.length) {
        [_title drawAtPoint:NSMakePoint(x, kStatusHeight / 2 + 1) withAttributes:ta];
        [_detail drawAtPoint:NSMakePoint(x, kStatusHeight / 2 - 15) withAttributes:da];
    } else {
        [_title drawAtPoint:NSMakePoint(x, (kStatusHeight - [_title sizeWithAttributes:ta].height) / 2) withAttributes:ta];
    }
}
@end

static void fill(NSMenu *menu, NSArray *items) {
    // Current values sit in one right-aligned column: a tab stop past the widest title and value.
    NSFont *font = [NSFont menuFontOfSize:0];
    NSDictionary *fa = @{NSFontAttributeName: font};
    CGFloat tab = 0;
    for (NSDictionary *d in items) {
        NSString *detail = d[@"detail"];
        if (![d[@"kind"] length] && detail.length)
            tab = MAX(tab, ceil([d[@"title"] ?: @"" sizeWithAttributes:fa].width + 28.0 + [detail sizeWithAttributes:fa].width));
    }
    NSMutableParagraphStyle *para = [NSMutableParagraphStyle new];
    para.tabStops = @[[[NSTextTab alloc] initWithTextAlignment:NSTextAlignmentRight location:tab options:@{}]];

    for (NSDictionary *d in items) {
        if ([d[@"separator"] boolValue]) { [menu addItem:[NSMenuItem separatorItem]]; continue; }
        NSString *kind = d[@"kind"], *title = d[@"title"] ?: @"";
        if ([kind isEqual:@"status"]) {
            NSMenuItem *si = [NSMenuItem new];
            si.view = [[MBStatusView alloc] initWithInfo:d];
            [menu addItem:si];
            continue;
        }
        if ([kind isEqual:@"header"]) { [menu addItem:[NSMenuItem sectionHeaderWithTitle:title]]; continue; }
        NSMenuItem *mi = [[NSMenuItem alloc] initWithTitle:title action:nil keyEquivalent:@""];
        NSArray *sub = d[@"sub"];
        if ([sub isKindOfClass:[NSArray class]] && sub.count) {
            NSMenu *sm = [[NSMenu alloc] initWithTitle:mi.title];
            sm.autoenablesItems = NO;
            fill(sm, sub);
            mi.submenu = sm;
        } else if ([d[@"action"] length] && ![d[@"disabled"] boolValue]) {
            mi.target = gTarget;
            mi.action = @selector(pick:);
            mi.representedObject = @[d[@"action"], d[@"value"] ?: @""];
        }
        mi.enabled = ![d[@"disabled"] boolValue];
        mi.state = [d[@"checked"] boolValue] ? NSControlStateValueOn : NSControlStateValueOff;
        NSString *detail = d[@"detail"];
        if (detail.length) {
            NSMutableAttributedString *s = [[NSMutableAttributedString alloc]
                initWithString:[NSString stringWithFormat:@"%@\t%@", title, detail]
                    attributes:@{NSFontAttributeName: font, NSParagraphStyleAttributeName: para}];
            [s addAttribute:NSForegroundColorAttributeName value:NSColor.secondaryLabelColor
                      range:NSMakeRange(title.length + 1, detail.length)];
            mi.attributedTitle = s;
        }
        [menu addItem:mi];
    }
}

static void applyMenu(NSString *json) {
    NSArray *items = [NSJSONSerialization JSONObjectWithData:[json dataUsingEncoding:NSUTF8StringEncoding] options:0 error:nil];
    NSMenu *menu = [[NSMenu alloc] initWithTitle:@"MacTab"];
    menu.autoenablesItems = NO;
    if ([items isKindOfClass:[NSArray class]]) fill(menu, items);
    gItem.menu = menu;
}

void MBRun(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        gTarget = [MBTarget new];
        gItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
        gItem.button.toolTip = @"MacTab";
        applyIcon();
        if (gPendingMenu) applyMenu(gPendingMenu);
        mbReady();
        [NSApp run];
    }
}

void MBSetMenu(const char *json) {
    NSString *s = [NSString stringWithUTF8String:json];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gItem) applyMenu(s); else gPendingMenu = s;
    });
}

void MBSetIcon(int state) {
    dispatch_async(dispatch_get_main_queue(), ^{ gIcon = state; if (gItem) applyIcon(); });
}

// The pairing digits, large and evenly spaced on a quiet plate, for the alert's accessory view.
static NSView *codeView(NSString *code) {
    NSString *shown = code.length == 6 ? [NSString stringWithFormat:@"%@ %@", [code substringToIndex:3], [code substringFromIndex:3]] : code;
    NSBox *plate = [[NSBox alloc] initWithFrame:NSMakeRect(0, 0, 228, 64)];
    plate.boxType = NSBoxCustom; plate.titlePosition = NSNoTitle; plate.borderWidth = 0; plate.cornerRadius = 12;
    plate.fillColor = [NSColor.labelColor colorWithAlphaComponent:0.07];
    plate.contentViewMargins = NSZeroSize;
    NSMutableParagraphStyle *centre = [NSMutableParagraphStyle new];
    centre.alignment = NSTextAlignmentCenter;
    NSTextField *digits = [NSTextField labelWithAttributedString:[[NSAttributedString alloc] initWithString:shown attributes:@{
        NSFontAttributeName: [NSFont monospacedDigitSystemFontOfSize:32 weight:NSFontWeightMedium],
        NSKernAttributeName: @3.0, NSForegroundColorAttributeName: NSColor.labelColor, NSParagraphStyleAttributeName: centre}]];
    CGFloat h = digits.fittingSize.height;
    digits.frame = NSMakeRect(0, (64 - h) / 2, 228, h);
    [plate.contentView addSubview:digits];
    return plate;
}

int MBApprove(const char *title, const char *message, const char *code, int timeoutSec) {
    NSString *t = [NSString stringWithUTF8String:title], *m = [NSString stringWithUTF8String:message];
    NSString *digits = [NSString stringWithUTF8String:code];
    __block NSModalResponse r = NSModalResponseAbort;
    dispatch_sync(dispatch_get_main_queue(), ^{
        NSAlert *a = [NSAlert new];
        a.messageText = t;
        a.informativeText = m;
        if (digits.length) a.accessoryView = codeView(digits);
        [a addButtonWithTitle:@"승인"];
        [a addButtonWithTitle:@"거부"];
        a.window.level = NSFloatingWindowLevel;
        [NSApp activateIgnoringOtherApps:YES];
        NSTimer *timer = [NSTimer timerWithTimeInterval:timeoutSec repeats:NO block:^(NSTimer *tm) { [NSApp abortModal]; }];
        [[NSRunLoop mainRunLoop] addTimer:timer forMode:NSModalPanelRunLoopMode];
        r = [a runModal];
        [timer invalidate];
    });
    return r == NSAlertFirstButtonReturn;
}

void MBOpenURL(const char *url) {
    NSString *s = [NSString stringWithUTF8String:url];
    dispatch_async(dispatch_get_main_queue(), ^{ [[NSWorkspace sharedWorkspace] openURL:[NSURL URLWithString:s]]; });
}

int MBLoginItem(int set) {
    SMAppService *svc = [SMAppService mainAppService];
    if (set >= 0) {
        NSError *e = nil;
        BOOL ok = set ? [svc registerAndReturnError:&e] : [svc unregisterAndReturnError:&e];
        if (!ok) NSLog(@"mactab: login item %s: %@", set ? "register" : "unregister", e.localizedDescription);
    }
    return svc.status == SMAppServiceStatusEnabled ? 1 : 0;
}
