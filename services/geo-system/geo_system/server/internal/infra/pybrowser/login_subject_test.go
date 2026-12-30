package pybrowser

import (
	"encoding/json"
	"testing"
)

func TestSohuLoginSubjectJSONContract(t *testing.T) {
	data, err := json.Marshal(LoginOpenArgs{
		PlatformCode: "sohu", CollectPlatformSubject: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	if request["collect_platform_subject"] != true {
		t.Fatal("Sohu cloud login did not opt in to stable subject collection")
	}
	var response CollectResp
	if err := json.Unmarshal([]byte(`{"platform_subject":"12345"}`), &response); err != nil {
		t.Fatal(err)
	}
	if response.PlatformSubject != "12345" {
		t.Fatal("stable subject was lost across Python/Go login boundary")
	}
}
