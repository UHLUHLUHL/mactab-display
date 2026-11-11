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

static NSString *symbolFor(int state) {
    switch (state) {
    case 1: return @"rectangle.on.rectangle";
    case 2: return @"exclamationmark.triangle";
    default: return @"rectangle.dashed";
    }
}

static void applyIcon(void) {
    NSImage *img = [NSImage imageWithSystemSymbolName:symbolFor(gIcon) accessibilityDescription:@"MacTab"];
    img.template = YES;
    gItem.button.image = img;
}

static void fill(NSMenu *menu, NSArray *items) {
    for (NSDictionary *d in items) {
        if ([d[@"separator"] boolValue]) { [menu addItem:[NSMenuItem separatorItem]]; continue; }
        NSMenuItem *mi = [[NSMenuItem alloc] initWithTitle:d[@"title"] ?: @"" action:nil keyEquivalent:@""];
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

int MBApprove(const char *title, const char *message, int timeoutSec) {
    NSString *t = [NSString stringWithUTF8String:title], *m = [NSString stringWithUTF8String:message];
    __block NSModalResponse r = NSModalResponseAbort;
    dispatch_sync(dispatch_get_main_queue(), ^{
        NSAlert *a = [NSAlert new];
        a.messageText = t;
        a.informativeText = m;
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
