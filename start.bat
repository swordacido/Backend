@echo off
setlocal
cd /d "%~dp0"

title Huasteca Backend

echo ==========================================
echo  Huasteca Backend - Inicio en Windows
echo ==========================================
echo.

where go >nul 2>nul
if errorlevel 1 (
    echo [ERROR] Go no esta instalado o no esta en el PATH.
    echo Instala Go 1.26 o superior desde https://go.dev/dl/
    echo y vuelve a ejecutar este archivo.
    echo.
    pause
    exit /b 1
)

set PORT=8080
set CORS_ORIGINS=http://localhost:4200,http://localhost:8080

echo [1/3] Descargando dependencias de Go...
go mod download
if errorlevel 1 (
    echo [ERROR] No se pudieron descargar las dependencias.
    echo.
    pause
    exit /b 1
)

echo [2/3] Compilando el servidor...
go build -o huasteca-server.exe ./cmd/server
if errorlevel 1 (
    echo [ERROR] La compilacion fallo.
    echo.
    pause
    exit /b 1
)

echo [3/3] Iniciando el servidor en http://localhost:8080 ...
echo La configuracion se lee de .env si existe; si no, se usan los valores por defecto.
echo Para MongoDB local se espera mongodb://localhost:27017/huasteca.
echo.

start "" /b powershell -NoProfile -ExecutionPolicy Bypass -Command "for ($i=0; $i -lt 60; $i++) { try { $r = Invoke-WebRequest -UseBasicParsing -Uri 'http://localhost:8080/health' -TimeoutSec 1; if ($r.StatusCode -eq 200) { Start-Process 'http://localhost:8080'; break } } catch {}; Start-Sleep -Seconds 1 }" >nul 2>nul

huasteca-server.exe

pause
