# Installs the MSI on a real Windows machine and walks the one-click path without a browser:
# install -> "Diesen Rechner verwenden" (the dashboard's own routes) -> restart -> autostart off -> uninstall.
# Needs administrator rights and PowerShell 7. Usage: windows_msi_smoke.ps1 -Msi dist\KI-Basis-0.0.0-windows-amd64-unsigned.msi
#Requires -Version 7
param([Parameter(Mandatory = $true)][string]$Msi)
$ErrorActionPreference = 'Stop'

$Zentrale = 'KI-Basis-Zentrale'
$Agent = 'KI-Basis-Agent'
$DataRoot = Join-Path $env:ProgramData 'KI-Basis'
$ZentraleDir = Join-Path $DataRoot 'Zentrale'
$AgentDir = Join-Path $DataRoot 'Agent'
$Dashboard = 'http://127.0.0.1:3000' # loopback dashboard port; it forwards /admin/ to the API like the browser does
$Gateway = 'https://127.0.0.1:8443'  # must match the gateway certificate (issued for 127.0.0.1)
$NodeId = 'ci-node'
$TestStart = Get-Date
$InstallLog = Join-Path $env:TEMP 'ki-basis-install.log'
$UninstallLog = Join-Path $env:TEMP 'ki-basis-uninstall.log'

function Step($text) { Write-Host "`n=== $text" }
function Assert($condition, $message) { if (-not $condition) { throw "FEHLER: $message" } }

# Polls until $Test returns something truthy; errors inside $Test count as "not yet".
function Wait-Until([scriptblock]$Test, [string]$What, [int]$Seconds = 60) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    do {
        try { $value = & $Test; if ($value) { return $value } } catch { }
        Start-Sleep -Seconds 1
    } while ((Get-Date) -lt $deadline)
    throw "FEHLER: Zeitüberschreitung ($Seconds s): $What"
}

