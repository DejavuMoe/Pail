package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The Windows installer, made with NSIS (makensis). It installs Pail for the
// current user, without administrator rights and where Pail can update
// itself, puts the pail command on the user's PATH, and its uninstaller,
// listed in Settings > Apps, takes all of that away again and keeps the
// settings and accounts, which are not in the program's folder.

// installerName is the file name of the installer of a target.
func installerName(version, arch string) string {
	return "Pail-v" + version + "-windows-" + arch + "-setup.exe"
}

// uninstallKey is the entry of Pail in Settings > Apps, under HKCU.
const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Pail`

// findMakensis returns the NSIS compiler: PAIL_MAKENSIS, else makensis on the
// PATH, else "" (no installer is made).
func findMakensis() string {
	if p := os.Getenv("PAIL_MAKENSIS"); p != "" {
		return p
	}
	if p, err := exec.LookPath("makensis"); err == nil {
		return p
	}
	return ""
}

// nsisString quotes s for an NSIS script.
func nsisString(s string) string {
	return `"` + strings.NewReplacer("$", "$$", `"`, `$\"`).Replace(s) + `"`
}

// installerScript is the NSIS script of the installer of version that
// installs the files of dir, which are files, and writes it to out. icon is
// the .ico of the installer and its uninstaller.
func installerScript(version, dir, out, icon string, files []string) (string, error) {
	desktop := executable("pail-desktop", "windows")
	var install strings.Builder
	found := false
	for _, f := range files {
		fmt.Fprintf(&install, "  File %s\n", nsisString(filepath.Join(dir, f)))
		found = found || f == desktop
	}
	if !found {
		return "", errors.New("the installer has no " + desktop)
	}
	core := strings.FieldsFunc(version, func(r rune) bool { return r == '-' || r == '+' })[0]
	return `Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma
Name "Pail"
OutFile ` + nsisString(out) + `
InstallDir "$LOCALAPPDATA\Programs\Pail"
; A newer version installs where the installed one is.
InstallDirRegKey HKCU "` + uninstallKey + `" "InstallLocation"
RequestExecutionLevel user
BrandingText " "
VIProductVersion "` + core + `.0"
VIAddVersionKey "ProductName" "Pail"
VIAddVersionKey "FileDescription" "Pail Setup"
VIAddVersionKey "FileVersion" ` + nsisString(version) + `
VIAddVersionKey "ProductVersion" ` + nsisString(version) + `
VIAddVersionKey "LegalCopyright" "Pail contributors"
!define MUI_ICON ` + nsisString(icon) + `
!define MUI_UNICON ` + nsisString(icon) + `
!define MUI_FINISHPAGE_RUN "$INSTDIR\` + desktop + `"
!define MUI_FINISHPAGE_SHOWREADME
!define MUI_FINISHPAGE_SHOWREADME_TEXT "$(DesktopShortcut)"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION CreateDesktopShortcut
!include "MUI2.nsh"
!include "FileFunc.nsh"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"
LangString DesktopShortcut ${LANG_ENGLISH} "Create a desktop shortcut"
LangString DesktopShortcut ${LANG_SIMPCHINESE} "创建桌面快捷方式"
LangString QuitFirst ${LANG_ENGLISH} "Pail is running. Quit it (from its icon in the notification area too), then try again."
LangString QuitFirst ${LANG_SIMPCHINESE} "Pail 正在运行。请先退出（包括通知区域里的图标），然后重试。"

; The folder is the uninstaller's to remove with all that is in it: inside a
; folder that holds other files, as one the user typed, Pail gets its own.
Function OwnFolder
  Push $0
  ReadRegStr $0 HKCU "` + uninstallKey + `" "InstallLocation"
  StrCmp $0 $INSTDIR done
  ${GetFileName} $INSTDIR $0
  StrCmp $0 "Pail" done
  ${DirState} $INSTDIR $0
  StrCmp $0 1 0 done
  StrCpy $INSTDIR "$INSTDIR\Pail"
  done:
  Pop $0
FunctionEnd

