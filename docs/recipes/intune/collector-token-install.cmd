@echo off
rem Place the Console token where the Trustabl Discover task reads it, in a
rem folder only SYSTEM and Administrators can open. Package this file with a
rem file named collector-token beside it, as an Intune Win32 app.
set "D=%ProgramW6432%\Trustabl Discover"
if not exist "%D%" mkdir "%D%" || exit /b 1
icacls "%D%" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F >nul || exit /b 1
copy /y "%~dp0collector-token" "%D%\collector-token" >nul || exit /b 1
