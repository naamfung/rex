package permission

import "testing"

func TestShellSubjectRequiresExplicitApproval(t *testing.T) {
	tests := []struct {
		name      string
		subject   string
		wantHuman bool
		wantExact bool
	}{
		{name: "plain static command", subject: "git status --short"},
		{name: "static compound command", subject: "git status && npm test"},
		{name: "safe null redirect", subject: "git status 2>/dev/null"},
		{name: "simple sudo command", subject: "sudo chmod 644 file"},
		{name: "non-indirect builtin", subject: "builtin printf '%s\\n' ok"},
		{name: "command substitution", subject: "git status $(touch /tmp/x)", wantHuman: true, wantExact: true},
		{name: "backtick substitution", subject: "git status `touch /tmp/x`", wantHuman: true, wantExact: true},
		{name: "process substitution input", subject: "diff <(touch /tmp/x) expected", wantHuman: true, wantExact: true},
		{name: "process substitution output", subject: "tee >(touch /tmp/x)", wantHuman: true, wantExact: true},
		{name: "parameter expansion", subject: "git diff $REV", wantExact: true},
		{name: "arithmetic expansion", subject: "echo $((1 + 1))", wantExact: true},
		{name: "brace expansion", subject: "printf '%s\\n' {a,b}", wantExact: true},
		{name: "extended glob", subject: "printf '%s\\n' @(a|b)", wantExact: true},
		{name: "environment assignment", subject: "REV=HEAD git diff", wantExact: true},
		{name: "env wrapper assignment", subject: "env REV=HEAD git diff", wantExact: true},
		{name: "file redirect", subject: "git status > status.txt", wantExact: true},
		{name: "unquoted glob", subject: "rm *.log", wantExact: true},
		{name: "heredoc", subject: "cat <<EOF\nhello\nEOF", wantExact: true},
		{name: "heredoc nested execution", subject: "cat <<EOF\n$(touch /tmp/x)\nEOF", wantHuman: true, wantExact: true},
		{name: "eval", subject: `eval "touch /tmp/x"`, wantHuman: true, wantExact: true},
		{name: "source", subject: "source ./script.sh", wantHuman: true, wantExact: true},
		{name: "dot source", subject: ". ./script.sh", wantHuman: true, wantExact: true},
		{name: "builtin eval", subject: `builtin eval "touch /tmp/x"`, wantHuman: true, wantExact: true},
		{name: "builtin source", subject: "builtin source ./script.sh", wantHuman: true, wantExact: true},
		{name: "shell command string", subject: `shell -lc "touch /tmp/x"`, wantHuman: true, wantExact: true},
		{name: "wrapped shell command string", subject: `env shell -c "touch /tmp/x"`, wantHuman: true, wantExact: true},
		{name: "powershell command string", subject: `pwsh -Command "New-Item x"`, wantHuman: true, wantExact: true},
		{name: "cmd command string", subject: `cmd /c "echo x > file"`, wantHuman: true, wantExact: true},
		{name: "python inline code", subject: `python3 -c "open('x','w').close()"`, wantHuman: true, wantExact: true},
		{name: "node inline code", subject: `node -e "require('fs').writeFileSync('x','')"`, wantHuman: true, wantExact: true},
		{name: "node attached inline code", subject: `node --eval="require('fs').writeFileSync('x','')"`, wantHuman: true, wantExact: true},
		{name: "ruby attached inline code", subject: `ruby -eFile.write('x','')`, wantHuman: true, wantExact: true},
		{name: "cmd attached command string", subject: `cmd /cecho x`, wantHuman: true, wantExact: true},
		{name: "find exec", subject: `find . -exec touch {} ;`, wantHuman: true, wantExact: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShellSubjectRequiresExplicitApproval(tt.subject); got != tt.wantHuman {
				t.Errorf("ShellSubjectRequiresExplicitApproval(%q) = %v, want %v", tt.subject, got, tt.wantHuman)
			}
			if got := shellSubjectRequiresExactRule(tt.subject); got != tt.wantExact {
				t.Errorf("shellSubjectRequiresExactRule(%q) = %v, want %v", tt.subject, got, tt.wantExact)
			}
		})
	}
}

