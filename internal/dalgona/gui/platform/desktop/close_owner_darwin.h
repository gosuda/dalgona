#import <AppKit/AppKit.h>

static void closeSheetOwner(uintptr_t handle) {
	NSView *view = (__bridge NSView *)(void *)handle;
	NSWindow *window = view.window;
	dispatch_async(dispatch_get_main_queue(), ^{
		window.contentView = nil;
		[window close];
	});
}
