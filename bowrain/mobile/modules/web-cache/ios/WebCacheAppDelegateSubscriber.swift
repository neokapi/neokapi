import ExpoModulesCore

/// Turns off the web cache of iOS. The app keeps the server's responses itself
/// (`src/lib/savedData.ts`), and that is the one place they are kept.
///
/// `subscriberDidRegister` runs before the rest of the app, so every session
/// that is made later takes this cache.
public final class WebCacheAppDelegateSubscriber: ExpoAppDelegateSubscriber {
  public func subscriberDidRegister() {
    URLCache.shared = URLCache(memoryCapacity: 0, diskCapacity: 0)

    // The folder of the cache that iOS makes for an app by default.
    guard
      let caches = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first,
      let app = Bundle.main.bundleIdentifier
    else { return }
    try? FileManager.default.removeItem(at: caches.appendingPathComponent(app))
  }
}
