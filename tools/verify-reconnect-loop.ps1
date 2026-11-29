param(
    [int]$Cycles = 20,
    [string]$InstallDir = 'D:\project\anyconnect\bin',
    [string]$PipeName = 'AnyConnectSplitTunnel-dashboard',
    [int]$DisconnectTimeout = 60,
    [int]$ConnectTimeout = 120,
    [int]$PauseSeconds = 3
)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$statePath = Join-Path $InstallDir 'data\dashboard-state.json'
$log = Join-Path $InstallDir 'logs\split-tunnel-{0}.log' -f (Get-Date -Format 'yyyy-MM-dd')

function Write-Step([string]$text) {
    $line = '{0}  {1}' -f (Get-Date -Format 'HH:mm:ss'), $text
    Write-Output $line
}

function Send-PipeCommand([string]$action, [string]$value) {
    $pipe = New-Object System.IO.Pipes.NamedPipeClientStream('.', $PipeName, [System.IO.Pipes.PipeDirection]::InOut)
    try {
        $pipe.Connect(5000)
        $utf8 = New-Object System.Text.UTF8Encoding($false)
        $writer = New-Object System.IO.StreamWriter($pipe, $utf8)
        $reader = New-Object System.IO.StreamReader($pipe, $utf8)
        $payload = [ordered]@{ action = $action; created_at = (Get-Date).ToUniversalTime().ToString('o') }
        if ($value) { $payload['value'] = $value }
        $writer.WriteLine(($payload | ConvertTo-Json -Compress))
        $writer.Flush()
        $reply = $reader.ReadLine()
        if ($reply -and $reply -match '"ok":false') { throw "命令被拒绝：$action $reply" }
        return $reply
    } finally {
        $pipe.Dispose()
    }
}

function Get-State {
    try {
        $s = Get-Content -LiteralPath $statePath -Raw -Encoding utf8 | ConvertFrom-Json
        return [pscustomobject]@{ State = $s.state; Phase = $s.phase; Backend = $s.backend; Status = $s.status_text }
    } catch { return $null }
}

function Wait-State([string]$want, [int]$timeoutSeconds) {
    $deadline = (Get-Date).AddSeconds($timeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        $s = Get-State
        if ($s -and $s.State -eq $want) { return $s }
        Start-Sleep -Milliseconds 400
    }
    return $null
}

$results = @()
Write-Step "=== 连续断开/重连 $Cycles 次开始（版本见日志）==="
for ($i = 1; $i -le $Cycles; $i++) {
    $row = [ordered]@{ Cycle = $i; OffSeconds = $null; OnSeconds = $null; Result = 'ok'; Note = '' }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    try {
        Send-PipeCommand 'disconnect' $null | Out-Null
        $s = Wait-State 'idle' $DisconnectTimeout
        if (-not $s) {
            $cur = Get-State
            $row.Result = 'fail'; $row.Note = "未进入 idle（当前 $($cur.State)/$($cur.Phase)）"
        } else {
            $row.OffSeconds = [math]::Round($sw.Elapsed.TotalSeconds, 1)
            Start-Sleep -Seconds $PauseSeconds
            $sw.Restart()
            Send-PipeCommand 'reconnect' $null | Out-Null
            $s2 = Wait-State 'connected' $ConnectTimeout
            if (-not $s2) {
                $cur = Get-State
                $row.Result = 'fail'; $row.Note = "未重新连上（当前 $($cur.State)/$($cur.Phase)）"
            } else {
                $row.OnSeconds = [math]::Round($sw.Elapsed.TotalSeconds, 1)
            }
        }
    } catch {
        $row.Result = 'fail'; $row.Note = $_.Exception.Message
    }
    $results += [pscustomobject]$row
    Write-Step ("第 {0,2} 轮：断开 {1}s / 重连 {2}s  {3} {4}" -f $row.Cycle, $row.OffSeconds, $row.OnSeconds, $row.Result, $row.Note)
    if ($row.Result -ne 'ok') {
        Write-Step "出现失败，停止后续轮次，避免把状态越弄越乱"
        break
    }
}
$done = ($results | Where-Object { $_.Result -eq 'ok' }).Count
Write-Step ("=== 结束：成功 {0}/{1} 轮 ===" -f $done, $results.Count)
$results | Format-Table -AutoSize | Out-String | Write-Output