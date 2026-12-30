package pybrowser

import (
	"encoding/json"
	"testing"
)

func TestAskResultDTOCaptchaPassedCountJSON(t *testing.T) {
	raw, err := json.Marshal(AskResultDTO{CaptchaPassedCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if got := body["captcha_passed_count"]; got != float64(1) {
		t.Fatalf("captcha_passed_count=%v want 1", got)
	}
}
