# Installs the MSI on a real Windows machine and walks the one-click path without a browser:
# install -> boot-like start while unconnected -> "Diesen Rechner verwenden" (the dashboard's own routes) -> restart ->
# autostart off -> on-demand start -> real inference through the gateway -> uninstall.
# Needs administrator rights and PowerShell 7. Usage: windows_msi_smoke.ps1 -Msi <msi> [-Model <tiny .gguf>]
# Without -Model the inference part is skipped (it downloads the llama.cpp runtime from the allowlist).
#Requires -Version 7
param([Parameter(Mandatory = $true)][string]$Msi, [string]$Model)
$ErrorActionPreference = 'Stop'

$Zentrale = 'KI-Basis-Zentrale'
$Agent = 'KI-Basis-Agent'
$DataRoot = Join-Path $env:ProgramData 'KI-Basis'
$ZentraleDir = Join-Path $DataRoot 'Zentrale'
$AgentDir = Join-Path $DataRoot 'Agent'
$Dashboard = 'http://127.0.0.1:3000' # loopback dashboard port; it forwards /admin/ to the API like the browser does
$Gateway = 'https://127.0.0.1:8443'  # must match the gateway certificate (issued for 127.0.0.1)
$NodeId = 'ci-node'
$ModelDir = Join-Path $env:ProgramData 'KI-Basis-CI' # outside the install folders, readable by the service account
$CaThumbprint = $null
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

# Log position before a step, so Wait-LogLine only accepts lines written afterwards.
function Get-LogEnd([string]$File) { if (Test-Path $File) { (Get-Item $File).Length } else { 0 } }

# Text the log gained since $From; the service keeps the file open, so open it shared.
function Read-LogSince([string]$File, [long]$From) {
    $stream = [IO.File]::Open($File, 'Open', 'Read', 'ReadWrite,Delete')
    try {
        $null = $stream.Seek($From, 'Begin')
        [IO.StreamReader]::new($stream).ReadToEnd()
    } finally { $stream.Dispose() }
}

