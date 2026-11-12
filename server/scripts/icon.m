// Draws the MacTab app icon: icon OUT_DIR ART writes OUT_DIR/icon_*.png for an
// .iconset. ART (scripts/icon.png, black outside the artwork) fills the macOS
// tile; the tablet's launcher icon uses the same art (res/drawable-nodpi).
#import <AppKit/AppKit.h>

static CGImageRef gArt;

static void draw(CGContextRef c, CGFloat px) {
    CGFloat k = px / 1024.0;
    CGContextScaleCTM(c, k, k);
    // Tile: macOS grid body 824 at 100, corner ~185.
    CGRect r = CGRectMake(100, 100, 824, 824);
    CGPathRef tile = CGPathCreateWithRoundedRect(r, 185, 185, NULL);
    CGContextSaveGState(c);
    CGContextSetShadowWithColor(c, CGSizeMake(0, -10), 24, [[NSColor colorWithWhite:0 alpha:0.35] CGColor]);
    CGContextAddPath(c, tile); CGContextSetRGBFillColor(c, 0, 0, 0, 1); CGContextFillPath(c);
    CGContextRestoreGState(c);
    CGContextSaveGState(c);
    CGContextAddPath(c, tile); CGContextClip(c);
    CGContextSetInterpolationQuality(c, kCGInterpolationHigh);
    CGContextDrawImage(c, r, gArt);
    CGContextRestoreGState(c);
    CGPathRelease(tile);
}

int main(int argc, char **argv) {
    @autoreleasepool {
        NSString *dir = [NSString stringWithUTF8String:argv[1]];
        NSImage *art = [[NSImage alloc] initWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
        if (!art) { fprintf(stderr, "icon: cannot read %s\n", argv[2]); return 1; }
        gArt = [art CGImageForProposedRect:NULL context:nil hints:nil];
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
