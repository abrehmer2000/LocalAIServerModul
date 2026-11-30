#Requires -Version 5.1
<#
.SYNOPSIS
    Bootstrap for Windows, started by "KI-Basis installieren (Windows).cmd".

.DESCRIPTION
    Does only what cannot be done in Go: downloads the Go toolchain pinned in
    toolchain.txt, verifies its SHA-256 checksum, builds the installer with it
    and hands over. Everything else lives in the installer program
    (installer/cmd/installer). bootstrap-unix.sh is the macOS/Linux
    counterpart; keep both in step.

    Downloading and unpacking use curl.exe and tar.exe, which every supported
    Windows version (Windows 10 1803 and newer) ships. Files they write carry
    no "downloaded from the internet" mark, so SmartScreen does not block the
    programs built from them.

    This file is saved as UTF-8 with byte order mark: Windows PowerShell 5.1
    would otherwise read the German messages in the ANSI code page.

.NOTES
    All arguments are passed on to the installer unchanged, as in
    bootstrap-unix.sh, e.g. "-unattended -role agent" for the automated tests.
    The script therefore declares no parameters and is no advanced script
    (no CmdletBinding): only then does PowerShell keep arguments in $args.
#>
[Diagnostics.CodeAnalysis.SuppressMessageAttribute('PSAvoidUsingWriteHost', '',
    Justification = 'Progress text for a person watching the console window.')]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$installerDir = Split-Path -Parent $PSScriptRoot
$sourceDir = Split-Path -Parent $installerDir
$lockFile = Join-Path $PSScriptRoot 'toolchain.txt'

function Get-Platform {
    $architecture = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture
    switch ($architecture.ToString()) {
        'X64' { return 'windows-amd64' }
        'Arm64' { return 'windows-arm64' }
        default { throw "Dieser Prozessor wird nicht unterstützt: $architecture" }
    }
}

function Assert-Tool([string] $Name) {
    if (-not (Get-Command $Name -CommandType Application -ErrorAction SilentlyContinue)) {
        throw "$Name fehlt. Benötigt wird Windows 10 (Version 1803) oder neuer."
    }
}

function Read-ToolchainLock([string] $Platform) {
    $lock = @{ Source = ''; Version = ''; Archive = ''; Checksum = '' }
    foreach ($line in Get-Content -LiteralPath $lockFile) {
        $fields = -split $line
        if ($fields.Count -eq 0) { continue }
        if ($fields[0] -eq 'source') { $lock.Source = $fields[1] }
        elseif ($fields[0] -eq 'version') { $lock.Version = $fields[1] }
        elseif ($fields[0] -eq $Platform) {
            $lock.Archive = $fields[1]
            $lock.Checksum = $fields[2]
        }
    }
    if ($lock.Source -notmatch '^https://.+/$') { throw 'toolchain.txt: ungültige Quelle.' }
    if (-not $lock.Version -or -not $lock.Archive) { throw "toolchain.txt: kein Eintrag für $Platform." }
    if ($lock.Checksum -cnotmatch '^[0-9a-f]{64}$') { throw 'toolchain.txt: ungültige Prüfsumme.' }
    return $lock
}

# Out-Host keeps a tool's output on the console; inside a function it would
# otherwise become part of the function's return value.
function Invoke-Native([string] $Program, [string[]] $Arguments, [string] $FailureMessage) {
    & $Program @Arguments | Out-Host
    if ($LASTEXITCODE -ne 0) { throw $FailureMessage }
}

