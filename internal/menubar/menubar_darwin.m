//go:build darwin

#import "menubar_darwin.h"
#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>

static menubar_action_cb g_cb = NULL;
static menubar_extend_cb g_extend_cb = NULL;
static menubar_profile_cb g_profile_cb = NULL;
static NSStatusItem *g_statusItem = nil;
static NSMenuItem *g_statusMenuItem = nil;
static NSMenuItem *g_kvmToggleItem = nil;
static NSMenuItem *g_profRootItem = nil;
static NSMenu *g_profilesMenu = nil;
static NSMenuItem *g_gazeMenuItem = nil;
static NSMenuItem *g_edgeMenuItem = nil;
static NSMenuItem *g_owlMenuItem = nil;
static NSMenuItem *g_calMenuItem = nil;
static NSMenuItem *g_clientsMenuItem = nil;
static NSMenuItem *g_layoutMenuItem = nil;
static NSMenuItem *g_extendRootItem = nil;
static NSMenu *g_extendMenu = nil;
static NSMenuItem *g_stopExtendItem = nil;
static BOOL g_kvmEnabled = YES;
static NSMenuItem *g_loginMenuItem = nil;
static id g_delegate = nil;
static NSWindow *g_hudWindow = nil;
static WKWebView *g_webView = nil;

@interface OwlKVMMenuDelegate : NSObject <NSApplicationDelegate>
@end

@implementation OwlKVMMenuDelegate

- (void)onToggleKVM:(id)sender     { (void)sender; if (g_cb) g_cb(MB_ACTION_TOGGLE_KVM); }
- (void)onToggleGaze:(id)sender    { (void)sender; if (g_cb) g_cb(MB_ACTION_TOGGLE_GAZE); }
- (void)onToggleEdge:(id)sender    { (void)sender; if (g_cb) g_cb(MB_ACTION_TOGGLE_EDGE); }
- (void)onToggleOwl:(id)sender     { (void)sender; if (g_cb) g_cb(MB_ACTION_TOGGLE_OWL); }
- (void)onCalibrate:(id)sender     { (void)sender; if (g_cb) g_cb(MB_ACTION_CALIBRATE); }
- (void)onOwnerSettings:(id)sender { (void)sender; if (g_cb) g_cb(MB_ACTION_OWNER_SETTINGS); }
- (void)onClients:(id)sender       { (void)sender; if (g_cb) g_cb(MB_ACTION_CLIENTS); }
- (void)onLayout:(id)sender        { (void)sender; if (g_cb) g_cb(MB_ACTION_LAYOUT); }
- (void)onProfiles:(id)sender      { (void)sender; if (g_cb) g_cb(MB_ACTION_PROFILES); }
- (void)onProfilePick:(NSMenuItem *)sender {
    if (!g_profile_cb) return;
    NSString *pid = sender.representedObject;
    if (![pid isKindOfClass:[NSString class]] || pid.length == 0) return;
    g_profile_cb((char *)[pid UTF8String]);
}
- (void)onStopExtend:(id)sender    { (void)sender; if (g_cb) g_cb(MB_ACTION_STOP_EXTEND); }
- (void)onExtendPick:(NSMenuItem *)sender {
    if (!g_extend_cb) return;
    NSDictionary *info = sender.representedObject;
    if (![info isKindOfClass:[NSDictionary class]]) return;
    NSString *dev = info[@"device"] ?: @"";
    NSString *mon = info[@"monitor"] ?: @"";
    g_extend_cb((char *)[dev UTF8String], (char *)[mon UTF8String]);
}
- (void)onOpenConfig:(id)sender { (void)sender; if (g_cb) g_cb(MB_ACTION_OPEN_CONFIG); }
- (void)onOpenA11y:(id)sender   { (void)sender; if (g_cb) g_cb(MB_ACTION_OPEN_A11Y); }
- (void)onOpenCam:(id)sender    { (void)sender; if (g_cb) g_cb(MB_ACTION_OPEN_CAM); }
- (void)onToggleLogin:(id)sender{ (void)sender; if (g_cb) g_cb(MB_ACTION_TOGGLE_LOGIN); }
- (void)onQuit:(id)sender       { (void)sender; if (g_cb) g_cb(MB_ACTION_QUIT); }

