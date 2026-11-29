param(
    [Parameter(Mandatory = $true)][ValidateSet('before', 'after', 'step')][string]$Phase,
    [string]$Label = '',
    [string]$InstallDir = 'D:\project\anyconnect\bin'
)
$ErrorActionPreference = 'Continue'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$root = Join-Path (Split-Path -Parent $InstallDir) 'artifacts\regression-20261106'
New-Item -ItemType Directory -Path $root -Force | Out-Null
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$name = if ($Label) { "$Phase-$Label-$stamp" } else { "$Phase-$stamp" }
$out = Join-Path $root $name
New-Item -ItemType Directory -Path $out -Force | Out-Null

function Save([string]$file, [string]$content) {
    $content | Out-File -FilePath (Join-Path $out $file) -Encoding utf8
}

Save 'meta.txt' (@(
        "phase=$Phase",
        "label=$Label",
        "time=$(Get-Date -Format o)",
        "install=$InstallDir"
    ) -join "`r`n")

Save 'default-routes.txt' ((Get-NetRoute -AddressFamily IPv4 -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue |
        Select-Object DestinationPrefix, NextHop, InterfaceIndex, RouteMetric, InterfaceMetric |
        Format-Table -AutoSize | Out-String))
Save 'route-table.txt' ((route print -4 2>&1) -join "`r`n")
Save 'adapters.txt' ((Get-NetAdapter -ErrorAction SilentlyContinue |
        Select-Object Name, InterfaceIndex, InterfaceDescription, Status |
        Format-Table -AutoSize | Out-String))
Save 'processes.txt' ((Get-Process anyconnect-split, anyconnect-ui, openconnect, sing-box, vpncli -ErrorAction SilentlyContinue |
        Select-Object Id, ProcessName, StartTime |
        Format-Table -AutoSize | Out-String))
Save 'ipv6-connections.txt' ((Get-NetTCPConnection -State Established -ErrorAction SilentlyContinue |
        Where-Object { $_.RemoteAddress -match ':' } |
        Select-Object LocalAddress, LocalPort, RemoteAddress, RemotePort, OwningProcess |
        Format-Table -AutoSize | Out-String))

$state = Join-Path $InstallDir 'data\dashboard-state.json'
if (Test-Path -LiteralPath $state) {
    Copy-Item -LiteralPath $state -Destination (Join-Path $out 'dashboard-state.json') -Force
    try {
        $snapshot = Get-Content -LiteralPath $state -Raw -Encoding utf8 | ConvertFrom-Json
        Save 'dashboard-state-summary.txt' (@(
                "state=$($snapshot.state)",
                "phase=$($snapshot.phase)",
                "status_text=$($snapshot.status_text)",
                "current_site=$($snapshot.current_site)",
                "backend=$($snapshot.backend)",
                "route_count=$($snapshot.route_count)",
                "error_code=$($snapshot.error_code)",
                "error_action=$($snapshot.error_action)",
                "last_error=$($snapshot.last_error)",
                "network_health=$($snapshot.network_health)"
            ) -join "`r`n")
    } catch {
        Save 'dashboard-state-summary.txt' "parse failed: $($_.Exception.Message)"
    }
}

$logDir = Join-Path $InstallDir 'logs'
$log = Get-ChildItem -LiteralPath $logDir -Filter 'split-tunnel-*.log' -ErrorAction SilentlyContinue |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
if ($log) {
    Save 'log-tail.txt' ((Get-Content -LiteralPath $log.FullName -Tail 300) -join "`r`n")
    $markers = Select-String -LiteralPath $log.FullName -Pattern `
        'Route batch reported success', 'still present after a successful', 'Local network changed',
    'VPN tunnel degraded', 'OpenConnect TUN backend started', 'rule files updated without restarting',
    'Disconnect requested', 'Automatic VPN recovery', 'data directory permissions',
    'Dashboard command pipe', 'Dashboard snapshot push', 'Quitting', 'normal-exit', 'taskkill' |
        Select-Object -Last 120
    Save 'log-markers.txt' (($markers | ForEach-Object { "$($_.LineNumber): $($_.Line)" }) -join "`r`n")
} else {
    Save 'log-tail.txt' 'no log file'
}

Write-Output "collected: $out"
