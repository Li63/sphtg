//go:build desktopacceptance

package main

// Acceptance binaries may open real editors, but must never claim or submit a
// normal desktop publishing record.
const regularPublishingEnabled = false