# The toolchain directory only appears through the final move, so an existing
# directory always holds a complete, verified toolchain.
function Install-Toolchain($Lock, [string] $CacheDir) {
    $displayVersion = $Lock.Version -replace '^go', ''
    $toolchainDir = Join-Path $CacheDir "toolchains\$($Lock.Version)"
    $goBinary = Join-Path $toolchainDir 'go\bin\go.exe'
    if (Test-Path -LiteralPath $goBinary -PathType Leaf) {
        Write-Host "Go $displayVersion ist bereits vorbereitet."
        return $goBinary
    }
    $downloads = Join-Path $CacheDir 'downloads'
    New-Item -ItemType Directory -Force -Path $downloads, (Join-Path $CacheDir 'toolchains') | Out-Null
    $archive = Join-Path $downloads "$($Lock.Archive).partial"

    Write-Host "Lade Go $displayVersion herunter (etwa 75 MB) ..."
    Invoke-Native 'curl.exe' @('--fail', '--location', '--proto', '=https', '--proto-redir', '=https',
        '--tlsv1.2', '--retry', '3', '--progress-bar', '--output', $archive, "$($Lock.Source)$($Lock.Archive)") `
        'Der Download ist fehlgeschlagen. Bitte die Internetverbindung prüfen.'
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash.ToLowerInvariant()
    if ($actual -ne $Lock.Checksum) {
        Remove-Item -LiteralPath $archive -Force
        throw 'Die Prüfsumme des Downloads stimmt nicht. Die Datei wurde gelöscht.'
    }

    $unpackDir = "$toolchainDir.partial.$PID"
    if (Test-Path -LiteralPath $unpackDir) { Remove-Item -LiteralPath $unpackDir -Recurse -Force }
    New-Item -ItemType Directory -Path $unpackDir | Out-Null
    Invoke-Native 'tar.exe' @('-xf', $archive, '-C', $unpackDir) 'Go konnte nicht entpackt werden.'
    Remove-Item -LiteralPath $archive -Force
    try {
        Move-Item -LiteralPath $unpackDir -Destination $toolchainDir
    }
    catch {
        Remove-Item -LiteralPath $unpackDir -Recurse -Force # another run finished first
    }
    if (-not (Test-Path -LiteralPath $goBinary -PathType Leaf)) { throw 'Go wurde nicht vollständig entpackt.' }
    return $goBinary
}

# Runs a Go command with the environment of internal/gobuild/settings.go; a
# Go test checks that every variable set there is set here as well. The
# variables apply to that command only and are restored afterwards: the
# installer started later must see the user's real APPDATA and HOME. An
# empty value removes a variable, which Go treats like an empty setting.
function Invoke-HermeticGo([string] $GoBinary, [string[]] $Arguments, [string] $CacheDir, [string] $FailureMessage) {

    $settings = @(
        'GOOS=', 'GOARCH=', 'CGO_ENABLED=0', 'GOTOOLCHAIN=local', 'GOENV=off', 'GOWORK=off',
        'GOFLAGS=-trimpath -modcacherw', 'GOROOT=',
        "GOPATH=$(Join-Path $CacheDir 'gopath')",
        "GOMODCACHE=$(Join-Path $CacheDir 'gomodcache')",
        "GOCACHE=$(Join-Path $CacheDir 'gocache')",
        'GOPROXY=https://proxy.golang.org', 'GOSUMDB=sum.golang.org',
        'GOPRIVATE=', 'GONOPROXY=', 'GONOSUMDB=', 'GOINSECURE=', 'GOEXPERIMENT=',
        "HOME=$(Join-Path $CacheDir 'home')",
        "XDG_CONFIG_HOME=$(Join-Path $CacheDir 'home\.config')",
        "APPDATA=$(Join-Path $CacheDir 'home\AppData')"
    )
    $saved = @{}
    try {
        foreach ($setting in $settings) {
            $name, $value = $setting -split '=', 2
            $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
            [Environment]::SetEnvironmentVariable($name, $value, 'Process')
        }
        Invoke-Native $GoBinary $Arguments $FailureMessage
    }
    finally {
        foreach ($name in $saved.Keys) {
            [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process')
        }
    }
}

# Prepares everything and returns the installer command line.
function Initialize-Installer([string[]] $Passed) {
    Write-Host 'KI-Basis Installation'
    Write-Host ''
    Assert-Tool 'curl.exe'
    Assert-Tool 'tar.exe'
    $platform = Get-Platform
    $cacheDir = Join-Path $env:LOCALAPPDATA 'KI-Basis\installer'
    New-Item -ItemType Directory -Force -Path $cacheDir | Out-Null

    $lock = Read-ToolchainLock $platform
    $goBinary = Install-Toolchain $lock $cacheDir

    Write-Host 'Der Installer wird vorbereitet ...'
    $installerBinary = Join-Path $cacheDir 'bin\ki-basis-installer.exe'
    # No telemetry: it would write counters and start a background process
    # that outlives the build. The setting applies to all later builds with
    # this cache, including those of the installer.
    Invoke-HermeticGo $goBinary @('telemetry', 'off') $cacheDir 'Go konnte nicht eingerichtet werden.'
    Invoke-HermeticGo $goBinary @('build', '-C', $installerDir, '-o', $installerBinary, './cmd/installer') $cacheDir `
        'Der Installer konnte nicht gebaut werden.'

    $arguments = @('-source', $sourceDir, '-go', $goBinary, '-cache', $cacheDir)
    $arguments += $Passed
    return @{ Program = $installerBinary; Arguments = $arguments }
}

try {
    $installer = Initialize-Installer -Passed $args
}
catch {
    Write-Host ''
    Write-Host "Fehler: $($_.Exception.Message)" -ForegroundColor Red
    exit 1
}

# Started at script level, not inside a function, so that the installer
# writes straight to the console and its exit code is passed on unchanged.
& $installer.Program @($installer.Arguments)
exit $LASTEXITCODE
