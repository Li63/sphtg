package desktoplogin

// OptionalSubjectPlatform identifies login flows that can verify the current
// author from an editor, but must not require an editor to save a logged-in
// session. Publishing still performs its own author check.
func OptionalSubjectPlatform(kind, platformCode string) bool {
	return kind == KindSelfMedia &&
		(platformCode == "baijiahao" || platformCode == "sohu" || platformCode == "toutiao")
}
