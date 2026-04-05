@echo off
setlocal EnableExtensions

set "SERVICE_NAME=MeXkey3TimeSync"
set "SCRIPT_DIR=%~dp0"
set "EXE_PATH=%SCRIPT_DIR%MeXkey3TimeSync.exe"

:menu
cls
echo ==========================================
echo         MeXkey3 Time Sync Service
echo ==========================================
echo.
echo Service name : %SERVICE_NAME%
echo Executable   : %EXE_PATH%
echo.
echo 1. Register service
echo 2. Start service
echo 3. Stop service
echo 4. Restart service
echo 5. Delete service
echo 6. Show service status
echo 0. Exit
echo.
set /p "CHOICE=Select an option: "

if "%CHOICE%"=="1" goto :install
if "%CHOICE%"=="2" goto :start
if "%CHOICE%"=="3" goto :stop
if "%CHOICE%"=="4" goto :restart
if "%CHOICE%"=="5" goto :remove
if "%CHOICE%"=="6" goto :status
if "%CHOICE%"=="0" goto :end

echo.
echo Invalid option.
call :pause_return
goto :menu

:install
call :require_admin || goto :menu

if not exist "%EXE_PATH%" (
    echo.
    echo Executable not found:
    echo %EXE_PATH%
    echo.
    echo Build it first with:
    echo go build -o .\MeXkey3TimeSync.exe .
    call :pause_return
    goto :menu
)

sc.exe query "%SERVICE_NAME%" >nul 2>&1
if not errorlevel 1 (
    echo.
    echo Service "%SERVICE_NAME%" already exists.
    call :pause_return
    goto :menu
)

echo.
echo Creating service "%SERVICE_NAME%"...
sc.exe create "%SERVICE_NAME%" binPath= "\"%EXE_PATH%\" -service" start= auto
echo.
call :pause_return
goto :menu

:start
call :require_admin || goto :menu
echo.
echo Starting service "%SERVICE_NAME%"...
sc.exe start "%SERVICE_NAME%"
echo.
call :pause_return
goto :menu

:stop
call :require_admin || goto :menu
echo.
echo Stopping service "%SERVICE_NAME%"...
sc.exe stop "%SERVICE_NAME%"
echo.
call :pause_return
goto :menu

:restart
call :require_admin || goto :menu
echo.
echo Restarting service "%SERVICE_NAME%"...
sc.exe stop "%SERVICE_NAME%"
if errorlevel 1 (
    echo.
    echo Stop failed.
    call :pause_return
    goto :menu
)

timeout /t 2 /nobreak >nul
sc.exe start "%SERVICE_NAME%"
echo.
call :pause_return
goto :menu

:remove
call :require_admin || goto :menu
echo.
set /p "CONFIRM=Delete service %SERVICE_NAME%? (y/N): "
if /I not "%CONFIRM%"=="Y" goto :menu

echo.
echo Deleting service "%SERVICE_NAME%"...
sc.exe delete "%SERVICE_NAME%"
echo.
call :pause_return
goto :menu

:status
echo.
sc.exe query "%SERVICE_NAME%"
echo.
call :pause_return
goto :menu

:require_admin
net session >nul 2>&1
if errorlevel 1 (
    echo.
    echo This action requires an Administrator command prompt.
    echo Reopen this script as administrator and try again.
    echo.
    call :pause_return
    exit /b 1
)
exit /b 0

:pause_return
pause
exit /b 0

:end
endlocal
exit /b 0
