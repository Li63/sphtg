//go:build windows

package sidecar

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestConfigureProcessHidesSidecarConsoleAndCreatesProcessGroup(t *testing.T) {
	command := exec.Command("cmd.exe")
	configureProcessPlatform(command)
	if command.SysProcAttr == nil {
		t.Fatal("missing Windows process attributes")
	}
	want := uint32(windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP)
	if got := command.SysProcAttr.CreationFlags; got&want != want {
		t.Fatalf("creation flags=%#x, want both %#x", got, want)
	}
}
