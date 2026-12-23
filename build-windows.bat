@echo off
echo ====================================
echo   RWC Windows Build Script
echo ====================================
echo.

echo [1/4] Building Go server...
cd server
go build -o ..\app\server_binaries\rwc-server.exe .
if %errorlevel% neq 0 (
    echo FAILED: Go server build failed
    exit /b 1
)
echo OK: rwc-server.exe
cd ..

echo.
echo [2/4] Getting Flutter dependencies...
cd app
flutter pub get
if %errorlevel% neq 0 (
    echo FAILED: flutter pub get failed
    exit /b 1
)

echo.
echo [3/4] Building Flutter Windows app...
flutter build windows --release
if %errorlevel% neq 0 (
    echo FAILED: Flutter build failed
    exit /b 1
)

echo.
echo [4/4] Copying Go server to bundle...
copy server_binaries\rwc-server.exe build\windows\x64\runner\Release\rwc-server.exe

echo.
echo ====================================
echo   BUILD COMPLETE!
echo ====================================
echo.
echo Output: app\build\windows\x64\runner\Release\
dir build\windows\x64\runner\Release\
cd ..