; Windows keeps the program of a running Pail open: it cannot be replaced
; or removed until Pail quits. A silent run gives up with exit code 2.
!macro WaitUntilQuit
  retry:
  IfFileExists "$INSTDIR\` + desktop + `" 0 quit
  ClearErrors
  FileOpen $0 "$INSTDIR\` + desktop + `" a
  IfErrors 0 closed
  MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$(QuitFirst)" /SD IDCANCEL IDRETRY retry
  SetErrorLevel 2
  Quit
  closed:
  FileClose $0
  quit:
!macroend

Section
  Call OwnFolder
  !insertmacro WaitUntilQuit
  SetOutPath "$INSTDIR"
` + install.String() + `  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortCut "$SMPROGRAMS\Pail.lnk" "$INSTDIR\` + desktop + `"
  WriteRegStr HKCU "` + uninstallKey + `" "DisplayName" "Pail"
  WriteRegStr HKCU "` + uninstallKey + `" "DisplayVersion" ` + nsisString(version) + `
  WriteRegStr HKCU "` + uninstallKey + `" "DisplayIcon" "$INSTDIR\` + desktop + `"
  WriteRegStr HKCU "` + uninstallKey + `" "Publisher" "Pail contributors"
  WriteRegStr HKCU "` + uninstallKey + `" "URLInfoAbout" "https://pail.download"
  WriteRegStr HKCU "` + uninstallKey + `" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "` + uninstallKey + `" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "` + uninstallKey + `" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "` + uninstallKey + `" "NoModify" 1
  WriteRegDWORD HKCU "` + uninstallKey + `" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKCU "` + uninstallKey + `" "EstimatedSize" "$0"
  ; pail:// setup links open Pail before its first start too (Pail registers
  ; them again, the same way, each time it starts).
  WriteRegStr HKCU "Software\Classes\pail" "" "URL:Pail"
  WriteRegStr HKCU "Software\Classes\pail" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\pail\DefaultIcon" "" '"$INSTDIR\` + desktop + `",0'
  WriteRegStr HKCU "Software\Classes\pail\shell\open\command" "" '"$INSTDIR\` + desktop + `" "%1"'
  ; The pail command, from any terminal opened from now on. The program edits
  ; the PATH: this installer reads at most 1024 characters of a value.
  ExecWait '"$INSTDIR\` + desktop + `" --register-path'
SectionEnd

; The finish page offers it, so silent installs (/S) make none.
Function CreateDesktopShortcut
  SetOutPath "$INSTDIR"
  CreateShortCut "$DESKTOP\Pail.lnk" "$INSTDIR\` + desktop + `"
FunctionEnd

Section "Uninstall"
  !insertmacro WaitUntilQuit
  ExecWait '"$INSTDIR\` + desktop + `" --unregister-path'
  Delete "$SMPROGRAMS\Pail.lnk"
  Delete "$DESKTOP\Pail.lnk"
  DeleteRegKey HKCU "` + uninstallKey + `"
  ; The links, unless another copy of Pail took them over since.
  ReadRegStr $0 HKCU "Software\Classes\pail\shell\open\command" ""
  StrCmp $0 '"$INSTDIR\` + desktop + `" "%1"' 0 +2
  DeleteRegKey HKCU "Software\Classes\pail"
  ; Last, so that the folder is gone once the uninstall is done. The settings
  ; and accounts are elsewhere and stay.
  RMDir /r "$INSTDIR"
SectionEnd
`, nil
}

// buildInstaller makes the installer of a Windows target from the files of
// dir with makensis, and returns its file name in out.
func buildInstaller(makensis, root, stage, dir, out, version, arch string, files []string) (string, error) {
	name := installerName(version, arch)
	// NSIS reads its script in the encoding of its byte order mark.
	script, err := installerScript(version, dir, filepath.Join(out, name), filepath.Join(root, "assets", "brand", "generated", "pail.ico"), files)
	if err != nil {
		return "", err
	}
	nsi := filepath.Join(stage, "installer-"+arch+".nsi")
	if err := os.WriteFile(nsi, append([]byte{0xEF, 0xBB, 0xBF}, script...), 0o644); err != nil {
		return "", err
	}
	// -V2: errors and warnings only. "-" starts an option on every system.
	cmd := exec.Command(makensis, "-V2", "-INPUTCHARSET", "UTF8", nsi)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("makensis: %w", err)
	}
	return name, nil
}
