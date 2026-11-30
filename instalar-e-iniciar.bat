@echo off
setlocal
cd /d "%~dp0"

title Huasteca Backend - Instalar e iniciar

echo ==========================================
echo  Huasteca Backend - Instalar e iniciar
echo ==========================================
echo.

where winget >nul 2>nul
if errorlevel 1 (
    echo [ERROR] winget no esta disponible en este Windows.
    echo Actualiza Windows 10/11 o instala Go manualmente desde https://go.dev/dl/
    echo.
    pause
    exit /b 1
)

where go >nul 2>nul
if not errorlevel 1 goto :go_listo

echo Instalando Go con winget...
winget install --id GoLang.Go -e --source winget --accept-source-agreements --accept-package-agreements
if errorlevel 1 (
    echo [ERROR] No se pudo instalar Go con winget.
    echo.
    pause
    exit /b 1
)
if exist "%ProgramFiles%\Go\bin\go.exe" set "PATH=%ProgramFiles%\Go\bin;%PATH%"

:go_listo
where go >nul 2>nul
if errorlevel 1 (
    echo [ERROR] Go sigue sin estar en el PATH. Cierra esta ventana, vuelve a abrirla e intenta de nuevo.
    echo.
    pause
    exit /b 1
)

echo Go detectado:
go version

echo.
echo Iniciando el proyecto con start.bat...
echo.
call "%~dp0start.bat"
