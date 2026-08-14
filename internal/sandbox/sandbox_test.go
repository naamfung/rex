package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// --- Spec.Enforce ---

func TestEnforce(t *testing.T) {
	cases := []struct {
		mode string
		want bool
	}{
		{"", false},
		{"off", false},
		{"enforce", true},
		{"Enforce", false}, // case-sensitive
		{"something", false},
	}
	for _, c := range cases {
		s := Spec{Mode: c.mode}
		if got := s.Enforce(); got != c.want {
			t.Errorf("Spec{%q}.Enforce() = %v, want %v", c.mode, got, c.want)
		}
	}
}

// --- Spec zero value ---

func TestSpecZeroValue(t *testing.T) {
	var s Spec
	if s.Enforce() {
		t.Error("zero-value Spec should not enforce")
	}
	if s.Network {
		t.Error("zero-value Spec should not allow network")
	}
	if len(s.WriteRoots) != 0 {
		t.Error("zero-value Spec should have no write roots")
	}
}

func TestUnavailableMessageIsActionable(t *testing.T) {
	msg := UnavailableMessage()
	want := []string{
		"refusing to run unconfined",
		`[sandbox] shell = "off"`,
		"Settings -> Sandbox",
	}
	if runtime.GOOS == "windows" {
		// Windows ships no OS-level Shell backend and the effective mode is
		// fixed to off, so the remediation states that fact instead of
		// pointing at a config edit the platform would ignore.
		want = []string{
			"refusing to run unconfined",
			"OS-level Shell sandbox",
			`fixed to "off"`,
		}
	}
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Fatalf("UnavailableMessage() = %q, want %q", msg, w)
		}
	}
}

// --- Command ---

func TestCommandNonEnforce(t *testing.T) {
	spec := Spec{Mode: "off"}
	cmd, wrapped := Command(spec, Shell{Kind: ShellShell, Path: "shell"}, "ls")
	if wrapped {
		t.Error("non-enforce should not wrap")
	}
	if cmd[0] != "shell" {
		t.Errorf("cmd[0] = %q, want shell", cmd[0])
	}
}

func TestCommandEmptyMode(t *testing.T) {
	spec := Spec{}
	cmd, wrapped := Command(spec, Shell{Kind: ShellShell, Path: "sh"}, "echo hi")
	if wrapped {
		t.Error("empty mode should not wrap")
	}
	if len(cmd) != 3 {
		t.Errorf("cmd length = %d, want 3", len(cmd))
	}
}

func TestCommandPowerShell(t *testing.T) {
	cmd, wrapped := Command(Spec{Mode: "off"}, Shell{Kind: ShellPowerShell, Path: "powershell"}, "Get-ChildItem")
	if wrapped {
		t.Error("non-enforce should not wrap")
	}
	want := []string{"powershell", "-NoProfile", "-NonInteractive", "-Command", psUTF8Prologue + "Get-ChildItem"}
	if len(cmd) != len(want) {
		t.Fatalf("argv = %v, want %v", cmd, want)
	}
	for i := range want {
		if cmd[i] != want[i] {
			t.Fatalf("argv[%d] = %q, want %q", i, cmd[i], want[i])
		}
	}
}

