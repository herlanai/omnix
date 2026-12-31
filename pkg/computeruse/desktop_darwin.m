//go:build darwin && cgo

#import "desktop_darwin.h"
#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ImageIO/ImageIO.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>

bool ox_supported(void) {
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 140200
    if (@available(macOS 14.2, *)) return true;
#endif
    return false;
}

bool ox_has_screen(void) {
    if (@available(macOS 10.15, *)) return CGPreflightScreenCaptureAccess();
    return false;
}

bool ox_has_access(void) { return AXIsProcessTrusted(); }

// Query Accessibility again on every action. NSWorkspace's cached foreground
// application can lag a focus switch in a command-line host with no run loop.
static id attribute(AXUIElementRef element, CFStringRef name) {
    if (!element) return nil;
    if (!CFEqual(name, kAXFocusedApplicationAttribute)) AXUIElementSetMessagingTimeout(element, 1);
    CFTypeRef value = NULL;
    if (AXUIElementCopyAttributeValue(element, name, &value) != kAXErrorSuccess) return nil;
    return CFBridgingRelease(value);
}

static id focusedApp(pid_t *pid) {
    AXUIElementRef system = AXUIElementCreateSystemWide();
    if (!system) return nil;
    id app = attribute(system, kAXFocusedApplicationAttribute);
    CFRelease(system);
    if (!app || AXUIElementGetPid((__bridge AXUIElementRef)app, pid) || *pid <= 0) return nil;
    return app;
}

char *ox_frontmost(void) {
    @autoreleasepool {
        pid_t pid = 0;
        NSRunningApplication *app = nil;
        if (ox_has_access()) {
            if (focusedApp(&pid)) app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        } else {
            app = NSWorkspace.sharedWorkspace.frontmostApplication;
        }
        NSString *bundle = app.bundleIdentifier;
        return bundle ? strdup(bundle.UTF8String) : NULL;
    }
}

static NSArray *onscreen(void) {
    return CFBridgingRelease(CGWindowListCopyWindowInfo(
        kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID));
}

static bool bounds(NSDictionary *info, CGRect *rect) {
    return [info[(id)kCGWindowAlpha] doubleValue] > 0 &&
           CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)info[(id)kCGWindowBounds], rect);
}

// Accessibility and WindowServer can round the same Retina edge differently.
// Compare all four edges, then use the WindowServer origin for input.
static bool sameFrame(CGRect a, CGRect b) {
    return fabs(CGRectGetMinX(a) - CGRectGetMinX(b)) <= 0.5 &&
           fabs(CGRectGetMinY(a) - CGRectGetMinY(b)) <= 0.5 &&
           fabs(CGRectGetMaxX(a) - CGRectGetMaxX(b)) <= 0.5 &&
           fabs(CGRectGetMaxY(a) - CGRectGetMaxY(b)) <= 0.5;
}

// Avoid reading the contents of the focused document. A missing attribute
// or a different focused element (e.g. the Find field) fails the check.
bool ox_empty_text_area(const char *bundle) {
    @autoreleasepool {
        if (!ox_has_access()) return false;
        pid_t pid = 0;
        id app = focusedApp(&pid);
        if (!app) return false;
        NSString *actual = [NSRunningApplication runningApplicationWithProcessIdentifier:pid].bundleIdentifier;
        if (![actual isEqualToString:[NSString stringWithUTF8String:bundle]]) return false;
        id focus = attribute((__bridge AXUIElementRef)app, kAXFocusedUIElementAttribute);
        AXUIElementRef element = (__bridge AXUIElementRef)focus;
        if (![attribute(element, kAXRoleAttribute) isEqual:(__bridge NSString *)kAXTextAreaRole]) return false;
        id window = attribute((__bridge AXUIElementRef)app, kAXFocusedWindowAttribute);
        id owner = attribute(element, kAXWindowAttribute);
        id length = attribute(element, kAXNumberOfCharactersAttribute);
        return window && owner && CFEqual((__bridge CFTypeRef)window, (__bridge CFTypeRef)owner) &&
               [length isEqual:@0];
    }
}

bool ox_focused(const char *bundle, OXWindow *out) {
    @autoreleasepool {
        pid_t pid = 0;
        id app = focusedApp(&pid);
        if (!app) return false;
        NSString *actual = [NSRunningApplication runningApplicationWithProcessIdentifier:pid].bundleIdentifier;
        if (![actual isEqualToString:[NSString stringWithUTF8String:bundle]]) return false;
        id window = attribute((__bridge AXUIElementRef)app, kAXFocusedWindowAttribute);
        id pos = attribute((__bridge AXUIElementRef)window, kAXPositionAttribute);
        id size = attribute((__bridge AXUIElementRef)window, kAXSizeAttribute);
        CGRect frame;
        if (!pos || !size ||
            !AXValueGetValue((__bridge AXValueRef)pos, kAXValueCGPointType, &frame.origin) ||
            !AXValueGetValue((__bridge AXValueRef)size, kAXValueCGSizeType, &frame.size)) return false;
        CGDirectDisplayID display = CGMainDisplayID();
        CGRect screen = CGDisplayBounds(display);
        if (CGRectIsEmpty(frame) || !CGRectContainsRect(screen, frame)) return false;

        // Match the focused AX window to the front normal window of this PID.
        // Never silently substitute another window or take a whole-screen shot.
        for (NSDictionary *info in onscreen()) {
            CGRect box;
            if ([info[(id)kCGWindowOwnerPID] intValue] != pid ||
                [info[(id)kCGWindowLayer] intValue] != 0 || !bounds(info, &box)) continue;
            if (!sameFrame(box, frame) || !CGRectContainsRect(screen, box)) return false;
            *out = (OXWindow){pid, [info[(id)kCGWindowNumber] unsignedIntValue], display,
                box.origin.x, box.origin.y, (int)round(box.size.width), (int)round(box.size.height),
                screen.size.width, screen.size.height};
            return out->window != kCGNullWindowID;
        }
        return false;
    }
}

