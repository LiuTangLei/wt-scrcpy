@echo off
setlocal
pushd "%~dp0" || exit /b 1
".\wt-scrcpy.exe" -open
set "result=%errorlevel%"
popd
if not "%result%"=="0" pause
exit /b %result%
