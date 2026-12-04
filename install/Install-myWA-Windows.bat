@echo off
setlocal
set "POP_NEEDED="

if exist "install-windows.ps1" goto :run_ps
if not exist "%~dp0install-windows.ps1" goto :not_found
pushd "%~dp0" || goto :not_found
set "POP_NEEDED=1"

:run_ps
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ".\install-windows.ps1" %*
set "RC=%ERRORLEVEL%"
if defined POP_NEEDED popd
if not "%RC%"=="0" goto :failed
echo.
pause
exit /b 0

:not_found
echo Could not find install-windows.ps1 in the current folder.
echo If you opened the .zip file directly in Explorer, click "Extract All" first, then run Install-myWA-Windows.bat from the extracted folder.
echo.
pause
exit /b 1

:failed
echo.
echo Installation failed.
pause
exit /b 1
