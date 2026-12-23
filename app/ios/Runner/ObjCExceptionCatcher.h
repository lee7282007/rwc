#import <Foundation/Foundation.h>

/// Runs [block] and catches any Objective-C NSException it throws, returning it
/// as an NSError (or nil on success). Swift's do/catch only handles Swift
/// errors, so calls into Cocoa that can @throw (e.g. CFNetwork's
/// -[__NSURLBackgroundSession _uploadTaskWithTaskForClass:], which aborts the
/// whole app on a bad file) must be funnelled through here.
///
/// Declared static inline in a header so it needs no separate compile unit /
/// Xcode project change; the bridging header exposes it to Swift.
static inline NSError *_Nullable RWCCatchNSException(
    __attribute__((noescape)) void (^_Nonnull block)(void)) {
  @try {
    block();
    return nil;
  } @catch (NSException *exception) {
    NSString *desc = exception.reason ?: exception.name ?: @"Objective-C exception";
    return [NSError errorWithDomain:@"ObjCException"
                               code:0
                           userInfo:@{NSLocalizedDescriptionKey : desc}];
  }
}
