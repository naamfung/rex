package cli

import (
	"strings"
	"testing"
)

func TestToolCard(t *testing.T) {
	cases := []struct {
		name string
		args string
		want []string
		deny []string
	}{
		{"shell", `{"command":"npm test"}`, []string{"Shell", "npm test"}, nil},
		{"read_file", `{"path":"pkg/a.go"}`, []string{"Read", "pkg/a.go"}, nil},
		{"grep", `{"pattern":"TODO","path":"."}`, []string{"Search", "TODO"}, nil},
		{"wait", `{"job_ids":["shell-1","shell-2"],"timeout_seconds":300}`, []string{"Wait", "shell-1", "shell-2"}, []string{"timeout_seconds", "300", "job_ids"}},
		{"web_fetch", `{"url":"https://x.dev"}`, []string{"Fetch", "https://x.dev"}, nil},
		{"use_capability", `{"action":"call","capability_id":"mcp-tool:github/search_issues","arguments":{"query":"bug"}}`, []string{"MCP", "mcp-tool:github/search_issues"}, []string{`"arguments"`, `"query"`, "bug"}},
		{"use_capability", `{"action":"list"}`, []string{"MCP", "list"}, []string{"action"}},
	}
	for _, c := range cases {
		got := toolCard(c.name, c.args, 120)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q missing %q", c.name, got, w)
			}
		}
		for _, d := range c.deny {
			if strings.Contains(got, d) {
				t.Errorf("%s: %q should not contain raw arg %q", c.name, got, d)
			}
		}
	}
}

func TestToolCardUnknownFallsBackToName(t *testing.T) {
	if got := toolCard("frobnicate", `{}`, 80); !strings.Contains(got, "frobnicate") {
		t.Errorf("unknown tool should show its raw name, got %q", got)
	}
}

func TestShellOutputSnippet(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "command not found",
			output: "error: command exited: exit status 127\n\n--- Command Output ---\nprotoc: command not found\n",
			want:   "protoc: command not found",
		},
		{
			name:   "body repeats output after the marker",
			output: "error: command exited: exit status 1\n\n--- Command Output ---\nbuild failed\nFAIL",
			want:   "build failed FAIL",
		},
		{
			name:   "last three non-empty lines",
			output: "line1\nline2\nline3\nline4\n--- Command Output ---\nok\nwarn: x\nerror: boom",
			want:   "ok warn: x error: boom",
		},
		{
			name:   "no command output",
			output: "error: command exited: exit status 3",
			want:   "",
		},
		{
			name:   "empty",
			output: "",
			want:   "",
		},
		{
			name:   "long output clamped to 120 runes",
			output: "--- Command Output ---\n" + strings.Repeat("冗", 200),
			want:   string([]rune(strings.Repeat("冗", 200))[:120]) + "…",
		},
	}
	for _, c := range cases {
		if got := shellOutputSnippet(c.output); got != c.want {
			t.Errorf("%s: shellOutputSnippet(%q) = %q, want %q", c.name, c.output, got, c.want)
		}
	}
}

func TestShellFailureDetail(t *testing.T) {
	if got := shellFailureDetail("command exited: exit status 127", "error: command exited: exit status 127\n\n--- Command Output ---\nprotoc: command not found"); got != "command exited: exit status 127 · output: protoc: command not found" {
		t.Errorf("detail = %q, want reason + output snippet", got)
	}
	// No command output: the bare reason stands, no "output:" suffix.
	if got := shellFailureDetail("command exited: exit status 3", "error: command exited: exit status 3"); got != "command exited: exit status 3" {
		t.Errorf("detail = %q, want bare reason", got)
	}
}