func TestPowerShellCmdletDenyPrefixIsCaseInsensitive(t *testing.T) {
	p := New("allow", nil, nil, []string{
		"Set-Content",
		"Shell(Add-Content:*)",
		"Shell(Out-File:*)",
	})
	for _, command := range []string{
		`set-content -LiteralPath app.go -Value bad`,
		`ADD-CONTENT -LiteralPath app.go -Value bad`,
		`out-file -FilePath app.go`,
	} {
		if got := p.DecideSubject("shell", false, command); got != Deny {
			t.Fatalf("DecideSubject(%q) = %v, want Deny", command, got)
		}
	}
	if got := p.DecideSubject("shell", false, `Set-Location src`); got != Allow {
		t.Fatalf("unrelated PowerShell command = %v, want Allow", got)
	}
}

func TestPolicyDynamicShellRequiresExplicitApproval(t *testing.T) {
	const command = "git status $(touch /tmp/rex-permission-bypass)"

	tests := []struct {
		name string
		p    Policy
		want Decision
	}{
		{name: "writer fallback allow cannot bypass", p: New("allow", nil, nil, nil), want: Ask},
		{name: "explicit dynamic fallback opt-in", p: New("allow", nil, nil, nil).WithAllowDynamicShellFallback(true), want: Allow},
		{name: "dynamic opt-in still requires allow fallback", p: New("ask", nil, nil, nil).WithAllowDynamicShellFallback(true), want: Ask},
		{name: "dynamic opt-in keeps ask precedence", p: New("allow", nil, []string{"Shell(git*)"}, nil).WithAllowDynamicShellFallback(true), want: Ask},
		{name: "dynamic opt-in keeps deny precedence", p: New("allow", nil, nil, []string{"Shell(git*)"}).WithAllowDynamicShellFallback(true), want: Deny},
		{name: "bare allow cannot bypass", p: New("ask", []string{"Shell"}, nil, nil), want: Ask},
		{name: "ordinary glob cannot bypass", p: New("ask", []string{"Shell(git*)"}, nil, nil), want: Ask},
		{name: "legacy prefix cannot bypass", p: New("ask", []string{"Shell(git *)"}, nil, nil), want: Ask},
		{name: "session glob cannot bypass", p: New("ask", nil, nil, nil).WithSessionAllow([]string{"Shell(git*)"}), want: Ask},
		{name: "explicit ask remains ask", p: New("allow", []string{"Shell"}, []string{"Shell(git*)"}, nil), want: Ask},
		{name: "raw deny wins", p: New("allow", []string{"Shell"}, nil, []string{"Shell(git*)"}), want: Deny},
		{name: "scoped raw deny wins", p: New("allow", []string{"Shell"}, nil, []string{"Shell(git status:*)"}), want: Deny},
		{name: "scoped raw ask remains ask", p: New("allow", []string{"Shell"}, []string{"Shell(git status:*)"}, nil), want: Ask},
		{name: "literal allow matches exactly", p: New("ask", []string{"Shell=" + command}, nil, nil), want: Allow},
		{name: "legacy exact allow matches exactly", p: New("ask", []string{"Shell(" + command + ")"}, nil, nil), want: Allow},
		{name: "literal session grant matches exactly", p: New("ask", nil, []string{"Shell(git*)"}, nil).WithSessionAllow([]string{"Shell=" + command}), want: Allow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.p.DecideSubject("shell", false, command); got != tt.want {
				t.Fatalf("DecideSubject(%q) = %v, want %v", command, got, tt.want)
			}
		})
	}
}

func TestPolicyRawShellPrefixMatchesDynamicSpacing(t *testing.T) {
	command := "git  status $(touch /tmp/x)"
	if got := New("allow", nil, nil, []string{"Shell(git status:*)"}).DecideSubject("shell", false, command); got != Deny {
		t.Fatalf("scoped deny with dynamic spacing = %v, want Deny", got)
	}
}