static NSImage *draw_owl_icon(int eye_dir) {
    // eye_dir: -1 = left, 0 = center, +1 = right
    NSSize size = NSMakeSize(18, 18);
    NSImage *img = [NSImage imageWithSize:size flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
        (void)dstRect;
        [[NSColor labelColor] setStroke];
        [[NSColor labelColor] setFill];

        // Owl head silhouette with subtle ear tufts
        NSBezierPath *head = [NSBezierPath bezierPath];
        [head setLineWidth:1.5];
        [head moveToPoint:NSMakePoint(3.0, 14.5)];
        [head lineToPoint:NSMakePoint(5.2, 12.6)];
        [head lineToPoint:NSMakePoint(12.8, 12.6)];
        [head lineToPoint:NSMakePoint(15.0, 14.5)];
        [head curveToPoint:NSMakePoint(16.0, 8.2) controlPoint1:NSMakePoint(16.2, 12.5) controlPoint2:NSMakePoint(16.2, 10.2)];
        [head curveToPoint:NSMakePoint(9.0, 2.0) controlPoint1:NSMakePoint(15.5, 4.2) controlPoint2:NSMakePoint(12.5, 2.0)];
        [head curveToPoint:NSMakePoint(2.0, 8.2) controlPoint1:NSMakePoint(5.5, 2.0) controlPoint2:NSMakePoint(2.5, 4.2)];
        [head curveToPoint:NSMakePoint(3.0, 14.5) controlPoint1:NSMakePoint(1.8, 10.2) controlPoint2:NSMakePoint(1.8, 12.5)];
        [head closePath];
        [head stroke];

        // Two circular eye rims
        NSBezierPath *leftEye = [NSBezierPath bezierPathWithOvalInRect:NSMakeRect(3.6, 6.4, 4.6, 4.6)];
        [leftEye setLineWidth:1.3];
        [leftEye stroke];
        NSBezierPath *rightEye = [NSBezierPath bezierPathWithOvalInRect:NSMakeRect(9.8, 6.4, 4.6, 4.6)];
        [rightEye setLineWidth:1.3];
        [rightEye stroke];

        // Pupils shift left / center / right based on active target!
        CGFloat dx = (eye_dir < 0) ? -0.9 : (eye_dir > 0 ? 0.9 : 0.0);
        [[NSBezierPath bezierPathWithOvalInRect:NSMakeRect(5.1 + dx, 7.9, 1.8, 1.8)] fill];
        [[NSBezierPath bezierPathWithOvalInRect:NSMakeRect(11.3 + dx, 7.9, 1.8, 1.8)] fill];

        // Tiny beak triangle
        NSBezierPath *beak = [NSBezierPath bezierPath];
        [beak moveToPoint:NSMakePoint(9.0, 4.3)];
        [beak lineToPoint:NSMakePoint(7.8, 6.1)];
        [beak lineToPoint:NSMakePoint(10.2, 6.1)];
        [beak closePath];
        [beak fill];
        return YES;
    }];
    [img setTemplate:YES];
    return img;
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    (void)notification;
    g_statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    g_statusItem.button.image = draw_owl_icon(0);
    g_statusItem.button.imagePosition = NSImageLeft;
    g_statusItem.button.title = @" …";

    NSMenu *menu = [[NSMenu alloc] init];

    g_statusMenuItem = [[NSMenuItem alloc] initWithTitle:@"Status: Connecting..." action:nil keyEquivalent:@""];
    g_statusMenuItem.enabled = NO;
    [menu addItem:g_statusMenuItem];

    g_kvmToggleItem = [[NSMenuItem alloc] initWithTitle:@"OwlKVM: ON" action:@selector(onToggleKVM:) keyEquivalent:@""];
    g_kvmToggleItem.target = self;
    g_kvmToggleItem.state = NSControlStateValueOn;
    [menu addItem:g_kvmToggleItem];

    g_profRootItem = [[NSMenuItem alloc] initWithTitle:@"Switch Profile" action:nil keyEquivalent:@""];
    g_profilesMenu = [[NSMenu alloc] init];
    g_profRootItem.submenu = g_profilesMenu;
    [menu addItem:g_profRootItem];

    NSMenuItem *manageProf = [[NSMenuItem alloc] initWithTitle:@"Profiles & Role (Server / Client)..." action:@selector(onProfiles:) keyEquivalent:@"p"];
    manageProf.target = self;
    [menu addItem:manageProf];

    [menu addItem:[NSMenuItem separatorItem]];

    g_gazeMenuItem = [[NSMenuItem alloc] initWithTitle:@"Gaze Tracking: OFF" action:@selector(onToggleGaze:) keyEquivalent:@"g"];
    g_gazeMenuItem.target = self;
    [menu addItem:g_gazeMenuItem];

    g_edgeMenuItem = [[NSMenuItem alloc] initWithTitle:@"Mouse Edge-Switching: OFF" action:@selector(onToggleEdge:) keyEquivalent:@"e"];
    g_edgeMenuItem.target = self;
    [menu addItem:g_edgeMenuItem];

    g_owlMenuItem = [[NSMenuItem alloc] initWithTitle:@"OwlWatch: OFF" action:@selector(onToggleOwl:) keyEquivalent:@"o"];
    g_owlMenuItem.target = self;
    [menu addItem:g_owlMenuItem];

    [menu addItem:[NSMenuItem separatorItem]];

    g_calMenuItem = [[NSMenuItem alloc] initWithTitle:@"Calibrate Gaze..." action:@selector(onCalibrate:) keyEquivalent:@""];
    g_calMenuItem.target = self;
    [menu addItem:g_calMenuItem];

    NSMenuItem *ownerItem = [[NSMenuItem alloc] initWithTitle:@"OwlWatch Settings..." action:@selector(onOwnerSettings:) keyEquivalent:@""];
    ownerItem.target = self;
    [menu addItem:ownerItem];

    g_clientsMenuItem = [[NSMenuItem alloc] initWithTitle:@"Clients & Shortcuts..." action:@selector(onClients:) keyEquivalent:@""];
    g_clientsMenuItem.target = self;
    [menu addItem:g_clientsMenuItem];

    g_layoutMenuItem = [[NSMenuItem alloc] initWithTitle:@"Desk Layout & Edges..." action:@selector(onLayout:) keyEquivalent:@""];
    g_layoutMenuItem.target = self;
    [menu addItem:g_layoutMenuItem];

    g_extendRootItem = [[NSMenuItem alloc] initWithTitle:@"Extend Display To" action:nil keyEquivalent:@""];
    g_extendMenu = [[NSMenu alloc] init];
    NSMenuItem *placeholder = [[NSMenuItem alloc] initWithTitle:@"Waiting for devices..." action:nil keyEquivalent:@""];
    placeholder.enabled = NO;
    [g_extendMenu addItem:placeholder];
    g_extendRootItem.submenu = g_extendMenu;
    [menu addItem:g_extendRootItem];

    g_stopExtendItem = [[NSMenuItem alloc] initWithTitle:@"⏹ Stop Extending Display" action:@selector(onStopExtend:) keyEquivalent:@""];
    g_stopExtendItem.target = self;
    g_stopExtendItem.hidden = YES;
    [menu addItem:g_stopExtendItem];

    [menu addItem:[NSMenuItem separatorItem]];

    NSMenuItem *cfgItem = [[NSMenuItem alloc] initWithTitle:@"Open Profiles Config (profiles.yaml)" action:@selector(onOpenConfig:) keyEquivalent:@","];
    cfgItem.target = self;
    [menu addItem:cfgItem];

    NSMenuItem *a11yItem = [[NSMenuItem alloc] initWithTitle:@"Open Accessibility Settings" action:@selector(onOpenA11y:) keyEquivalent:@""];
    a11yItem.target = self;
    [menu addItem:a11yItem];

    NSMenuItem *camItem = [[NSMenuItem alloc] initWithTitle:@"Open Camera Settings" action:@selector(onOpenCam:) keyEquivalent:@""];
    camItem.target = self;
    [menu addItem:camItem];

    [menu addItem:[NSMenuItem separatorItem]];

    g_loginMenuItem = [[NSMenuItem alloc] initWithTitle:@"Launch at Login" action:@selector(onToggleLogin:) keyEquivalent:@""];
    g_loginMenuItem.target = self;
    [menu addItem:g_loginMenuItem];

    [menu addItem:[NSMenuItem separatorItem]];

    NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"Quit OwlKVM" action:@selector(onQuit:) keyEquivalent:@"q"];
    quitItem.target = self;
    [menu addItem:quitItem];

    g_statusItem.menu = menu;
}

