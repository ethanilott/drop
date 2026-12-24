Unicode true
ManifestDPIAware true
RequestExecutionLevel user

!include "MUI2.nsh"

!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Drop"
!define NOTIFY_KEY "Software\Classes\AppUserModelId\Drop"
!define CLSID_KEY "Software\Classes\CLSID"
!define TOAST_ID "{0F82E845-CB89-4039-BDBF-67CA33254C76}"
!define WEBVIEW_KEY "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

Name "Drop"
OutFile "..\..\bin\Drop-${VERSION}-setup.exe"
InstallDir "$LOCALAPPDATA\Programs\Drop"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "Drop"
VIAddVersionKey "FileDescription" "Drop Setup"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "Copyright (c) 2026 ethanilott"

!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_FINISHPAGE_RUN "$INSTDIR\drop.exe"
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

!macro CloseDrop
  ${If} ${FileExists} "$INSTDIR\drop.exe"
    ExecWait '"$INSTDIR\drop.exe" --quit'
    Sleep 1000
  ${EndIf}
!macroend

Section
  !insertmacro CloseDrop
  SetOutPath $INSTDIR
  File "..\..\bin\drop.exe"

  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\${WEBVIEW_KEY}" "pv"
  ReadRegStr $1 HKCU "Software\${WEBVIEW_KEY}" "pv"
  ${If} "$0$1" == ""
    DetailPrint "Installing WebView2"
    File "/oname=$PLUGINSDIR\webview2.exe" "MicrosoftEdgeWebview2Setup.exe"
    ExecWait '"$PLUGINSDIR\webview2.exe" /silent /install'
  ${EndIf}

  CreateShortcut "$SMPROGRAMS\Drop.lnk" "$INSTDIR\drop.exe"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "Drop"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\drop.exe"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "ethanilott"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
SectionEnd

Section "Uninstall"
  !insertmacro CloseDrop
  Delete "$INSTDIR\drop.exe"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\Drop.lnk"
  RMDir /r "$APPDATA\drop"
  RMDir /r "$APPDATA\drop.exe" ; WebView2 data
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "drop"
  ; Left by notifications. 32-bit programs like this one see a different CLSID key by default.
  SetRegView 64
  ReadRegStr $0 HKCU "${NOTIFY_KEY}" "CustomActivator"
  ${If} $0 != "" ; or this would delete every CLSID
    DeleteRegKey HKCU "${CLSID_KEY}\$0"
    Delete "$TEMP\Drop$0.png"
  ${EndIf}
  ReadRegStr $0 HKCU "${CLSID_KEY}\${TOAST_ID}\LocalServer32" ""
  ${If} $0 == "$INSTDIR\drop.exe" ; other apps can use this ID too
    DeleteRegKey HKCU "${CLSID_KEY}\${TOAST_ID}"
  ${EndIf}
  DeleteRegKey HKCU "${NOTIFY_KEY}"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
SectionEnd
