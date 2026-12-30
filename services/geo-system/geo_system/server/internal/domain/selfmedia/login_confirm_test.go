package selfmedia

import "testing"

func TestLoginConfirmationSettled(t *testing.T) {
	tests := []struct {
		name string
		sess *LoginSession
		want bool
	}{
		{name: "nil", sess: nil, want: false},
		{name: "first confirmation accepted", sess: &LoginSession{Status: LoginStatusWaiting, Phase: LoginPhaseInteractive, ManualConfirm: 1}, want: true},
		{name: "worker finalizing", sess: &LoginSession{Status: LoginStatusWaiting, Phase: LoginPhaseFinalizing}, want: true},
		{name: "worker already succeeded", sess: &LoginSession{Status: LoginStatusSuccess, Phase: LoginPhaseFinalizing}, want: true},
		{name: "still interactive", sess: &LoginSession{Status: LoginStatusWaiting, Phase: LoginPhaseInteractive}, want: false},
		{name: "expired", sess: &LoginSession{Status: LoginStatusExpired, Phase: LoginPhaseInteractive, ManualConfirm: 1}, want: false},
		{name: "failed", sess: &LoginSession{Status: LoginStatusFailed, Phase: LoginPhaseInteractive, ManualConfirm: 1}, want: false},
		{name: "cancelled", sess: &LoginSession{Status: LoginStatusCancelled, Phase: LoginPhaseInteractive, ManualConfirm: 1}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := loginConfirmationSettled(tt.sess); got != tt.want {
				t.Fatalf("loginConfirmationSettled()=%v, want %v", got, tt.want)
			}
		})
	}
}
