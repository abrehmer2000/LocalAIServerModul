@echo off
rem Doppelklick startet die Installation von KI-Basis unter Windows.
rem Die eigentliche Arbeit erledigt bootstrap\bootstrap-windows.ps1.
rem Nur ASCII-Text: die Eingabeaufforderung verwendet keine UTF-8-Codepage.
setlocal
set "BOOTSTRAP=%~dp0bootstrap\bootstrap-windows.ps1"
if not exist "%BOOTSTRAP%" goto not_extracted

powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%BOOTSTRAP%" %*
if errorlevel 1 goto failed
exit /b 0

:failed
echo.
echo Die Installation wurde nicht abgeschlossen.
pause
exit /b 1

:not_extracted
echo.
echo Die heruntergeladene ZIP-Datei ist noch nicht entpackt.
echo Bitte im Explorer mit der rechten Maustaste auf die ZIP-Datei klicken,
echo "Alle extrahieren" waehlen und diese Datei im entpackten Ordner oeffnen.
echo.
pause
exit /b 1
