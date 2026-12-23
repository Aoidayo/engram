Unicode true
Name "Engram"
OutFile "${OUTPUT}"
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\Engram"
Icon "..\..\src-tauri\icons\icon.ico"
!define KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Engram"
Page directory
Page instfiles
UninstPage uninstConfirm
UninstPage instfiles
Section
  SetOutPath "$INSTDIR"
  File "/oname=Engram.exe" "${BINARY}"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\Engram.lnk" "$INSTDIR\Engram.exe"
  WriteRegStr HKCU "${KEY}" "DisplayName" "Engram"
  WriteRegStr HKCU "${KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
SectionEnd
Section "Uninstall"
  Delete "$SMPROGRAMS\Engram.lnk"
  Delete "$INSTDIR\Engram.exe"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${KEY}"
SectionEnd
