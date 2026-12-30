package main

import "testing"

func TestCompiledEnterpriseEndpoint(t *testing.T) {
	base, err := enterpriseBase()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := base.String(), "https://geo.shanxiqilaike.com"; got != want {
		t.Fatalf("enterprise origin=%q want %q", got, want)
	}
	if got, want := portalLoginURL(base), "https://geo.shanxiqilaike.com/portal/login"; got != want {
		t.Fatalf("portal login URL=%q want %q", got, want)
	}
}

func TestEnterpriseEndpointRejectsCompiledPath(t *testing.T) {
	previous := compiledEnterpriseOrigin
	compiledEnterpriseOrigin = "https://geo.shanxiqilaike.com/portal/login"
	t.Cleanup(func() { compiledEnterpriseOrigin = previous })
	if _, err := enterpriseBase(); err == nil {
		t.Fatal("compiled enterprise origin with a path was accepted")
	}
}
