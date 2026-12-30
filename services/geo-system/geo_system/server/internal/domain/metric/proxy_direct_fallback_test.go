package metric

import (
	"errors"
	"testing"
)

func TestProxyRequiredFromMode(t *testing.T) {
	tests := []struct {
		name          string
		fixed         bool
		modeErr       error
		globalRequire bool
		want          bool
	}{
		{name: "ordinary tenant may use direct route", want: false},
		{name: "global setting requires proxy", globalRequire: true, want: true},
		{name: "fixed tenant requires proxy", fixed: true, want: true},
		{name: "tenant mode read failure is fail closed", modeErr: errors.New("db unavailable"), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := proxyRequiredFromMode(tt.fixed, tt.modeErr, tt.globalRequire); got != tt.want {
				t.Fatalf("proxyRequiredFromMode() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoginSessionOnlyFailsWhenAssignedProxyIsLost(t *testing.T) {
	if loginSessionLostAssignedProxy(&LoginSession{ProxyID: 0}, "") {
		t.Fatal("a direct login session must accept an empty proxy URL")
	}
	if !loginSessionLostAssignedProxy(&LoginSession{ProxyID: 9}, "") {
		t.Fatal("an assigned proxy disappearing must fail closed")
	}
	if loginSessionLostAssignedProxy(&LoginSession{ProxyID: 9}, "http://proxy.test:8080") {
		t.Fatal("a healthy assigned proxy must remain usable")
	}
}

func TestLockedProxyLost(t *testing.T) {
	if lockedProxyLost(0, "") {
		t.Fatal("a route created as direct must remain a valid direct route")
	}
	if !lockedProxyLost(7, "") {
		t.Fatal("a route that lost its assigned proxy must fail closed")
	}
	if lockedProxyLost(7, "https://proxy.test") {
		t.Fatal("an available assigned proxy must remain valid")
	}
}