function Run-Msiexec([string[]]$Arguments, [string]$Log) {
    $p = Start-Process msiexec.exe -ArgumentList ($Arguments + '/qn' + '/l*v' + "`"$Log`"") -Wait -PassThru
    # 3010 = success, reboot suggested
    Assert ($p.ExitCode -in 0, 3010) "msiexec $($Arguments -join ' ') endete mit Code $($p.ExitCode)"
}

# One call to a REST endpoint; HTTP errors are returned, not thrown, so callers can look at the error code.
function Invoke-Api([string]$Method, [string]$Url, [hashtable]$Headers, [string]$Body) {
    $arguments = @{ Method = $Method; Uri = $Url; Headers = $Headers; SkipHttpErrorCheck = $true; NoProxy = $true; TimeoutSec = 60 }
    if ($Body) { $arguments.Body = $Body; $arguments.ContentType = 'application/json' }
    $r = Invoke-WebRequest @arguments
    $json = $null
    try { $json = $r.Content | ConvertFrom-Json } catch { }
    [pscustomobject]@{ Status = [int]$r.StatusCode; Text = [string]$r.Content; Json = $json }
}

# The dashboard's admin key lives in the Zentrale's data folder; administrators may read it (the installer relies on that).
function Read-AdminKey {
    foreach ($name in 'admin-access.json', 'access.json', 'new-api-key.json') {
        $file = Join-Path $ZentraleDir $name
        if (Test-Path $file) {
            $key = (Get-Content $file -Raw | ConvertFrom-Json).key
            if ($key -like 'kb_*') { return $key }
        }
    }
    throw "FEHLER: kein Admin-Schlüssel in $ZentraleDir"
}

function Invoke-Admin([string]$Method, [string]$Path, $Body) {
    $headers = @{ Authorization = "Bearer $script:AdminKey"; 'X-User-ID' = 'ci-smoke' }
    $json = if ($null -ne $Body) { $Body | ConvertTo-Json -Compress } else { '{}' }
    Invoke-Api $Method "$Dashboard$Path" $headers $(if ($Method -eq 'POST') { $json })
}

# The agent publishes its loopback setup address and token in its data folder; they change with every service start.
function Invoke-AgentSetup([string]$Method, [string]$Path, $Body) {
    $session = Get-Content (Join-Path $AgentDir '.ui-session.json') -Raw | ConvertFrom-Json
    $json = if ($null -ne $Body) { $Body | ConvertTo-Json -Compress }
    Invoke-Api $Method "$($session.url)$Path" @{ 'X-Setup-Token' = $session.token } $json
}

function Service-Text([string]$Verb, [string]$Name) { (& sc.exe $Verb $Name) -join "`n" }

function Get-ServiceState([string]$Name) { (Get-Service $Name -ErrorAction SilentlyContinue).Status }

# True when the connected agent answers on its setup API, i.e. the service runs the connected (agent.json) path.
function Test-AgentConnected {
    $r = Invoke-AgentSetup 'GET' '/setup/status' $null
    $r.Status -eq 200 -and $r.Json.connected -eq $true
}

# What a node-less heartbeat proves: the Zentrale only stores a report (with the agent's OS) after the agent's
# mutual-TLS heartbeat arrived. No model is needed for that, so this is the honest "connected" condition here.
function Test-NodeReported {
    $r = Invoke-Admin 'GET' '/admin/overview' $null
    if ($r.Status -ne 200) { return $false }
    $device = $r.Json.devices | Where-Object { $_.id -eq $NodeId }
    [bool]($device -and -not $device.revoked -and $device.report.os)
}

function Show-Diagnostics {
    Write-Host "`n=== Diagnose"
    foreach ($log in $InstallLog, $UninstallLog) {
        if (Test-Path $log) { Write-Host "--- $log (Ende)"; Get-Content $log -Tail 60 }
    }
    foreach ($dir in $ZentraleDir, $AgentDir) {
        $file = Join-Path $dir 'service.log'
        if (Test-Path $file) { Write-Host "--- $file"; Get-Content $file -Tail 60 }
    }
    foreach ($name in $Zentrale, $Agent) { Write-Host (Service-Text 'queryex' $name) }
}

try {
    Step 'Installation (msiexec /i)'
    Run-Msiexec @('/i', "`"$Msi`"") $InstallLog

    Step 'Dienste, Startart, Dienstrechte'
    Assert ($null -ne (Get-Service $Zentrale -ErrorAction SilentlyContinue)) "Dienst $Zentrale fehlt"
    Assert ($null -ne (Get-Service $Agent -ErrorAction SilentlyContinue)) "Dienst $Agent fehlt"
    Wait-Until { (Get-ServiceState $Zentrale) -eq 'Running' } "$Zentrale läuft"
    # The MSI installs the agent with --no-start: nothing connects it yet.
    Assert ((Get-ServiceState $Agent) -eq 'Stopped') "$Agent sollte nach der Installation gestoppt sein"
    Assert ((Service-Text 'qc' $Agent) -match 'START_TYPE\s*:\s*2\b') "$Agent hat keine automatische Startart"
    # LocalService (the Zentrale's account) may query and start the agent service but never reconfigure or stop it.
    $sddl = (& sc.exe sdshow $Agent) -join ''
    # Match the LocalService ACE directly: piping nested arrays through Where-Object would flatten them.
    $local = [regex]::Matches($sddl, '\(A;;([A-Z]+);;;LS\)') | ForEach-Object { $_.Groups[1].Value }
    Assert ($local) "Dienst-SDDL enthält keinen Eintrag für LocalService: $sddl"
    $rights = foreach ($ace in $local) { [regex]::Matches($ace, '..') | ForEach-Object Value }
    Assert ($rights -contains 'RP') "LocalService darf den Agent-Dienst nicht starten: $sddl"
    foreach ($forbidden in 'DC', 'WP', 'DT', 'WD', 'WO', 'SD') {
        Assert ($rights -notcontains $forbidden) "LocalService hat das Recht $forbidden am Agent-Dienst: $sddl"
    }

    Step 'Zentrale erreichbar, Admin-Anmeldung'
    Wait-Until { (Invoke-Api 'GET' "$Dashboard/healthz" @{} $null).Status -eq 200 } 'Dashboard antwortet' 90
    $script:AdminKey = Read-AdminKey
    Assert ((Invoke-Admin 'GET' '/admin/overview' $null).Status -eq 200) 'Admin-Schlüssel wird von der Zentrale abgelehnt'

    Step '"Diesen Rechner verwenden": Agent-Dienst starten und anmelden'
    $start = Invoke-Admin 'POST' '/admin/local-agent/start' $null
    Assert ($start.Status -in 200, 202) "local-agent/start: HTTP $($start.Status) $($start.Text)"
    # Like the dashboard: retry the enrollment until the freshly started service answers.
    $enroll = @{ id = $NodeId; gateway = $Gateway; capacity = 1 }
    $result = Wait-Until {
        $r = Invoke-Admin 'POST' '/admin/local-agent' $enroll
        if ($r.Status -eq 409 -and $r.Text -match 'local_agent_unavailable') { return $false }
        $r
    } 'Agent-Dienst meldet sich an der Zentrale' 120
    Assert ($result.Status -eq 201) "local-agent: HTTP $($result.Status) $($result.Text)"
    Assert ($result.Json.node_id -eq $NodeId) "unerwartete Antwort: $($result.Text)"
    # autostart=true means the service accepted the start/flag request, which needs the SDDL start right.
    Assert ($result.Json.autostart -eq $true) "Autostart wurde nicht eingerichtet: $($result.Text)"
    Assert ((Get-ServiceState $Agent) -eq 'Running') "$Agent läuft nicht"
    Assert (Test-Path (Join-Path $AgentDir 'agent.json')) 'agent.json fehlt'
    Wait-Until { Test-NodeReported } "Zentrale hat einen Bericht des Knotens $NodeId" 90

    Step 'Neustart des Dienstes (Boot-Pfad mit agent.json)'
    # No start argument here, exactly like a machine boot: only a connected agent with autostart on may run.
    Restart-Service $Agent -ErrorAction Stop
    Wait-Until { (Get-ServiceState $Agent) -eq 'Running' } "$Agent läuft nach dem Neustart"
    Wait-Until { Test-AgentConnected } 'Agent ist nach dem Neustart verbunden' 60
    Assert (Test-NodeReported) 'Zentrale kennt den Knoten nach dem Neustart nicht mehr'

    Step 'Autostart aus, Neustart: Dienst beendet sich sauber'
    $off = Invoke-AgentSetup 'POST' '/setup/autostart' @{ enabled = $false }
    Assert ($off.Status -eq 200) "autostart aus: HTTP $($off.Status) $($off.Text)"
    Assert (Test-Path (Join-Path $AgentDir 'autostart.off')) 'autostart.off wurde nicht angelegt'
    Stop-Service $Agent -ErrorAction Stop
    Wait-Until { (Get-ServiceState $Agent) -eq 'Stopped' } "$Agent gestoppt"
    # The service ends itself right after starting; sc.exe may report that as an error, so its result is ignored
    # and the final state, exit code and event log decide.
    & sc.exe start $Agent | Out-Null
    Start-Sleep -Seconds 5
    Wait-Until { (Get-ServiceState $Agent) -eq 'Stopped' } "$Agent beendet sich bei ausgeschaltetem Autostart" 30
    $query = Service-Text 'queryex' $Agent
    Assert ($query -match 'WIN32_EXIT_CODE\s*:\s*0\b') "Exit-Code des Agent-Dienstes ist nicht 0:`n$query"
    Assert ($query -match 'SERVICE_EXIT_CODE\s*:\s*0\b') "Dienst-Exit-Code ist nicht 0:`n$query"
    $failures = Get-WinEvent -FilterHashtable @{
        LogName = 'System'; ProviderName = 'Service Control Manager'; Level = 1, 2; StartTime = $TestStart
    } -ErrorAction SilentlyContinue | Where-Object { $_.Message -match 'KI-Basis' }
    Assert (-not $failures) "Dienstfehler im Ereignisprotokoll:`n$($failures | ForEach-Object Message)"

    Step 'Deinstallation (msiexec /x)'
    Run-Msiexec @('/x', "`"$Msi`"") $UninstallLog
    foreach ($name in $Zentrale, $Agent) {
        Wait-Until { $null -eq (Get-Service $name -ErrorAction SilentlyContinue) } "Dienst $name ist entfernt" 60
    }
    Write-Host "`nOK: Installation, Ein-Klick-Anmeldung, Neustart, Autostart aus und Deinstallation haben funktioniert."
}
catch {
    Write-Host $_
    Show-Diagnostics
    exit 1
}
