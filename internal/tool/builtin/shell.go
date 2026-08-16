package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"rex/internal/i18n"
	"rex/internal/jobs"
	"rex/internal/proc"
	"rex/internal/sandbox"
	"rex/internal/secrets"
	"rex/internal/shellparse"
	"rex/internal/tool"
)

const (
	shellWaitDelay     = 5 * time.Second
	idleTimeoutInitial = 10 * time.Minute // 保底十分钟起步
	idleTimeoutExtend  = 2 * time.Minute  // 每次续命2分钟
)

var (
	errShellTimeout     = errors.New("shell foreground timeout")
	errShellIdleTimeout = errors.New("shell foreground idle timeout")
)

func init() { tool.RegisterBuiltin(shell{}) }

var shellShellPATH = cachedShellShellPATH

var (
	shellSandboxCommand             = sandbox.Command
	shellSandboxEscapePromptEnabled = func() bool { return runtime.GOOS == "windows" }
)

// cachedShellShellPATH memoizes the login-shell PATH probe per login shell so a
// shell isn't spawned on every shell tool call (the probe runs up to three
// interactive-login shells with a 2s timeout each). Empty results are cached too,
// so a host without a usable login shell doesn't re-probe each command.
var (
	shellPathMu    sync.Mutex
	shellPathCache = map[string]string{}
)

func cachedShellShellPATH(ctx context.Context) string {
	key := loginShell()
	shellPathMu.Lock()
	if v, ok := shellPathCache[key]; ok {
		shellPathMu.Unlock()
		return v
	}
	shellPathMu.Unlock()

	v := defaultShellShellPATH(ctx)

	shellPathMu.Lock()
	shellPathCache[key] = v
	shellPathMu.Unlock()
	return v
}

// shell runs a shell command. sb, when it enforces, wraps the command in an OS
// sandbox; the zero value registered at init runs unconfined and is overridden
// per run by ConfineShell. shell is the resolved interpreter (real shell, or
// PowerShell on a Windows host without shell); the zero value resolves lazily.
// workDir, when non-empty, is the directory the command runs in (cmd.Dir);
// empty uses the process cwd. timeout optionally caps foreground commands;
// zero or negative means no tool-local cap, while parent context cancellation
// still kills the process tree. guard appends a warning to the output of
// commands that reference Rex's own session stores (see SessionDataGuard).
type shell struct {
	sb      sandbox.Spec
	shell   sandbox.Shell
	guard   SessionDataGuard
	workDir string
	timeout time.Duration
	// terminal, when non-nil, runs foreground commands in a host-owned terminal
	// (ACP terminal/*). Only consulted when the local OS sandbox is not
	// enforcing — a host terminal cannot honor the confinement configuration —
	// and never for background jobs, which need the local job manager.
	terminal TerminalRunner
}

type shellParams struct {
	Command                     string `json:"command"`
	RunInBackground             bool   `json:"run_in_background"`
	PreserveBackgroundProcesses bool   `json:"preserve_background_processes"`
}

func (shell) Name() string { return "shell" }

func (b shell) Description() string {
	sh := b.resolved()
	if sh.Kind == sandbox.ShellPowerShell {
		shellName := "Windows PowerShell"
		chaining := "';' runs both regardless; 'if ($?) { ... }' is conditional. '&&' and '||' are NOT parsed."
		if sh.SupportsChaining() {
			shellName = "PowerShell 7 (pwsh)"
			chaining = "'&&' and '||' are parsed for conditional chaining; ';' runs both regardless."
		}
		return fmt.Sprintf("Execute a command in the shell and return combined stdout/stderr. "+
			"NOTE: shell is not available on this host — commands run under %s, so write PowerShell, not shell:\n"+
			"  - chaining: %s\n"+
			"  - redirect/vars: $null not /dev/null; $env:VAR not $VAR; '2>$null' drops stderr.\n"+
			"  - file ops: Get-ChildItem (ls), Get-Content (cat), Remove-Item -Recurse -Force (rm -rf), Copy-Item (cp), Select-String (grep).\n"+
			"  - no head/tail/which/touch: use Select-Object -First/-Last N, (Get-Command x).Source, New-Item.\n"+
			"  - multi-line text to a native exe (e.g. git commit -m): use a single-quoted here-string @'...'@ (closing '@ at column 0)."+
			shellToolSteer, shellName, chaining)
	}
	return "Execute a command in the shell and return combined stdout/stderr." + shellToolSteer
}

