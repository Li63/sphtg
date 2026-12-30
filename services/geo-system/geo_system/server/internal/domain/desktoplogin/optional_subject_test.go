package desktoplogin

import "testing"

func TestConfirmedLoginMayClearUnverifiedPrivateSubjectOnlyForReviewedPlatforms(t *testing.T) {
	for _, platform := range []string{"baijiahao", "sohu", "toutiao"} {
		session := &LoginSession{Kind: KindSelfMedia, PlatformCode: platform, ErrorCode: "author_confirmation_required"}
		if !mayClearSubjectAfterConfirmation(session) {
			t.Errorf("%s should allow an explicitly confirmed unverified login", platform)
		}
		session.PlatformSubjectHash = "bound"
		if mayClearSubjectAfterConfirmation(session) {
			t.Errorf("%s must retain subject comparison when a verified candidate exists", platform)
		}
	}
	for _, session := range []*LoginSession{
		{Kind: KindSelfMedia, PlatformCode: "zhihu", ErrorCode: "author_confirmation_required"},
		{Kind: KindMetric, PlatformCode: "toutiao", ErrorCode: "author_confirmation_required"},
		{Kind: KindSelfMedia, PlatformCode: "baijiahao", ErrorCode: "account_busy"},
	} {
		if mayClearSubjectAfterConfirmation(session) {
			t.Errorf("unexpected unverified subject allowance: %+v", session)
		}
	}
}