@end

void menubar_run(menubar_action_cb cb, menubar_extend_cb extend_cb, menubar_profile_cb profile_cb) {
    @autoreleasepool {
        g_cb = cb;
        g_extend_cb = extend_cb;
        g_profile_cb = profile_cb;
        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyAccessory];
        OwlKVMMenuDelegate *delegate = [[OwlKVMMenuDelegate alloc] init];
        g_delegate = delegate;
        [app setDelegate:delegate];
        [app run];
    }
}

void menubar_update_profiles(const char *json_str) {
    if (!json_str) return;
    NSString *str = [NSString stringWithUTF8String:json_str];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!g_profilesMenu) return;
        NSData *data = [str dataUsingEncoding:NSUTF8StringEncoding];
        NSDictionary *st = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
        if (![st isKindOfClass:[NSDictionary class]]) return;
        NSString *activeID = st[@"active_profile"] ?: @"";
        NSArray *profs = st[@"profiles"];
        [g_profilesMenu removeAllItems];
        if (![profs isKindOfClass:[NSArray class]] || profs.count == 0) {
            NSMenuItem *empty = [[NSMenuItem alloc] initWithTitle:@"No profiles" action:nil keyEquivalent:@""];
            empty.enabled = NO;
            [g_profilesMenu addItem:empty];
            return;
        }
        for (NSDictionary *p in profs) {
            NSString *pid = p[@"id"] ?: @"";
            NSString *name = p[@"name"] ?: pid;
            NSString *role = [(p[@"role"] ?: @"client") uppercaseString];
            NSString *lbl = [NSString stringWithFormat:@"[%@] %@", role, name];
            NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:lbl action:@selector(onProfilePick:) keyEquivalent:@""];
            item.target = g_delegate;
            item.representedObject = pid;
            item.state = [pid isEqualToString:activeID] ? NSControlStateValueOn : NSControlStateValueOff;
            [g_profilesMenu addItem:item];
        }
    });
}

