Unicode true

####
## EasyDownload Windows NSIS Installer
##
## Built by Wails (`wails build -platform windows/amd64 -nsis`) or manually via
## `makensis`. Configured for per-user installation (%LOCALAPPDATA%\Programs)
## so installs and in-app silent updates (/S /RELAUNCH /D=...) work smoothly
## without UAC elevation prompts.
####

!define REQUEST_EXECUTION_LEVEL "user"

!include "wails_tools.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

# Version metadata (must be 4 numeric parts for VIProductVersion/VIFileVersion)
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support
ManifestDPIAware true

!include "MUI2.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${PRODUCT_EXECUTABLE}"
!define MUI_FINISHPAGE_RUN_TEXT "$(LANG_RUN_AFTER_INSTALL)"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

LangString LANG_RUN_AFTER_INSTALL ${LANG_SIMPCHINESE} "安装完成后立即启动 ${INFO_PRODUCTNAME}"
LangString LANG_RUN_AFTER_INSTALL ${LANG_ENGLISH}     "Launch ${INFO_PRODUCTNAME} after installation"

LangString LANG_APP_RUNNING_MSG ${LANG_SIMPCHINESE} "检测到 ${INFO_PRODUCTNAME} 正在运行。请先关闭 ${INFO_PRODUCTNAME} 后点击「重试」，或点击「取消」中止安装。"
LangString LANG_APP_RUNNING_MSG ${LANG_ENGLISH}     "${INFO_PRODUCTNAME} appears to be running. Please close ${INFO_PRODUCTNAME} and click Retry, or click Cancel to abort."

LangString LANG_UNINST_RUNNING_MSG ${LANG_SIMPCHINESE} "检测到 ${INFO_PRODUCTNAME} 正在运行。请先关闭 ${INFO_PRODUCTNAME} 后点击「重试」，或点击「取消」中止卸载。"
LangString LANG_UNINST_RUNNING_MSG ${LANG_ENGLISH}     "${INFO_PRODUCTNAME} appears to be running. Please close ${INFO_PRODUCTNAME} and click Retry, or click Cancel to abort."

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\bin\${INFO_PROJECTNAME}-${ARCH}-installer.exe"
InstallDir "$LOCALAPPDATA\Programs\${INFO_PRODUCTNAME}"
InstallDirRegKey HKCU "${UNINST_KEY}" "InstallLocation"
ShowInstDetails show
ShowUnInstDetails show

# Wait until any running EasyDownload.exe releases its file lock (important
# during silent in-app auto-updates where the old process is shutting down).
Function WaitForAppUnlocked
    IfFileExists "$INSTDIR\${PRODUCT_EXECUTABLE}" 0 done
    retry_loop:
    StrCpy $R1 0
    ${Do}
        ClearErrors
        FileOpen $R0 "$INSTDIR\${PRODUCT_EXECUTABLE}" a
        ${IfNot} ${Errors}
            FileClose $R0
            Goto done
        ${EndIf}
        IntOp $R1 $R1 + 1
        ${If} $R1 >= 60
            IfSilent silent_fail
            MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$(LANG_APP_RUNNING_MSG)" IDRETRY retry_loop
            Abort
            silent_fail:
            SetErrorLevel 66
            Abort
        ${EndIf}
        Sleep 250
    ${Loop}
    done:
FunctionEnd

Function un.WaitForAppUnlocked
    IfFileExists "$INSTDIR\${PRODUCT_EXECUTABLE}" 0 done
    retry_loop:
    StrCpy $R1 0
    ${Do}
        ClearErrors
        FileOpen $R0 "$INSTDIR\${PRODUCT_EXECUTABLE}" a
        ${IfNot} ${Errors}
            FileClose $R0
            Goto done
        ${EndIf}
        IntOp $R1 $R1 + 1
        ${If} $R1 >= 60
            IfSilent silent_fail
            MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$(LANG_UNINST_RUNNING_MSG)" IDRETRY retry_loop
            Abort
            silent_fail:
            SetErrorLevel 66
            Abort
        ${EndIf}
        Sleep 250
    ${Loop}
    done:
FunctionEnd

Function .onInit
    !insertmacro wails.checkArchitecture
FunctionEnd

# Support `/RELAUNCH` passed by the in-app auto-updater alongside `/S`.
Function .onInstSuccess
    ${GetParameters} $R0
    ClearErrors
    ${GetOptions} $R0 "/RELAUNCH" $R1
    IfErrors done
    Exec '"$INSTDIR\${PRODUCT_EXECUTABLE}" --cleanup-update'
    done:
FunctionEnd

# Write per-user (SHCTX -> HKCU) Add/Remove Programs metadata including
# InstallLocation so upgrades automatically detect custom install folders.
!macro EasyDownload.writeUninstaller
    WriteUninstaller "$INSTDIR\uninstall.exe"

    SetRegView 64
    WriteRegStr   SHCTX "${UNINST_KEY}" "Publisher"            "${INFO_COMPANYNAME}"
    WriteRegStr   SHCTX "${UNINST_KEY}" "DisplayName"          "${INFO_PRODUCTNAME}"
    WriteRegStr   SHCTX "${UNINST_KEY}" "DisplayVersion"       "${INFO_PRODUCTVERSION}"
    WriteRegStr   SHCTX "${UNINST_KEY}" "DisplayIcon"          "$INSTDIR\${PRODUCT_EXECUTABLE}"
    WriteRegStr   SHCTX "${UNINST_KEY}" "InstallLocation"      "$INSTDIR"
    WriteRegStr   SHCTX "${UNINST_KEY}" "UninstallString"      "$\"$INSTDIR\uninstall.exe$\""
    WriteRegStr   SHCTX "${UNINST_KEY}" "QuietUninstallString" "$\"$INSTDIR\uninstall.exe$\" /S"
    WriteRegStr   SHCTX "${UNINST_KEY}" "URLInfoAbout"         "https://github.com/BlueOcean223/EasyDownload"
    WriteRegDWORD SHCTX "${UNINST_KEY}" "NoModify"             1
    WriteRegDWORD SHCTX "${UNINST_KEY}" "NoRepair"             1

    ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
    IntFmt $0 "0x%08X" $0
    WriteRegDWORD SHCTX "${UNINST_KEY}" "EstimatedSize" "$0"
!macroend

!macro EasyDownload.deleteUninstaller
    Delete "$INSTDIR\uninstall.exe"

    SetRegView 64
    DeleteRegKey SHCTX "${UNINST_KEY}"
!macroend

Section
    !insertmacro wails.setShellContext

    Call WaitForAppUnlocked

    !insertmacro wails.webview2runtime

    SetOutPath $INSTDIR

    !insertmacro wails.files

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortcut "$DESKTOP\${INFO_PRODUCTNAME}.lnk"    "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols

    !insertmacro EasyDownload.writeUninstaller
SectionEnd

Section "uninstall"
    !insertmacro wails.setShellContext

    Call un.WaitForAppUnlocked

    # Remove WebView2 user-data cache only; preserve user config, certs, and downloaded videos.
    RMDir /r "$APPDATA\${PRODUCT_EXECUTABLE}"

    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}.old"
    !insertmacro EasyDownload.deleteUninstaller
    RMDir "$INSTDIR"

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols
SectionEnd