// Window-server ordering accounts for overlays from other applications, as
// well as sheets, menu items and other windows belonging to the target PID.
bool ox_visible(OXWindow w, int x, int y) {
    @autoreleasepool {
        if (x < 0 || y < 0 || x >= w.width || y >= w.height) return false;
        CGPoint location = CGPointMake(w.x+x, w.y+y);
        for (NSDictionary *info in onscreen()) {
            CGRect box;
            if (!bounds(info, &box) || !CGRectContainsPoint(box, location)) continue;
            return [info[(id)kCGWindowNumber] unsignedIntValue] == w.window &&
                   [info[(id)kCGWindowOwnerPID] intValue] == w.pid;
        }
        return false;
    }
}

void *ox_screenshot(OXWindow w, int *length) {
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 140200
    @autoreleasepool {
        if (@available(macOS 14.2, *)) {
            if (!ox_has_screen()) return NULL;
            dispatch_semaphore_t done = dispatch_semaphore_create(0);
            NSMutableData *data = [NSMutableData data];
            [SCShareableContent getShareableContentExcludingDesktopWindows:YES onScreenWindowsOnly:YES
                completionHandler:^(SCShareableContent *content, NSError *error) {
                    if (error) {
                        dispatch_semaphore_signal(done);
                        return;
                    }
                    for (SCWindow *window in content.windows) {
                        if (window.windowID != w.window || window.owningApplication.processID != w.pid ||
                            !sameFrame(window.frame, CGRectMake(w.x,w.y,w.width,w.height))) continue;
                        SCContentFilter *filter = [[SCContentFilter alloc] initWithDesktopIndependentWindow:window];
                        SCStreamConfiguration *cfg = [SCStreamConfiguration new];
                        cfg.width = w.width;
                        cfg.height = w.height;
                        cfg.captureResolution = SCCaptureResolutionNominal;
                        cfg.ignoreShadowsSingleWindow = YES;
                        cfg.includeChildWindows = NO;
                        cfg.showsCursor = NO;
                        [SCScreenshotManager captureImageWithFilter:filter configuration:cfg
                            completionHandler:^(CGImageRef image, NSError *error) {
                                if (!error && image && CGImageGetWidth(image) == (size_t)w.width &&
                                    CGImageGetHeight(image) == (size_t)w.height) {
                                    CGImageDestinationRef dst = CGImageDestinationCreateWithData(
                                        (__bridge CFMutableDataRef)data, CFSTR("public.jpeg"), 1, NULL);
                                    if (dst) {
                                        NSDictionary *opts = @{(id)kCGImageDestinationLossyCompressionQuality:@0.80};
                                        CGImageDestinationAddImage(dst, image, (__bridge CFDictionaryRef)opts);
                                        if (!CGImageDestinationFinalize(dst)) [data setLength:0];
                                        CFRelease(dst);
                                    }
                                }
                                dispatch_semaphore_signal(done);
                            }];
                        return;
                    }
                    dispatch_semaphore_signal(done);
                }];
            // No completion handler retains the caller's Go memory, even on timeout.
            if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 5*NSEC_PER_SEC)) ||
                !data.length || data.length > INT_MAX) return NULL;
            void *copy = malloc(data.length);
            if (!copy) return NULL;
            memcpy(copy, data.bytes, data.length);
            *length = (int)data.length;
            return copy;
        }
    }
#endif
    return NULL;
}

// Post to the bound PID, never the global HID event stream.
bool ox_mouse(OXWindow w, int action, int x, int y, int clicks) {
    const CGEventType types[] = {kCGEventMouseMoved, kCGEventLeftMouseDown,
                                 kCGEventLeftMouseDragged, kCGEventLeftMouseUp};
    CGEventRef event = CGEventCreateMouseEvent(NULL, types[action], CGPointMake(w.x+x,w.y+y), kCGMouseButtonLeft);
    if (!event) return false;
    CGEventSetFlags(event, 0);
    CGEventSetIntegerValueField(event, kCGMouseEventClickState, clicks);
    CGEventPostToPid(w.pid, event);
    CFRelease(event);
    return true;
}

bool ox_scroll(OXWindow w, int dx, int dy) {
    CGEventRef event = CGEventCreateScrollWheelEvent2(NULL, kCGScrollEventUnitPixel, 2, -dy, -dx, 0);
    if (!event) return false;
    CGEventSetFlags(event, 0);
    CGEventSetLocation(event, CGPointMake(w.x+w.width/2, w.y+w.height/2));
    CGEventPostToPid(w.pid, event);
    CFRelease(event);
    return true;
}

bool ox_key(OXWindow w, uint16_t code, bool shift, bool command, const uint16_t *text, int n) {
    CGEventRef down = CGEventCreateKeyboardEvent(NULL, code, true);
    CGEventRef up = CGEventCreateKeyboardEvent(NULL, code, false);
    if (down && up) {
        CGEventFlags flags = (shift ? kCGEventFlagMaskShift : 0) | (command ? kCGEventFlagMaskCommand : 0);
        CGEventSetFlags(down, flags);
        CGEventSetFlags(up, flags);
        if (text && n) {
            CGEventKeyboardSetUnicodeString(down, n, text);
            CGEventKeyboardSetUnicodeString(up, n, text);
        }
        CGEventPostToPid(w.pid, down);
        CGEventPostToPid(w.pid, up);
    }
    if (down) CFRelease(down);
    if (up) CFRelease(up);
    return down && up;
}