func TestPolicyDynamicShellShapesRequireExplicitApproval(t *testing.T) {
	p := New("allow", []string{"Shell"}, nil, nil)
	for _, command := range []string{
		"git status `touch /tmp/x`",
		"diff <(touch /tmp/x) expected",
		"tee >(touch /tmp/x)",
		`eval "touch /tmp/x"`,
		"source ./script.sh",
		`builtin eval "touch /tmp/x"`,
		"builtin source ./script.sh",
		`shell -c "touch /tmp/x"`,
		`python3 -c "open('x','w').close()"`,
	} {
		if got := p.DecideSubject("shell", true, command); got != Ask {
			t.Errorf("DecideSubject(%q) = %v, want Ask", command, got)
		}
	}
}

func TestPolicyExactOnlyShellUsesFallbackWithoutReusableAllow(t *testing.T) {
	for _, command := range []string{
		"git diff $REV",
		"echo $((1 + 1))",
		"REV=HEAD git diff",
		"env REV=HEAD git diff",
		"git status > status.txt",
		"rm *.log",
		"cat <<EOF\nhello\nEOF",
	} {
		if got := New("ask", []string{"Shell"}, nil, nil).DecideSubject("shell", false, command); got != Ask {
			t.Errorf("ask fallback for %q = %v, want Ask", command, got)
		}
		if got := New("allow", []string{"Shell"}, nil, nil).DecideSubject("shell", false, command); got != Allow {
			t.Errorf("auto fallback for %q = %v, want Allow", command, got)
		}
		if got := New("deny", []string{"Shell"}, nil, nil).DecideSubject("shell", false, command); got != Deny {
			t.Errorf("deny fallback for %q = %v, want Deny", command, got)
		}
		if got := New("ask", []string{"Shell=" + command}, nil, nil).DecideSubject("shell", false, command); got != Allow {
			t.Errorf("exact literal for %q = %v, want Allow", command, got)
		}
	}
}

func TestPolicyStaticShellRulesRemainReusable(t *testing.T) {
	tests := []struct {
		rule    string
		command string
	}{
		{rule: "Shell(git status:*)", command: "git status --short"},
		{rule: "Shell(git *)", command: "git status --short"},
		{rule: "Shell(git*)", command: "git status --short"},
		{rule: "Shell", command: "git status --short"},
	}
	for _, tt := range tests {
		p := New("ask", []string{tt.rule}, nil, nil)
		if got := p.DecideSubject("shell", false, tt.command); got != Allow {
			t.Errorf("rule %q command %q = %v, want Allow", tt.rule, tt.command, got)
		}
	}
}

func TestDynamicShellRuleMatchingAndCoverage(t *testing.T) {
	const command = "git status $(touch /tmp/x)"
	if RuleMatchesString("Shell(git*)", "shell", command) {
		t.Fatal("broad session allow matched dynamic command")
	}
	if !RuleMatchesString("Shell="+command, "shell", command) {
		t.Fatal("literal session allow did not match exact dynamic command")
	}
	if RuleCoversString("Shell(git*)", "Shell="+command) {
		t.Fatal("broad glob covered dynamic literal rule")
	}
	if RuleCoversString("Shell", "Shell="+command) {
		t.Fatal("bare Shell rule covered dynamic literal rule")
	}
	if !RuleCoversString("Shell="+command, "Shell="+command) {
		t.Fatal("identical dynamic literal rules were not deduplicated")
	}
	if !RuleCoversString("Shell", "Shell") {
		t.Fatal("identical bare rules were not deduplicated")
	}
}

func TestDynamicShellRememberedAsLiteral(t *testing.T) {
	commands := []string{
		"git status $(touch /tmp/x)",
		"rm *.log",
		`eval "touch /tmp/x"`,
	}
	for _, command := range commands {
		want := "Shell=" + command
		if got := RememberRuleForScope("shell", command); got != want {
			t.Errorf("RememberRuleForScope(%q) = %q, want %q", command, got, want)
		}
		if got := SessionGrantRuleForScope("shell", command); got != want {
			t.Errorf("SessionGrantRuleForScope(%q) = %q, want %q", command, got, want)
		}
	}
}
