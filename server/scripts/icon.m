// Draws the MacTab app icon: icon OUT_DIR writes OUT_DIR/icon_*.png for an
// .iconset. A tablet outline with one pen stroke on an indigo tile; the same
// geometry is in client/.../res/drawable/ic_launcher_foreground.xml.
#import <AppKit/AppKit.h>

static void draw(CGContextRef c, CGFloat px) {
    CGFloat k = px / 1024.0;
    CGContextScaleCTM(c, k, k);
    CGContextTranslateCTM(c, 0, 1024); CGContextScaleCTM(c, 1, -1); // y down, like the SVG-style numbers below
    // Tile: macOS grid body 824 at 100, corner ~185.
    CGPathRef tile = CGPathCreateWithRoundedRect(CGRectMake(100, 100, 824, 824), 185, 185, NULL);
    CGContextSaveGState(c);
    CGContextSetShadowWithColor(c, CGSizeMake(0, 10), 24, [[NSColor colorWithWhite:0 alpha:0.35] CGColor]);
    CGContextAddPath(c, tile); CGContextSetRGBFillColor(c, 0.11, 0.16, 0.29, 1); CGContextFillPath(c);
    CGContextRestoreGState(c);
    CGContextSaveGState(c);
    CGContextAddPath(c, tile); CGContextClip(c);
    CGFloat comps[] = {0.106, 0.165, 0.290, 1, 0.227, 0.184, 0.478, 1};
    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGGradientRef g = CGGradientCreateWithColorComponents(cs, comps, NULL, 2);
    CGContextDrawLinearGradient(c, g, CGPointMake(512, 100), CGPointMake(512, 924), 0);
    CGGradientRelease(g); CGColorSpaceRelease(cs);
    CGContextRestoreGState(c);
    CGPathRelease(tile);
    // Tablet outline.
    CGPathRef tab = CGPathCreateWithRoundedRect(CGRectMake(262, 322, 500, 380), 48, 48, NULL);
    CGContextAddPath(c, tab); CGContextSetRGBStrokeColor(c, 1, 1, 1, 1); CGContextSetLineWidth(c, 36); CGContextStrokePath(c);
    CGPathRelease(tab);
    // Pen stroke.
    CGContextMoveToPoint(c, 340, 600);
    CGContextAddCurveToPoint(c, 420, 420, 520, 700, 690, 440);
    CGContextSetRGBStrokeColor(c, 0.37, 0.90, 0.82, 1); CGContextSetLineWidth(c, 40); CGContextSetLineCap(c, kCGLineCapRound);
    CGContextStrokePath(c);
}

int main(int argc, char **argv) {
    @autoreleasepool {
        NSString *dir = [NSString stringWithUTF8String:argv[1]];
        int sizes[] = {16, 32, 128, 256, 512};
        for (int i = 0; i < 5; i++) for (int scale = 1; scale <= 2; scale++) {
            int px = sizes[i] * scale;
            CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
            CGContextRef c = CGBitmapContextCreate(NULL, px, px, 8, 0, cs, (CGBitmapInfo)kCGImageAlphaPremultipliedLast);
            CGColorSpaceRelease(cs);
            draw(c, px);
            CGImageRef img = CGBitmapContextCreateImage(c);
            NSBitmapImageRep *rep = [[NSBitmapImageRep alloc] initWithCGImage:img];
            NSString *name = scale == 1 ? [NSString stringWithFormat:@"icon_%dx%d.png", sizes[i], sizes[i]]
                                        : [NSString stringWithFormat:@"icon_%dx%d@2x.png", sizes[i], sizes[i]];
            [[rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}] writeToFile:[dir stringByAppendingPathComponent:name] atomically:YES];
            CGImageRelease(img); CGContextRelease(c);
        }
    }
    return 0;
}