function Wait-LogLine([string]$File, [long]$From, [string]$Pattern, [string]$What, [int]$Seconds = 30) {
    Wait-Until { (Read-LogSince $File $From) -match $Pattern } $What $Seconds | Out-Null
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
function Get-Overview { $r = Invoke-Admin 'GET' '/admin/overview' $null; if ($r.Status -eq 200) { $r.Json } }

function Get-NodeDevice { (Get-Overview).devices | Where-Object { $_.id -eq $NodeId -and -not $_.revoked } }

# $After is the received_at (Unix ms) of an earlier report: only a heartbeat that arrived later counts as fresh.
function Test-NodeReported([long]$After = 0) {
    $device = Get-NodeDevice
    [bool]($device -and $device.report.os -and [long]$device.report.received_at -gt $After)
}

function Assert-NoServiceFailures {
    $failures = Get-WinEvent -FilterHashtable @{
        LogName = 'System'; ProviderName = 'Service Control Manager'; Level = 1, 2; StartTime = $TestStart
    } -ErrorAction SilentlyContinue | Where-Object { $_.Message -match 'KI-Basis' }
    Assert (-not $failures) "Dienstfehler im Ereignisprotokoll:`n$($failures | ForEach-Object Message)"
}

# The service ended itself: stopped with exit code 0, which keeps the SCM from reporting an error.
function Assert-CleanExit([string]$Name) {
    $query = Service-Text 'queryex' $Name
    Assert ($query -match 'STATE\s*:\s*1\s+STOPPED') "$Name ist nicht gestoppt:`n$query"
    Assert ($query -match 'WIN32_EXIT_CODE\s*:\s*0\b') "Exit-Code des Dienstes $Name ist nicht 0:`n$query"
    Assert ($query -match 'SERVICE_EXIT_CODE\s*:\s*0\b') "Dienst-Exit-Code von $Name ist nicht 0:`n$query"
    Assert-NoServiceFailures
}

# The gateway certificate is signed by the installation CA; trust it machine-wide only for this run (removed in finally).
function Trust-GatewayCa {
    $file = Join-Path $ZentraleDir 'pki\ca.crt'
    Assert (Test-Path $file) "CA-Zertifikat fehlt: $file"
    $script:CaThumbprint = (Import-Certificate -FilePath $file -CertStoreLocation Cert:\LocalMachine\Root).Thumbprint
}

function Install-TestModel {
    $null = New-Item -ItemType Directory -Force $ModelDir
    $target = Join-Path $ModelDir 'test-model.gguf'
    Copy-Item $Model $target -Force
    # Must exist before the first service start: the agent reads settings.json only at startup. No binary is set,
    # so the agent fetches the llama.cpp runtime from its allowlist.
    $null = New-Item -ItemType Directory -Force $AgentDir
    $settings = @{ engine = 'http://127.0.0.1:8082'; models = (Join-Path $AgentDir 'models'); existing_model = $target }
    [IO.File]::WriteAllText((Join-Path $AgentDir 'settings.json'), ($settings | ConvertTo-Json -Compress), [Text.UTF8Encoding]::new($false))
}

# Real inference like the dashboard's setup: approve the agent's own file by SHA-256, start it, ask through the gateway.
function Test-Inference {
    $device = Wait-Until { $d = Get-NodeDevice; if ($d.report.local_sha256) { $d } } 'Agent meldet die SHA-256 der Modelldatei' 120
    $plan = @{ action = 'start'; gpu = 'cpu'; approve_sha256 = $device.report.local_sha256 }
    $start = Invoke-Admin 'POST' "/admin/nodes/$NodeId/action" $plan
    Assert ($start.Status -eq 202) "Modell starten: HTTP $($start.Status) $($start.Text)"
    # Runtime download (GitHub), checksum, engine start: generous limit.
    Wait-Until { (Get-Overview).nodes | Where-Object { $_.id -eq $NodeId -and $_.state -eq 'ready' } } 'Knoten ist bereit' 900 | Out-Null
    $key = (Invoke-Admin 'POST' '/admin/keys' @{ owner = 'ci-smoke' }).Json.key
    Assert ($key -like 'kb_*') 'API-Schlüssel wurde nicht erzeugt'
    Trust-GatewayCa
    $chat = @{ model = 'local-gguf'; max_tokens = 8; messages = @(@{ role = 'user'; content = 'Once upon a time' }) }
    $headers = @{ Authorization = "Bearer $key" }
    $answer = Invoke-Api 'POST' "$Gateway/v1/chat/completions" $headers ($chat | ConvertTo-Json -Depth 5 -Compress)
    Assert ($answer.Status -eq 200) "chat/completions: HTTP $($answer.Status) $($answer.Text)"
    Assert ($answer.Json.choices[0].message.content) "Antwort ohne Text: $($answer.Text)"
}

function Service-Text(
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

    Step 'Start wie beim Boot, noch nicht verbunden: Dienst beendet sich sauber'
    $agentLog = Join-Path $AgentDir 'service.log'
    $logPos = Get-LogEnd $agentLog
    & sc.exe start $Agent | Out-Null # no argument, like the machine boot; sc.exe's own result is not the verdict
    Wait-LogLine $agentLog $logPos 'noch nicht verbunden' 'service.log enthält die Abbruchzeile (nicht verbunden)'
    Wait-Until { (Get-ServiceState $Agent) -eq 'Stopped' } "$Agent beendet sich ohne Verbindung" 30
    Assert-CleanExit $Agent

    if ($Model) { Install-TestModel }
    Step '"Diesen Rechner verwenden": Agent-Dienst starten und anmelden'
    $start = Invoke-Admin 'POST' '/admin/local-agent/start' $null
    Assert ($start.Status -in 200, 202) "local-agent/start: HTTP $($start.Status) $($start.Text)"
    # Like the dashboard: retry the enrollment until the freshly started service answers.
    $enroll = @{ id = $NodeId; gateway = $Gateway; capacity = 1 }
    if ($Model) { $enroll.model = 'local-gguf' }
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
    # The last report is noted only once the old process is gone, so a newer one must come from the new process.
    Stop-Service $Agent -ErrorAction Stop
    Wait-Until { (Get-ServiceState $Agent) -eq 'Stopped' } "$Agent gestoppt"
    $lastReport = [long](Get-NodeDevice).report.received_at
    Start-Service $Agent -ErrorAction Stop
    Wait-Until { (Get-ServiceState $Agent) -eq 'Running' } "$Agent läuft nach dem Neustart"
    Wait-Until { Test-AgentConnected } 'Agent ist nach dem Neustart verbunden' 60
    Wait-Until { Test-NodeReported $lastReport } 'Zentrale erhält nach dem Neustart einen frischen Bericht des Knotens' 90

    Step 'Autostart aus, Neustart: Dienst beendet sich sauber'
    $off = Invoke-AgentSetup 'POST' '/setup/autostart' @{ enabled = $false }
    Assert ($off.Status -eq 200) "autostart aus: HTTP $($off.Status) $($off.Text)"
    Assert (Test-Path (Join-Path $AgentDir 'autostart.off')) 'autostart.off wurde nicht angelegt'
    Stop-Service $Agent -ErrorAction Stop
    Wait-Until { (Get-ServiceState $Agent) -eq 'Stopped' } "$Agent gestoppt"
    $logPos = Get-LogEnd $agentLog
    # The service ends itself right after starting; sc.exe may report that as an error, so its result is ignored
    # and the new log line, final state, exit code and event log decide.
    & sc.exe start $Agent | Out-Null
    Wait-LogLine $agentLog $logPos 'Autostart ist ausgeschaltet' 'service.log enthält die Autostart-aus-Zeile dieses Starts'
    Wait-Until { (Get-ServiceState $Agent) -eq 'Stopped' } "$Agent beendet sich bei ausgeschaltetem Autostart" 30
    Assert-CleanExit $Agent

    Step 'Starten trotz Autostart aus (Dashboard-Route, on-demand)'
    $lastReport = [long](Get-NodeDevice).report.received_at
    $demand = Invoke-Admin 'POST' '/admin/local-agent/start' $null
    Assert ($demand.Status -in 200, 202) "local-agent/start: HTTP $($demand.Status) $($demand.Text)"
    Wait-Until { (Get-ServiceState $Agent) -eq 'Running' } "$Agent läuft trotz autostart.off" 60
    Wait-Until { Test-AgentConnected } 'Agent ist nach dem Start auf Anforderung verbunden' 60
    Wait-Until { Test-NodeReported $lastReport } 'Zentrale erhält nach dem Start auf Anforderung einen frischen Bericht' 90
    Assert (Test-Path (Join-Path $AgentDir 'autostart.off')) 'autostart.off darf durch den Start nicht verschwinden'

    if ($Model) {
        Step 'Echte Inferenz: eigene GGUF-Datei, Laufzeit-Download, Antwort über das Gateway'
        Test-Inference
    }

    Step 'Deinstallation (msiexec /x)'
    Run-Msiexec @('/x', "`"$Msi`"") $UninstallLog
    foreach ($name in $Zentrale, $Agent) {
        Wait-Until { $null -eq (Get-Service $name -ErrorAction SilentlyContinue) } "Dienst $name ist entfernt" 60
    }
    $leftover = { Get-Process 'ki-basis', 'llama-server' -ErrorAction SilentlyContinue }
    Wait-Until { -not (& $leftover) } 'keine Prozesse ki-basis/llama-server mehr' 60
    $rules = Get-NetFirewallRule -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like '*KI-Basis*' }
    Assert (-not $rules) "Firewall-Regeln nach der Deinstallation übrig: $($rules.DisplayName -join ', ')"
    Write-Host "`nOK: Installation, Ein-Klick-Anmeldung, Neustart, Autostart aus, Inferenz und Deinstallation haben funktioniert."
}
catch {
    Write-Host $_
    Show-Diagnostics
    exit 1
}
finally {
    if ($CaThumbprint) { Remove-Item "Cert:\LocalMachine\Root\$CaThumbprint" -ErrorAction SilentlyContinue }
    Remove-Item $ModelDir -Recurse -Force -ErrorAction SilentlyContinue
}