void menubar_set_kvm_enabled(bool enabled) {
    dispatch_async(dispatch_get_main_queue(), ^{
        g_kvmEnabled = enabled ? YES : NO;
        if (g_kvmToggleItem) {
            g_kvmToggleItem.title = enabled ? @"OwlKVM: ON" : @"OwlKVM: OFF (Standby)";
            g_kvmToggleItem.state = enabled ? NSControlStateValueOn : NSControlStateValueOff;
        }
        BOOL hideLive = !enabled;
        if (g_profRootItem)    g_profRootItem.hidden = hideLive;
        if (g_gazeMenuItem)    g_gazeMenuItem.hidden = hideLive;
        if (g_edgeMenuItem)    g_edgeMenuItem.hidden = hideLive;
        if (g_calMenuItem)     g_calMenuItem.hidden = hideLive;
        if (g_clientsMenuItem) g_clientsMenuItem.hidden = hideLive;
        if (g_layoutMenuItem)  g_layoutMenuItem.hidden = hideLive;
        if (g_extendRootItem)  g_extendRootItem.hidden = hideLive;
        if (hideLive && g_stopExtendItem) {
            g_stopExtendItem.hidden = YES;
        }
    });
}

void menubar_set_extending(bool active, const char *label) {
    NSString *lbl = (label && label[0]) ? [NSString stringWithUTF8String:label] : @"⏹ Stop Extending Display";
    dispatch_async(dispatch_get_main_queue(), ^{
        if (g_stopExtendItem) {
            g_stopExtendItem.hidden = !active;
            g_stopExtendItem.title = lbl;
        }
    });
}

void menubar_update_extend_targets(const char *json_str) {
    if (!json_str) return;
    NSString *str = [NSString stringWithUTF8String:json_str];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!g_extendMenu) return;
        NSData *data = [str dataUsingEncoding:NSUTF8StringEncoding];
        NSArray *devs = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
        if (![devs isKindOfClass:[NSArray class]]) return;

        [g_extendMenu removeAllItems];
        if (devs.count == 0) {
            NSMenuItem *empty = [[NSMenuItem alloc] initWithTitle:@"No remote devices connected" action:nil keyEquivalent:@""];
            empty.enabled = NO;
            [g_extendMenu addItem:empty];
            return;
        }
        for (NSDictionary *d in devs) {
            NSString *devName = d[@"name"] ?: @"device";
            BOOL online = [d[@"online"] boolValue];
            NSString *dispName = [devName isEqualToString:@"local"] ? @"LINUX" : [devName uppercaseString];
            if (!online) dispName = [dispName stringByAppendingString:@" (offline)"];

            NSMenuItem *devItem = [[NSMenuItem alloc] initWithTitle:dispName action:nil keyEquivalent:@""];
            devItem.enabled = online;
            NSMenu *monMenu = [[NSMenu alloc] init];
            NSArray *mons = d[@"monitors"];
            if ([mons isKindOfClass:[NSArray class]] && mons.count > 0) {
                for (NSDictionary *m in mons) {
                    NSString *mName = m[@"name"] ?: @"Display";
                    int w = [m[@"width"] intValue];
                    int h = [m[@"height"] intValue];
                    NSString *lbl = [NSString stringWithFormat:@"%@ (%dx%d)", mName, w, h];
                    NSMenuItem *mItem = [[NSMenuItem alloc] initWithTitle:lbl action:@selector(onExtendPick:) keyEquivalent:@""];
                    mItem.target = g_delegate;
                    mItem.enabled = online;
                    mItem.representedObject = @{@"device": devName, @"monitor": mName};
                    [monMenu addItem:mItem];
                }
            } else {
                NSMenuItem *none = [[NSMenuItem alloc] initWithTitle:@"No monitors detected" action:nil keyEquivalent:@""];
                none.enabled = NO;
                [monMenu addItem:none];
            }
            devItem.submenu = monMenu;
            [g_extendMenu addItem:devItem];
        }
    });
}