func TestResolveShellDecisionTable(t *testing.T) {
	onPath := func(names ...string) func(string) (string, error) {
		set := map[string]bool{}
		for _, n := range names {
			set[n] = true
		}
		return func(name string) (string, error) {
			if set[name] {
				return `C:\fake\` + name + ".exe", nil
			}
			return "", exec.ErrNotFound
		}
	}
	gitShell := []string{`C:\fake\Git\bin\shell.exe`}
	always := func(string) bool { return true }
	never := func(string) bool { return false }
	// onPath("shell") returns C:\fake\shell.exe; treat exactly that as the WSL
	// launcher so the exclusion is exercised without matching the Git candidate.
	wslIsPathShell := func(p string) bool { return p == `C:\fake\shell.exe` }
	cases := []struct {
		name       string
		goos       string
		lookPath   func(string) (string, error)
		candidates []string
		exists     func(string) bool
		probe      func(string) bool
		isWSL      func(string) bool
		wantKind   ShellKind
		wantPath   string
	}{
		{"shell on PATH wins", "windows", onPath("shell", "powershell"), gitShell, never, always, never, ShellShell, `C:\fake\shell.exe`},
		{"shell on PATH but probe fails", "windows", onPath("shell", "powershell"), gitShell, never, never, never, ShellPowerShell, ""},
		{"no shell, git-shell on disk", "windows", onPath("powershell"), gitShell, always, always, never, ShellShell, ""},
		{"git-shell on disk but probe fails", "windows", onPath("powershell"), gitShell, always, never, never, ShellPowerShell, ""},
		{"no shell anywhere, pwsh", "windows", onPath("pwsh", "powershell"), gitShell, never, never, never, ShellPowerShell, ""},
		{"no shell, only powershell", "windows", onPath("powershell"), gitShell, never, never, never, ShellPowerShell, ""},
		{"windows, nothing found", "windows", onPath(), nil, never, never, never, ShellShell, ""},
		{"linux, no shell → no PS fallback", "linux", onPath("powershell"), gitShell, always, always, never, ShellShell, ""},
		{"wsl shell on PATH skipped for git-shell", "windows", onPath("shell", "powershell"), gitShell, always, always, wslIsPathShell, ShellShell, `C:\fake\Git\bin\shell.exe`},
		{"wsl shell on PATH, no git → powershell not wsl", "windows", onPath("shell", "powershell"), gitShell, never, always, wslIsPathShell, ShellPowerShell, ""},
	}
	for _, c := range cases {
		got := resolveShell("", "", nil, c.goos, c.lookPath, c.exists, c.candidates, nil, c.probe, c.isWSL)
		if got.Kind != c.wantKind {
			t.Errorf("%s: kind = %s, want %s (path=%s)", c.name, got.Kind, c.wantKind, got.Path)
		}
		if c.wantPath != "" && got.Path != c.wantPath {
			t.Errorf("%s: path = %q, want %q", c.name, got.Path, c.wantPath)
		}
	}
}

func TestResolveShellPrefer(t *testing.T) {
	onPath := func(names ...string) func(string) (string, error) {
		set := map[string]bool{}
		for _, n := range names {
			set[n] = true
		}
		return func(name string) (string, error) {
			if set[name] {
				return `C:\fake\` + name + ".exe", nil
			}
			return "", exec.ErrNotFound
		}
	}
	gitShell := []string{`C:\fake\Git\bin\shell.exe`}
	always := func(string) bool { return true }
	never := func(string) bool { return false }
	noWSL := func(string) bool { return false }

	// prefer=powershell forces PowerShell even when shell is present and probes ok.
	got := resolveShell("powershell", "", nil, "windows", onPath("shell", "powershell", "pwsh"), never, gitShell, nil, always, noWSL)
	if got.Kind != ShellPowerShell {
		t.Errorf(`prefer="powershell": kind = %s, want powershell`, got.Kind)
	}

	// prefer=shell forces shell even on a host where PowerShell exists.
	got = resolveShell("shell", "", nil, "windows", onPath("shell", "powershell"), never, gitShell, nil, always, noWSL)
	if got.Kind != ShellShell {
		t.Errorf(`prefer="shell": kind = %s, want shell`, got.Kind)
	}

	// An explicit path is honoured for the forced kind.
	got = resolveShell("pwsh", `C:\custom\pwsh.exe`, nil, "windows", onPath(), always, gitShell, nil, never, noWSL)
	if got.Kind != ShellPowerShell || got.Path != `C:\custom\pwsh.exe` {
		t.Errorf(`prefer="pwsh" path: got {%s %q}, want {powershell "C:\custom\pwsh.exe"}`, got.Kind, got.Path)
	}

	// prefer=pwsh finds PowerShell 7 in its standard install path even when that
	// directory has not been added to PATH.
	got = resolveShell("pwsh", "", nil, "windows", onPath("powershell"), func(p string) bool {
		return p == `C:/Program Files/PowerShell/7/pwsh.exe`
	}, gitShell, []string{`C:/Program Files/PowerShell/7/pwsh.exe`}, never, noWSL)
	if got.Kind != ShellPowerShell || got.Path != `C:/Program Files/PowerShell/7/pwsh.exe` {
		t.Errorf(`prefer="pwsh" standard path: got {%s %q}, want {powershell "C:/Program Files/PowerShell/7/pwsh.exe"}`, got.Kind, got.Path)
	}

	// A forced shell that isn't installed warns and falls back to auto-detection.
	var warn strings.Builder
	got = resolveShell("powershell", "", &warn, "linux", onPath("shell"), never, gitShell, nil, always, noWSL)
	if got.Kind != ShellShell {
		t.Errorf("missing forced powershell should fall back to shell, got %s", got.Kind)
	}
	if !strings.Contains(warn.String(), "powershell") {
		t.Errorf("fallback should warn about the missing shell, got %q", warn.String())
	}

	// An unrecognised value is treated as auto, not an error.
	got = resolveShell("fish", "", nil, "windows", onPath("shell"), never, gitShell, nil, always, noWSL)
	if got.Kind != ShellShell {
		t.Errorf("unknown prefer should auto-detect, got %s", got.Kind)
	}
}

func TestIsWindowsWSLShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only path detection")
	}
	t.Setenv("SystemRoot", `C:\Windows`)
	if !isWindowsWSLShell(`C:\Windows\System32\shell.exe`) {
		t.Error("System32 shell launcher should be detected as WSL")
	}
	if !isWindowsWSLShell(`c:\windows\system32\SHELL.EXE`) {
		t.Error("detection should be case-insensitive")
	}
	if isWindowsWSLShell(`C:\Program Files\Git\bin\shell.exe`) {
		t.Error("Git-for-Windows shell must not be flagged as WSL")
	}
	if isWindowsWSLShell("") {
		t.Error("empty path is not WSL")
	}
}

func TestSupportsChaining(t *testing.T) {
	cases := []struct {
		sh   Shell
		want bool
	}{
		{Shell{Kind: ShellShell, Path: "shell"}, true},
		{Shell{Kind: ShellPowerShell, Path: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`}, false},
		{Shell{Kind: ShellPowerShell, Path: "powershell"}, false},
		{Shell{Kind: ShellPowerShell, Path: `C:\Program Files\PowerShell\7\pwsh.exe`}, true},
		{Shell{Kind: ShellPowerShell, Path: "pwsh"}, true},
	}
	for _, c := range cases {
		if got := c.sh.SupportsChaining(); got != c.want {
			t.Errorf("SupportsChaining(%+v) = %v, want %v", c.sh, got, c.want)
		}
	}
}

