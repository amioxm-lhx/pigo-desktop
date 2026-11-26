; NSIS hooks for pigo-desktop.
;
; pigo.exe is bundled next to pigo-desktop.exe (see tauri.windows.conf.json)
; because remote_channel.rs::resolve_binary() looks for a sibling binary of the
; running executable. Tauri's generated uninstaller deletes only the resource
; files it lists literally (licenses/, bin/, models.dev/), so this extra
; top-level binary has to be removed here. Without it $INSTDIR stays
; non-empty and the final `RMDir "$INSTDIR"` fails, leaving an orphan folder.
!macro NSIS_HOOK_PREUNINSTALL
  Delete "$INSTDIR\pigo.exe"
!macroend
