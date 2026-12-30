//go:build darwin && !desktopacceptance

package securestore

// Keep the existing namespace for installed production desktop sessions.
const darwinKeychainService = "com.geo.mediamatrix.securestore.v1"