func TestShellArgvDefaultsPath(t *testing.T) {
	if got := (Shell{Kind: ShellShell}).argv("ls"); got[0] != "shell" {
		t.Errorf("empty shell path argv[0] = %q, want shell", got[0])
	}
	if got := (Shell{Kind: ShellPowerShell}).argv("ls"); got[0] != "powershell" {
		t.Errorf("empty powershell path argv[0] = %q, want powershell", got[0])
	}
}

// --- Command (platform-specific) ---

func TestCommandNonDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("testing non-darwin path")
	}
	spec := Spec{Mode: "enforce", WriteRoots: []string{"/tmp"}}
	cmd, wrapped := Command(spec, Shell{Kind: ShellShell, Path: "sh"}, "echo hi")
	if Available() {
		if !wrapped || cmd[0] == "sh" {
			t.Fatalf("non-darwin enforce with available sandbox should wrap: %v wrapped=%v", cmd, wrapped)
		}
		return
	}
	if wrapped {
		t.Error("non-darwin without sandbox should not wrap")
	}
	if len(cmd) != 3 || cmd[0] != "sh" || cmd[1] != "-c" || cmd[2] != "echo hi" {
		t.Errorf("unexpected cmd: %v", cmd)
	}
}

func TestCommandDarwinEnforce(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only test")
	}
	if !Available() {
		t.Skip("sandbox-exec not available")
	}
	spec := Spec{Mode: "enforce", WriteRoots: []string{"/workspace"}}
	cmd, wrapped := Command(spec, Shell{Kind: ShellShell, Path: "sh"}, "echo hi")
	if !wrapped {
		t.Error("darwin enforce with sandbox-exec should wrap")
	}
	if cmd[0] != "sandbox-exec" {
		t.Errorf("cmd[0] = %q, want sandbox-exec", cmd[0])
	}
	if len(cmd) != 6 {
		t.Errorf("cmd length = %d, want 6", len(cmd))
	}
}

func TestCommandDarwinNonEnforce(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only test")
	}
	spec := Spec{Mode: "off", WriteRoots: []string{"/workspace"}}
	_, wrapped := Command(spec, Shell{Kind: ShellShell, Path: "sh"}, "echo hi")
	if wrapped {
		t.Error("non-enforce should not wrap even on darwin")
	}
}

// --- Available ---

func TestAvailableNonDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("testing non-darwin path")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows has its own helper-backed sandbox availability")
	}
	if Available() {
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Errorf("Available() = true, but bwrap lookup failed: %v", err)
		}
	}
}

func TestInstalledButUnusableBwrapIsUnavailable(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Skip("bubblewrap-only test")
	}
	dir := t.TempDir()
	bwrap := filepath.Join(dir, "bwrap")
	if err := os.WriteFile(bwrap, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if Available() {
		t.Fatal("non-functional bwrap binary was reported available")
	}
	argv, wrapped := Command(Spec{Mode: "enforce"}, Shell{Kind: ShellShell, Path: "sh"}, "true")
	if wrapped || len(argv) == 0 || argv[0] != "sh" {
		t.Fatalf("Command with unusable bwrap = %v, wrapped=%v; want unwrapped shell for caller fail-closed", argv, wrapped)
	}
}
