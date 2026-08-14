package main

import (
	"os"
	"strings"
	"testing"
)

func TestInstallerCommandLineUsesVisibleUpdateModeAndKeepsDFlagLast(t *testing.T) {
	got := installerCommandLine(`C:\Temp\Rex Installer.exe`, `D:\Tools\Rex App`)
	want := `"C:\Temp\Rex Installer.exe" /REXUPDATE=1 /REXSTAGE=1 /D=D:\Tools\Rex App`
	if got != want {
		t.Fatalf("installerCommandLine = %q, want %q", got, want)
	}
	if strings.Contains(got, " /S") {
		t.Fatalf("auto-update must expose progress instead of using silent mode, got %q", got)
	}
	if !strings.HasSuffix(got, `/D=D:\Tools\Rex App`) {
		t.Fatalf("/D= must be the final unquoted NSIS token, got %q", got)
	}
}

func TestWindowsUpdateHandoffArgsCarryParentInstallAndRelaunch(t *testing.T) {
	got := windowsUpdateHandoffArgs(
		4242,
		`C:\Users\Jane Doe\AppData\Local\Rex\updates\Rex-windows-amd64-installer.exe`,
		strings.Repeat("a", 64),
		`D:\Tools\Rex App`,
		`D:\Tools\Rex App\rex-desktop.exe`,
		"v1.6.0",
		"2026-07-29T00:00:00Z",
		"transaction-1",
	)
	want := []string{
		"--parent-pid", "4242",
		"--installer", `C:\Users\Jane Doe\AppData\Local\Rex\updates\Rex-windows-amd64-installer.exe`,
		"--installer-sha256", strings.Repeat("a", 64),
		"--to-version", "v1.6.0",
		"--created-at", "2026-07-29T00:00:00Z",
		"--transaction-id", "transaction-1",
		"--install-dir", `D:\Tools\Rex App`,
		"--relaunch", `D:\Tools\Rex App\rex-desktop.exe`,
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestWindowsVersionedUpdateHandoffArgsDoNotRequireLegacyPendingIdentity(t *testing.T) {
	got := windowsVersionedUpdateHandoffArgs(
		4242,
		`C:\Temp\Rex-installer.exe`,
		strings.Repeat("b", 64),
		`D:\Tools\Rex`,
		`D:\Tools\Rex\rex-launcher.exe`,
		"v1.20.0",
	)
	want := []string{
		"--parent-pid", "4242",
		"--installer", `C:\Temp\Rex-installer.exe`,
		"--installer-sha256", strings.Repeat("b", 64),
		"--to-version", "v1.20.0",
		"--install-layout", "versioned-v1",
		"--install-dir", `D:\Tools\Rex`,
		"--relaunch", `D:\Tools\Rex\rex-launcher.exe`,
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	for _, legacy := range []string{"--created-at", "--transaction-id"} {
		if strings.Contains(strings.Join(got, " "), legacy) {
			t.Fatalf("versioned handoff must not carry legacy field %s", legacy)
		}
	}
}

func TestWindowsInstallerScriptWaitsBeforeCopyingExecutable(t *testing.T) {
	data, err := os.ReadFile("build/windows/installer/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	for _, want := range []string{
		`!define REX_UPDATE_HELPER "rex-update-helper.exe"`,
		`!define REX_GUARD "rex-guard.exe"`,
		`!define REX_LAUNCHER "rex-launcher.exe"`,
		`!define REX_CLI "rex-cli.exe"`,
		`!define REX_PORTABLE_ENTRY "Rex.exe"`,
		`!define REX_LAYOUT_INSTALLER "rex-layout-installer.exe"`,
		`!define REX_PAYLOAD_MANIFEST "rex-payload.json"`,
		`!define REX_PAYLOAD_SIGNATURE "rex-payload.json.minisig"`,
		"Var RexUpdateMode",
		"Var RexStageMode",
		`${GetOptions} $R0 "/REXUPDATE=" $R1`,
		`${GetOptions} $R0 "/REXSTAGE=" $R2`,
		"Function rex.skipSetupPageForUpdate",
		"Function rex.showUpdateProgress",
		`!define MUI_PAGE_CUSTOMFUNCTION_PRE rex.skipFinishPageForUpdate`,
		"Function rex.skipFinishPageForUpdate",
		`StrCmp $RexUpdateMode "1" 0 rex_show_finish_page`,
		"SetAutoClose true",
		"BringToFront",
		`LangString rexUpdateTitle ${LANG_ENGLISH} "Updating Rex"`,
		`LangString rexUpdateTitle ${LANG_SIMPCHINESE} "正在更新 Rex"`,
		`LangString rexUpdateTitle ${LANG_TRADCHINESE} "正在更新 Rex"`,
		`LangString rexUpdateSubtitle ${LANG_ENGLISH} "Installing the verified update. Rex will restart automatically."`,
		`LangString rexUpdateSubtitle ${LANG_SIMPCHINESE} "正在安装已验证的更新，完成后 Rex 将自动重启。"`,
		`LangString rexUpdateSubtitle ${LANG_TRADCHINESE} "正在安裝已驗證的更新，完成後 Rex 將自動重新啟動。"`,
		"Function rex.waitForExecutableUnlock",
		`FileOpen $1 "$INSTDIR\${PRODUCT_EXECUTABLE}" a`,
		`FileOpen $1 "$INSTDIR\versions\v${INFO_PRODUCTVERSION}\${PRODUCT_EXECUTABLE}" a`,
		`FileOpen $1 "$INSTDIR\${REX_GUARD}" a`,
		`FileOpen $1 "$INSTDIR\${REX_LAUNCHER}" a`,
		`FileOpen $1 "$INSTDIR\${REX_CLI}" a`,
		`FileOpen $1 "$INSTDIR\${REX_PORTABLE_ENTRY}" a`,
		"SetErrorLevel 1618",
		"Call rex.waitForExecutableUnlock",
		`File "/oname=${REX_UPDATE_HELPER}" "${REX_UPDATE_HELPER}"`,
		`File "/oname=${REX_CLI}" "${REX_CLI}"`,
		`File "/oname=${REX_LAYOUT_INSTALLER}" "${REX_GUARD}"`,
		`--activate-staging "$R9" --no-relaunch`,
		`File "/oname=${REX_PAYLOAD_MANIFEST}" "${REX_PAYLOAD_MANIFEST}"`,
		`File "/oname=${REX_PAYLOAD_SIGNATURE}" "${REX_PAYLOAD_SIGNATURE}"`,
		`Delete "$INSTDIR\${REX_UPDATE_HELPER}"`,
		`Delete "$INSTDIR\${REX_CLI}"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("project.nsi missing %q", want)
		}
	}
	finishPageHook := strings.Index(script, "!define MUI_PAGE_CUSTOMFUNCTION_PRE rex.skipFinishPageForUpdate")
	finishPage := strings.Index(script, "!insertmacro MUI_PAGE_FINISH")
	if finishPageHook < 0 || finishPage < 0 || finishPageHook > finishPage {
		t.Fatalf("update-only finish page hook must be attached to MUI_PAGE_FINISH (hook=%d page=%d)", finishPageHook, finishPage)
	}
	wait := strings.Index(script, "Call rex.waitForExecutableUnlock")
	copyFiles := strings.Index(script, "!insertmacro wails.files")
	if wait < 0 || copyFiles < 0 || wait > copyFiles {
		t.Fatalf("installer must wait for the running exe to unlock before wails.files (wait=%d copy=%d)", wait, copyFiles)
	}
	stageBranch := strings.Index(script, "StrCmp $RexStageMode \"1\" rex_stage_payload")
	if stageBranch < 0 || stageBranch > copyFiles {
		t.Fatalf("staging mode must bypass live executable unlock before payload extraction (branch=%d copy=%d)", stageBranch, copyFiles)
	}
	if !strings.Contains(script, "Goto rex_section_done") {
		t.Fatal("staging mode must skip registry, shortcuts, associations, and uninstaller")
	}
	if strings.Contains(script, `FileOpen $0 "$INSTDIR\current.json" w`) {
		t.Fatal("normal installer must delegate the current.json commit to the atomic Go activator")
	}
	metadataBranch := strings.Index(script, `rex_stage_payload:`)
	metadataFile := strings.Index(script, `File "/oname=${REX_PAYLOAD_MANIFEST}"`)
	normalInstall := strings.Index(script, `rex_normal_install:`)
	if metadataBranch < 0 || metadataFile < 0 || normalInstall < 0 || metadataBranch > metadataFile || metadataFile > normalInstall {
		t.Fatalf("payload manifest must be extracted only in staging mode (branch=%d file=%d)", metadataBranch, metadataFile)
	}
}

func TestDesktopBuildScriptCompilesAndPackagesWindowsUpdateHelper(t *testing.T) {
	data, err := os.ReadFile("../scripts/desktop-build.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	for _, want := range []string{
		`UPDATE_HELPER="rex-update-helper.exe"`,
		`go build -trimpath -o "$windows_resource_tool" ./cmd/windows-resource`,
		`GOOS=windows GOARCH="$arch" go build`,
		`./cmd/update-helper`,
		`build/windows/installer/$UPDATE_HELPER`,
		`stamp_windows_executable "build/windows/installer/$UPDATE_HELPER"`,
		`cp "build/windows/installer/$UPDATE_HELPER" "$payload_dir/$UPDATE_HELPER"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("desktop-build.sh missing %q", want)
		}
	}

	packageData, err := os.ReadFile("../scripts/package-windows-desktop.sh")
	if err != nil {
		t.Fatal(err)
	}
	packager := string(packageData)
	for _, want := range []string{
		`cp "$PAYLOAD/$UPDATE_HELPER" "$INSTALLER_DIR/$UPDATE_HELPER"`,
		`cp "$PAYLOAD/$UPDATE_HELPER" "$portable_staging/versions/$version_label/$UPDATE_HELPER"`,
		`"$ROOT/scripts/verify-windows-portable.sh" "$portable_staging"`,
	} {
		if !strings.Contains(packager, want) {
			t.Fatalf("package-windows-desktop.sh missing %q", want)
		}
	}
}

func TestWindowsUpdateRequiresObservedHelperHandoff(t *testing.T) {
	data, err := os.ReadFile("updater_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	if !strings.Contains(source, "return startWindowsUpdateHelper(") {
		t.Fatal("Windows update handoff does not require the observed helper path")
	}
	if strings.Contains(source, "return installerCommand(installerPath, installDir).Start()") {
		t.Fatal("Windows update silently falls back to an unobserved installer")
	}
	if !strings.Contains(source, "cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}") {
		t.Fatal("Windows handoff helper should stay hidden while NSIS shows update progress")
	}
	helperData, err := os.ReadFile("cmd/update-helper/main_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	helperSource := string(helperData)
	if strings.Contains(helperSource, "installerCommandLine(installer, installDir), HideWindow: true") {
		t.Fatal("update helper still hides the NSIS progress window")
	}
}
