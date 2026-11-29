param(
    [Parameter(Mandatory = $true)][string]$Action,
    [string]$Value,
    [int]$WaitStateSeconds = 0,
    [string]$WaitState = 'connected',
    [string]$InstallDir = 'D:\project\anyconnect\bin',
    [string]$PipeName = 'AnyConnectSplitTunnel-dashboard'
)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)

function Send-PipeCommand([string]$action, [string]$value) {
    $pipe = New-Object System.IO.Pipes.NamedPipeClientStream('.', $PipeName, [System.IO.Pipes.PipeDirection]::InOut)
    try {
        $pipe.Connect(3000)
        $utf8 = New-Object System.Text.UTF8Encoding($false)
        $writer = New-Object System.IO.StreamWriter($pipe, $utf8)
        $reader = New-Object System.IO.StreamReader($pipe, $utf8)
        $payload = [ordered]@{ action = $action; created_at = (Get-Date).ToUniversalTime().ToString('o') }
        if ($value) { $payload['value'] = $value }
        $writer.WriteLine(($payload | ConvertTo-Json -Compress))
        $writer.Flush()
        $reply = $reader.ReadLine()
        return $reply
    } finally {
        $pipe.Dispose()
    }
}

$reply = Send-PipeCommand $Action $Value
Write-Output "reply=$reply"

if ($WaitStateSeconds -gt 0) {
    $statePath = Join-Path $InstallDir 'data\dashboard-state.json'
    $deadline = (Get-Date).AddSeconds($WaitStateSeconds)
    $last = ''
    while ((Get-Date) -lt $deadline) {
        try {
            $snapshot = Get-Content -LiteralPath $statePath -Raw -Encoding utf8 | ConvertFrom-Json
            $last = "{0}/{1}" -f $snapshot.state, $snapshot.phase
            if ($snapshot.state -eq $WaitState) { break }
        } catch { }
        Start-Sleep -Milliseconds 500
    }
    $elapsed = [int]($WaitStateSeconds - ([Math]::Max(0, ($deadline - (Get-Date)).TotalSeconds)))
    Write-Output "state=$last elapsed~${elapsed}s"
}