// shellToolSteer points the model at the cross-platform built-in tools instead of
// shell utilities, so it doesn't reach for grep/cat/ls/find (absent or different
// on native Windows) when a native tool already does the job everywhere.
const shellToolSteer = " Use for builds, tests, git, package managers, etc. To search/read/list/edit/move files, prefer the dedicated tools (grep, read_file, ls, glob, edit_file, move_file) over shell grep/cat/ls/find/sed/mv/Move-Item — they behave identically on every OS. For symbol search or architecture questions, prefer LSP/read tools and targeted grep before shell commands."

// resolved returns the bound shell, resolving lazily for the zero-value instance
// (e.g. a registry that never went through ConfineShell).
func (b shell) resolved() sandbox.Shell {
	if b.shell.Path != "" {
		return b.shell
	}
	if b.sb.Shell.Path != "" {
		return b.sb.Shell
	}
	return sandbox.ResolveShell("", "", nil)
}

func (shell) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"Shell command to execute"},"run_in_background":{"type":"boolean","description":"Run detached: returns a job id immediately and keeps running across turns (no foreground timeout). Read new output with shell_output, wait with wait, stop it with kill_shell. Use for long-running commands like servers, watchers, or builds you don't need to block on."},"preserve_background_processes":{"type":"boolean","description":"After the shell command exits normally, keep any process-group members it intentionally left behind. Use only for deliberate daemonization, browser/GUI/session launchers such as playwright-cli open, or nohup/disown/setsid; cancellation and timeouts still kill the process group."}},"required":["command"]}`)
}

// ReadOnly is false: shell's effect cannot be inferred from args (rm, curl,
// git commit, etc. are all reachable). Conservative even when a particular
// command happens to be read-only — the agent batch decision can't tell.
func (shell) ReadOnly() bool { return false }

// SnipHint keeps both ends of command output equally: a build/test run's
// failure usually sits at the tail while the command and early context sit at
// the head, so neither end can be favored.
func (shell) SnipHint() tool.SnipHint {
	return tool.SnipHint{Head: 40, Tail: 40, HeadChars: 8000, TailChars: 8000}
}

func (b shell) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var p shellParams
	if err := json.Unmarshal(args, &p); err != nil {
		return "", fmt.Errorf("invalid args: %w", err)
	}
	if p.Command == "" {
		return "", fmt.Errorf("command is required")
	}

	sh := b.resolved()
	if !sh.SupportsChaining() && (hasUnquotedSeq(p.Command, "&&") || hasUnquotedSeq(p.Command, "||")) {
		return "", fmt.Errorf("this shell is Windows PowerShell, which does not parse '&&' or '||'. " +
			"Sequence with ';' (both run regardless of the first's result), use 'if ($?) { ... }' for " +
			"conditional chaining, or issue the commands as separate calls")
	}

	// A host-owned terminal runs the command where the user watches it live.
	// Never when the OS sandbox is enforcing (the host cannot honor the local
	// confinement config), never when [secrets].filter_subprocess_env is on
	// (the host terminal spawns with its own unfiltered environment, which
	// would leak the credentials the user asked to strip), and never for
	// background jobs. ok=false falls back to local execution unchanged.
	if b.terminal != nil && !p.RunInBackground && !b.sb.Enforce() && !secrets.FilterSubprocessEnv() {
		if out, ok, err := b.terminal.RunCommand(ctx, p.Command, b.workDir, b.timeout); ok {
			return appendSessionDataHint(out, b.guard.CommandHint(b.workDir, p.Command)), err
		}
	}

	// Wrap in the OS sandbox when configured; otherwise argv is just the shell.
	argv, wrapped := shellSandboxCommand(b.sb, sh, p.Command)
	if b.sb.Enforce() && shellSandboxEscapeSessionAllowed(ctx, p.Command, args) {
		argv = unconfinedShellArgv(sh, p.Command)
		wrapped = false
	} else if b.sb.Enforce() && !wrapped {
		allow, reason, err := approveShellSandboxEscape(ctx, p.Command, args, i18n.M.SandboxEscapeWrapReason)
		if err != nil {
			return "", err
		}
		if !allow {
			if reason != "" {
				return "", fmt.Errorf("%s", reason)
			}
			return "", fmt.Errorf("%s", sandbox.UnavailableMessage())
		}
		argv = unconfinedShellArgv(sh, p.Command)
	}
	cmdEnv := shellCommandEnv(ctx)

	if p.RunInBackground {
		jm, ok := jobs.FromContext(ctx)
		if !ok {
			return "", fmt.Errorf("background execution is not available in this context")
		}
		workDir := b.workDir
		// The job runs under the manager's session context (no foreground timeout), so it
		// survives this turn; its combined output streams to the job buffer.
		job := jm.StartForSession(jobs.SessionFromContext(ctx), "shell", commandPreview(p.Command), func(jobCtx context.Context, out io.Writer) (string, error) {
			cmd := exec.CommandContext(jobCtx, argv[0], argv[1:]...)
			proc.HideWindow(cmd)
			cmd.Dir = workDir
			cmd.Env = cmdEnv
			cmd.WaitDelay = shellWaitDelay
			cmd.Stdout = out
			cmd.Stderr = out
			tracked, runErr := runShellProcess(jobCtx, cmd, sh, p.Command, shouldTrackShellProcess(wrapped, sh, p.Command, p.PreserveBackgroundProcesses))
			if shouldReapAfterRun(jobCtx, sh, p.Command, p.PreserveBackgroundProcesses) {
				reapShellProcess(cmd, tracked) // reap process-group stragglers the job left running (#3702)
			}
			return "", normalizeShellRunError(jobCtx, runErr, p.PreserveBackgroundProcesses)
		})
		msg := fmt.Sprintf("Started background job %q. It keeps running across turns; read new output with shell_output(job_id=%q), wait for it with wait, or stop it with kill_shell(job_id=%q).", job.ID, job.ID, job.ID)
		return appendSessionDataHint(msg, b.guard.CommandHint(b.workDir, p.Command)), nil
	}

	out, err := b.runForeground(ctx, p, sh, argv, wrapped, cmdEnv)
	return appendSessionDataHint(out, b.guard.CommandHint(b.workDir, p.Command)), err
}

// appendSessionDataHint appends the session-data guard warning to command
// output; with no output the hint stands alone. An empty hint is a no-op.
func appendSessionDataHint(out, hint string) string {
	if hint == "" {
		return out
	}
	if strings.TrimSpace(out) == "" {
		return hint
	}
	return out + "\n\n" + hint
}

func unconfinedShellArgv(sh sandbox.Shell, command string) []string {
	argv, _ := sandbox.Command(sandbox.Spec{}, sh, command)
	return argv
}

func approveShellSandboxEscape(ctx context.Context, command string, args json.RawMessage, reason string) (bool, string, error) {
	if !shellSandboxEscapePromptEnabled() {
		return false, "", nil
	}
	approver, ok := sandbox.EscapeApproverFrom(ctx)
	if !ok {
		return false, "", nil
	}
	return approver.ApproveSandboxEscape(ctx, sandbox.EscapeRequest{
		Command: command,
		Args:    append(json.RawMessage(nil), args...),
		Reason:  reason,
	})
}

func shellSandboxEscapeSessionAllowed(ctx context.Context, command string, args json.RawMessage) bool {
	if !shellSandboxEscapePromptEnabled() {
		return false
	}
	approver, ok := sandbox.EscapeApproverFrom(ctx)
	if !ok {
		return false
	}
	checker, ok := approver.(sandbox.EscapeSessionChecker)
	if !ok {
		return false
	}
	return checker.SandboxEscapeSessionAllowed(ctx, sandbox.EscapeRequest{
		Command: command,
		Args:    append(json.RawMessage(nil), args...),
		Reason:  i18n.M.SandboxEscapeRuntimeReason,
	})
}

func (b shell) runForeground(ctx context.Context, p shellParams, sh sandbox.Shell, argv []string, wrapped bool, cmdEnv []string) (string, error) {
	start := time.Now()

	fgTimeout := b.foregroundTimeout()
	var runCtx context.Context
	var cancelFn context.CancelFunc
	var cancelCause context.CancelCauseFunc

	if fgTimeout > 0 {
		runCtx, cancelFn = context.WithTimeout(ctx, fgTimeout)
		cancelCause = func(err error) {
			if cancelFn != nil {
				cancelFn()
			}
		}
	} else {
		var runCtxCause context.Context
		runCtxCause, cancelCause = context.WithCancelCause(ctx)
		runCtx = runCtxCause
		cancelFn = func() {
			if cancelCause != nil {
				cancelCause(nil)
			}
		}
	}
	defer cancelFn()

	var idleMgr *idleTimeoutManager
	if fgTimeout == 0 {
		var mgr *idleTimeoutManager
		mgr, runCtx = newIdleTimeoutManager(runCtx)
		idleMgr = mgr
	}

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	proc.HideWindow(cmd)
	cmd.Dir = b.workDir // "" lets exec use the process working directory
	cmd.Env = cmdEnv
	cmd.WaitDelay = shellWaitDelay
	var buf bytes.Buffer

	var w io.Writer = &buf
	if idleMgr != nil {
		resetFn := func() {
			idleMgr.reset()
		}
		writer := &idleResetWriter{
			w:       &buf,
			resetFn: resetFn,
		}
		w = io.Writer(writer)
	}

	if emit, ok := tool.ProgressFrom(ctx); ok {
		w = io.MultiWriter(w, newProgressWriter(emit))
	}
	cmd.Stdout = w
	cmd.Stderr = w
	tracked, err := runShellProcess(runCtx, cmd, sh, p.Command, shouldTrackShellProcess(wrapped, sh, p.Command, p.PreserveBackgroundProcesses))
	// A foreground command that spawned a lingering child (e.g. `bazel run`'s
	// server) leaves it in the process group; Wait only reaped the shell leader.
	// Kill the group so those don't accumulate into an OOM (#3702). On cancel/
	// timeout the command's Cancel path already did this; this covers normal exit.
	if shouldReapAfterRun(runCtx, sh, p.Command, p.PreserveBackgroundProcesses) {
		reapShellProcess(cmd, tracked)
	}
	err = normalizeShellRunError(runCtx, err, p.PreserveBackgroundProcesses)
	out := buf.String()

	if fgTimeout > 0 {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return out, fmt.Errorf("command timed out (> %s) after %v", fgTimeout, time.Since(start))
		}
	} else {
		if cause := context.Cause(runCtx); cause == errShellIdleTimeout {
			return out, fmt.Errorf("command timed out (> %s) after %v", idleTimeoutInitial, time.Since(start))
		}
	}
	if err != nil {
		// Non-zero exit: feed output and error back so the model can self-correct.
		errMsg := "command exited"
		if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) {
			errMsg = fmt.Sprintf("command exited: exit status %d", exitErr.ExitCode())
		} else {
			errMsg = fmt.Sprintf("command exited: %v", err)
		}
		if out != "" {
			return out, fmt.Errorf("%s\n\n--- Command Output ---\n%s", errMsg, out)
		}
		// No output captured: the bare reason stands alone. (errMsg already
		// carries the exit status, so wrapping err would repeat "exit status N".)
		return out, errors.New(errMsg)
	}
	return out, nil
}

func normalizeShellRunError(ctx context.Context, err error, preserveBackgroundProcesses bool) error {
	if preserveBackgroundProcesses && ctx.Err() == nil && errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

func shouldReapAfterRun(ctx context.Context, sh sandbox.Shell, command string, preserveBackgroundProcesses bool) bool {
	if ctx.Err() != nil {
		return true
	}
	if preserveBackgroundProcesses {
		return false
	}
	return sh.Kind != sandbox.ShellShell || !hasExplicitBackgroundKeepalive(command)
}

// hasExplicitBackgroundKeepalive detects common shell-level daemonization intent
// without letting a plain "cmd &" bypass #3702's stray process cleanup.
func hasExplicitBackgroundKeepalive(command string) bool {
	file, err := shellparse.ParseShell(command)
	if err != nil {
		return false
	}

	hasBackground := false
	hasKeepaliveCommand := false
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.Stmt:
			if n.Background {
				hasBackground = true
			}
		case *syntax.CallExpr:
			name, ok := staticShellCallName(n)
			if !ok {
				break
			}
			switch name {
			case "disown", "nohup", "setsid":
				hasKeepaliveCommand = true
			}
		}
		return !(hasBackground && hasKeepaliveCommand)
	})
	return hasBackground && hasKeepaliveCommand
}

func (b shell) foregroundTimeout() time.Duration {
	if b.timeout <= 0 {
		return 0
	}
	return b.timeout
}

func shouldTrackShellProcess(wrapped bool, sh sandbox.Shell, command string, preserveBackgroundProcesses bool) bool {
	if preserveBackgroundProcesses {
		return false
	}
	if runtime.GOOS == "windows" && wrapped {
		return false
	}
	return sh.Kind != sandbox.ShellShell || !hasExplicitBackgroundKeepalive(command)
}

func runShellProcess(ctx context.Context, cmd *exec.Cmd, sh sandbox.Shell, command string, track bool) (*proc.TrackedCommand, error) {
	return proc.RunCommand(ctx, cmd, proc.RunOptions{
		Track:           track,
		CancelWaitGrace: shellWaitDelay + time.Second,
		Source:          "shell_tool",
		ShellKind:       sh.Kind.String(),
		ShellPath:       sh.Path,
		CommandPreview:  commandPreview(command),
	})
}

func reapShellProcess(cmd *exec.Cmd, tracked *proc.TrackedCommand) {
	if tracked != nil {
		tracked.Kill()
		return
	}
	proc.KillTree(cmd)
}

// progressWriter forwards each chunk the command writes to a tool.ProgressFunc,
// so foreground shell output streams to the frontend as it is produced.
type progressWriter struct{ emit tool.ProgressFunc }

func newProgressWriter(emit tool.ProgressFunc) *progressWriter { return &progressWriter{emit: emit} }

func (w *progressWriter) Write(p []byte) (int, error) {
	w.emit(string(p))
	return len(p), nil
}

// hasUnquotedSeq reports whether seq appears in s outside any single- or
// double-quoted span, so a literal "a && b" string argument doesn't trip the
// PowerShell chaining guard.
func hasUnquotedSeq(s, seq string) bool {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if strings.HasPrefix(s[i:], seq) {
			return true
		}
	}
	return false
}

func staticShellCallName(call *syntax.CallExpr) (string, bool) {
	for _, arg := range call.Args {
		word, ok := shellparse.StaticWord(arg)
		if !ok {
			return "", false
		}
		if shellparse.IsAssignment(word) {
			continue
		}
		base := shellparse.WordBase(word)
		if base == "command" || base == "env" {
			continue
		}
		return base, true
	}
	return "", false
}

// commandPreview is a short single-line label for a background shell job, surfaced
// in the status bar and completion notices.
func commandPreview(cmd string) string {
	cmd = strings.TrimSpace(strings.ReplaceAll(cmd, "\n", " "))
	const max = 48
	r := []rune(cmd)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return cmd
}

func shellCommandEnv(ctx context.Context) []string {
	env := secrets.ProcessEnv()
	if runtime.GOOS == "windows" {
		return env
	}
	currentPath, _ := envValue(env, "PATH")
	if shellPath := strings.TrimSpace(shellShellPATH(ctx)); shellPath != "" {
		if merged := mergePathLists(shellPath, currentPath); merged != currentPath {
			env = setEnvValue(env, "PATH", merged)
		}
	}
	return env
}

func defaultShellShellPATH(ctx context.Context) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	shell := loginShell()
	if shell == "" {
		return ""
	}
	const marker = "__REX_SHELL_PATH__="
	script := "printf '\\n" + marker + "%s\\n' \"$PATH\""
	for _, args := range [][]string{
		{"-l", "-i", "-c", script},
		{"-l", "-c", script},
		{"-c", script},
	} {
		out := runShellPATHCommand(ctx, shell, args)
		if path := parseShellPATH(out, marker); path != "" {
			return path
		}
	}
	return ""
}

func loginShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		if hasPathSeparator(shell) {
			if isExecutableFile(shell) {
				return shell
			}
		} else if p, err := exec.LookPath(shell); err == nil {
			return p
		}
	}
	for _, shell := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if isExecutableFile(shell) {
			return shell
		}
	}
	return ""
}

func runShellPATHCommand(parent context.Context, shell string, args []string) []byte {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, args...)
	// Explicit env so the login-shell probe honors [secrets]
	// filter_subprocess_env instead of inheriting the full environment.
	cmd.Env = secrets.ProcessEnv()
	proc.PrepareShellPATHProbe(cmd)
	cmd.Stdin = strings.NewReader("")
	out, _ := cmd.CombinedOutput()
	return out
}

func parseShellPATH(out []byte, marker string) string {
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], marker) {
			return strings.TrimSpace(strings.TrimPrefix(lines[i], marker))
		}
	}
	return ""
}

func hasPathSeparator(s string) bool {
	return strings.ContainsAny(s, `/\`)
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

func setEnvValue(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && envKeyEqual(k, key) {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func envValue(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if ok && envKeyEqual(k, key) {
			return v, true
		}
	}
	return "", false
}

func envKeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func mergePathLists(primary, secondary string) string {
	var out []string
	seen := map[string]bool{}
	add := func(path string) {
		for _, part := range filepath.SplitList(path) {
			part = strings.TrimSpace(part)
			if part == "" || seen[part] {
				continue
			}
			seen[part] = true
			out = append(out, part)
		}
	}
	add(primary)
	add(secondary)
	return strings.Join(out, string(os.PathListSeparator))
}

// idleTimeoutManager manages an idle timeout context that extends on activity.
//
// The timeout is a single absolute deadline: it starts at initialTimeout and
// every activity (output) pushes it out by extendTimeout, never pulling it
// back in. A combined command such as "short; echo sep; long" therefore keeps
// its full initial budget after the separator's output instead of having the
// remaining time collapse to the shorter extension window.
type idleTimeoutManager struct {
	cancel   context.CancelCauseFunc
	timer    *time.Timer
	resetCh  chan struct{}
	deadline time.Time
	mu       sync.Mutex
}

func newIdleTimeoutManager(runCtx context.Context) (*idleTimeoutManager, context.Context) {
	runCtx, cancel := context.WithCancelCause(runCtx)
	m := &idleTimeoutManager{
		cancel:   cancel,
		timer:    time.NewTimer(idleTimeoutInitial),
		resetCh:  make(chan struct{}, 1),
		deadline: time.Now().Add(idleTimeoutInitial),
	}

	go func() {
		// Wait for either the timer to expire or a reset signal
		for {
			select {
			case <-m.timer.C:
				m.cancel(errShellIdleTimeout)
				return
			case <-m.resetCh:
				// Deferral-style extension: extend the absolute deadline by
				// idleTimeoutExtend from its current value (monotonic, never
				// shortened), then re-arm the timer for what remains.
				m.mu.Lock()
				m.deadline = m.deadline.Add(idleTimeoutExtend)
				if !m.timer.Stop() {
					select {
					case <-m.timer.C:
					default:
					}
				}
				remaining := time.Until(m.deadline)
				m.mu.Unlock()
				if remaining <= 0 {
					m.cancel(errShellIdleTimeout)
					return
				}
				m.timer.Reset(remaining)
			case <-runCtx.Done():
				m.timer.Stop()
				return
			}
		}
	}()

	return m, runCtx
}

func (m *idleTimeoutManager) reset() {
	select {
	case m.resetCh <- struct{}{}:
	default:
	}
}

// idleResetWriter wraps an io.Writer and triggers a reset function on each Write.
type idleResetWriter struct {
	w       io.Writer
	resetFn func()
}

func (iw *idleResetWriter) Write(p []byte) (n int, err error) {
	iw.resetFn()
	return iw.w.Write(p)
}