void menubar_update(const char *bar_title, const char *status_line, bool gaze_on, bool edge_on, bool owl_on, bool launch_at_login) {
    NSString *title = bar_title ? [NSString stringWithUTF8String:bar_title] : @"⌨️";
    NSString *status = status_line ? [NSString stringWithUTF8String:status_line] : @"";
    dispatch_async(dispatch_get_main_queue(), ^{
        if (g_statusItem && g_statusItem.button) {
            int eyeDir = 0;
            if ([title containsString:@"Linux"]) eyeDir = 1;
            else if ([title containsString:@"Pi"]) eyeDir = -1;
            g_statusItem.button.image = draw_owl_icon(eyeDir);
            g_statusItem.button.imagePosition = NSImageLeft;
            g_statusItem.button.title = title;
        }
        if (g_statusMenuItem) {
            g_statusMenuItem.title = status;
        }
        if (g_gazeMenuItem) {
            g_gazeMenuItem.title = edge_on ? @"Gaze Tracking: PAUSED (Edge ON)" : (gaze_on ? @"Gaze Tracking: ON" : @"Gaze Tracking: OFF");
            g_gazeMenuItem.state = (gaze_on && !edge_on) ? NSControlStateValueOn : NSControlStateValueOff;
        }
        if (g_edgeMenuItem) {
            g_edgeMenuItem.title = edge_on ? @"Mouse Edge-Switching: ON" : @"Mouse Edge-Switching: OFF";
            g_edgeMenuItem.state = edge_on ? NSControlStateValueOn : NSControlStateValueOff;
        }
        if (g_owlMenuItem) {
            g_owlMenuItem.title = owl_on ? @"OwlWatch: ON" : @"OwlWatch: OFF";
            g_owlMenuItem.state = owl_on ? NSControlStateValueOn : NSControlStateValueOff;
        }
        if (g_loginMenuItem) {
            g_loginMenuItem.state = launch_at_login ? NSControlStateValueOn : NSControlStateValueOff;
        }
    });
}

void menubar_open_webview(const char *url_str, const char *title_str) {
    NSString *urlString = url_str ? [NSString stringWithUTF8String:url_str] : @"";
    NSString *winTitle = title_str ? [NSString stringWithUTF8String:title_str] : @"OwlKVM Studio";
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!g_hudWindow) {
            NSRect frame = NSMakeRect(0, 0, 760, 480);
            NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskResizable;
            g_hudWindow = [[NSWindow alloc] initWithContentRect:frame
                                                      styleMask:style
                                                        backing:NSBackingStoreBuffered
                                                          defer:NO];
            g_hudWindow.title = winTitle;
            g_hudWindow.releasedWhenClosed = NO;
            g_hudWindow.appearance = [NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
            g_hudWindow.backgroundColor = [NSColor colorWithRed:0.024 green:0.035 blue:0.075 alpha:1.0];
            [g_hudWindow center];

            WKWebViewConfiguration *cfg = [[WKWebViewConfiguration alloc] init];
            g_webView = [[WKWebView alloc] initWithFrame:g_hudWindow.contentView.bounds configuration:cfg];
            g_webView.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
            [g_hudWindow.contentView addSubview:g_webView];
        }
        g_hudWindow.title = winTitle;
        NSURL *url = [NSURL URLWithString:urlString];
        if (url) {
            [g_webView loadRequest:[NSURLRequest requestWithURL:url]];
        }
        [NSApp activateIgnoringOtherApps:YES];
        [g_hudWindow makeKeyAndOrderFront:nil];
    });
}

void menubar_quit(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [[NSApplication sharedApplication] terminate:nil];
    });
}
