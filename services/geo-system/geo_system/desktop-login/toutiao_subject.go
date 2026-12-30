package main

// Only the desktop Toutiao login flow requires a verified manager identity
// before credentials can be handed to the server.
func toutiaoSubjectMissing(platformCode string, missing []string) bool {
	return platformCode == "toutiao" && len(missing) == 1 && missing[0] == "platform_subject"
}
