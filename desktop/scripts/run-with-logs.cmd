@echo off
rem Launch pigo-desktop with stderr captured to a file.
rem
rem Why: the release build is `windows_subsystem = "windows"` (no console) and
rem env_logger/tracing both write to stderr, so every log line and every Rust
rem panic message is discarded by Windows. This wrapper keeps them.
rem
rem Usage:
rem   run-with-logs.cmd                  -> D:\pigo-desktop\pigo-desktop.exe
rem   run-with-logs.cmd <path-to-exe>    -> any other build
rem
rem Crash vs clean exit: keep the window open after exit.
rem   101 / 0xC0000409 (STATUS_STACK_BUFFER_OVERRUN, also used by abort())
rem                         -> Rust panic / stack overflow
rem   0                       -> normal quit
rem   3221225786 (0xC000013A) -> killed by Ctrl+C / console close
setlocal

set "EXE=%~1"
if "%EXE%"=="" set "EXE=D:\pigo-desktop\pigo-desktop.exe"
if not exist "%EXE%" (
  echo Executable not found: %EXE%
  pause
  exit /b 2
)

set "LOGDIR=%USERPROFILE%\.pi-agent-go-desktop\logs"
if not exist "%LOGDIR%" mkdir "%LOGDIR%"

rem Keep the previous run around; the interesting one is the one before the fix.
if exist "%LOGDIR%\shell-last.log" move /y "%LOGDIR%\shell-last.log" "%LOGDIR%\shell-prev.log" >nul
set "LOG=%LOGDIR%\shell-last.log"

set RUST_LOG=debug
set RUST_BACKTRACE=full

echo Executable : %EXE%
echo Log file   : %LOG%
echo.
echo Close the app to see the exit code. Do not close this window first.
echo.

"%EXE%" 2>"%LOG%"
set "CODE=%ERRORLEVEL%"

echo.
echo Exit code: %CODE%
if "%CODE%"=="101" echo   ^> Rust panic (see the log tail)
if "%CODE%"=="-1073740791" echo   ^> 0xC0000409 abort / stack overflow
if "%CODE%"=="0" echo   ^> clean exit
echo.
pause
