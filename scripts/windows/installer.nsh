; MyGo already supplies the directory page and remembers InstallLocation.
; Keep its English UI and offer the same choice in Simplified Chinese.
!insertmacro MUI_LANGUAGE "SimpChinese"
LangString MYGO_DESKTOP_SHORTCUT ${LANG_SIMPCHINESE} "创建桌面快捷方式"
LangString MYGO_APP_RUNNING ${LANG_SIMPCHINESE} "nelan 正在运行。继续将关闭 nelan。"
LangString MYGO_APP_STILL_RUNNING ${LANG_SIMPCHINESE} "无法关闭 nelan。请先退出应用，再重试。"

Var NelanTarget
LangString NelanChoose ${LANG_SIMPCHINESE} "输入安装路径，或点击“浏览”选择可写的文件夹。$\r$\n实际安装位置  $NelanTarget"
LangString NelanChoose ${LANG_ENGLISH} "Enter a path or browse for a writable folder.$\r$\nInstallation folder  $NelanTarget"
LangString NelanOccupied ${LANG_SIMPCHINESE} "此位置已有其他文件。请选择空文件夹或原有的 nelan 安装目录。$\r$\n$NelanTarget"
LangString NelanOccupied ${LANG_ENGLISH} "This location is in use. Choose an empty folder or your existing nelan installation.$\r$\n$NelanTarget"

; MyGo's uninstaller removes the entire installation directory. Preview
; OwnFolder's effective path without changing the edit control. A nonempty
; parent may resolve to a nelan subfolder that is itself already occupied.
Function .onVerifyInstDir
  Push $0
  Push $INSTDIR
  Call OwnFolder
  StrCpy $NelanTarget $INSTDIR
  Pop $INSTDIR
  ${DirState} "$NelanTarget" $0
  StrCmp $0 0 valid
  StrCmp $0 -1 0 existing
  IfFileExists "$NelanTarget" occupied valid
  existing:
    ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\top.voemp.nelan" "InstallLocation"
    StrCmp $0 "$NelanTarget" 0 occupied
    IfFileExists "$NelanTarget\nelan.exe" valid
    IfFileExists "$NelanTarget\Uninstall.exe" valid
  occupied:
    Pop $0
    IfSilent +2
    SendMessage $mui.DirectoryPage.Text ${WM_SETTEXT} 0 "STR:$(NelanOccupied)"
    Abort
  valid:
    Pop $0
    IfSilent +2
    SendMessage $mui.DirectoryPage.Text ${WM_SETTEXT} 0 "STR:$(NelanChoose)"
FunctionEnd

!macro customInit
  ; /S bypasses the directory page.
  IfSilent 0 +2
  Call .onVerifyInstDir
!macroend
