//go:build darwin && desktopacceptance

package securestore

// The acceptance app has a separate bundle ID and must also use a separate
// device key and refresh token. Rotating or revoking its session must not
// invalidate a concurrently running production desktop app.
const darwinKeychainService = "com.geo.mediamatrix.acceptance.securestore.v1"
