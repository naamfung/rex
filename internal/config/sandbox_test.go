package config

import "testing"

func TestShellModeWindowsAlwaysOff(t *testing.T) {
	cfg := Default()
	if got := cfg.ShellModeForGOOS("windows"); got != "off" {
		t.Fatalf("empty Windows shell mode = %q, want off", got)
	}

	cfg.Sandbox.Shell = "enforce"
	if got := cfg.ShellModeForGOOS("windows"); got != "off" {
		t.Fatalf("explicit Windows shell mode = %q, want off", got)
	}

	cfg.Sandbox.Shell = ""
	if got := cfg.ShellModeForGOOS("darwin"); got != "enforce" {
		t.Fatalf("empty Darwin shell mode = %q, want enforce", got)
	}
}
