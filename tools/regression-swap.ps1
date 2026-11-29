param(
    [Parameter(Mandatory = $true)][string]$Source,
    [string]$InstallDir = 'D:\project\anyconnect\bin',
    [switch]$NoStart
)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$Source = [IO.Path]::GetFullPath($Source)
foreach ($name in @('anyconnect-split.exe', 'anyconnect-ui.exe')) {
    if (-not (Test-Path -LiteralPath (Join-Path $Source $name))) {
        throw "missing $name in $Source"
    }
}

# 0. 先备份当前正在用的二进制，出问题可以整体回滚。
$backup = Join-Path (Split-Path -Parent $InstallDir) 'artifacts\regression-20261106\rollback'
New-Item -ItemType Directory -Path $backup -Force | Out-Null
foreach ($name in @('anyconnect-split.exe', 'anyconnect-ui.exe')) {
    $current = Join-Path $InstallDir $name
    if (Test-Path -LiteralPath $current) {
        Copy-Item -LiteralPath $current -Destination (Join-Path $backup $name) -Force
    }
}
Write-Output "backup: $backup"

# 1. 优雅退出旧版本：投递 quit 命令，让它自己断开并清理路由。
$running = Get-Process anyconnect-split -ErrorAction SilentlyContinue
if ($running) {
    $cmdDir = Join-Path $InstallDir 'data\dashboard-commands'
    New-Item -ItemType Directory -Path $cmdDir -Force | Out-Null
    $command = @{ action = 'quit'; created_at = (Get-Date).ToUniversalTime().ToString('o') } | ConvertTo-Json
    $commandPath = Join-Path $cmdDir ("{0}-quit.json" -f [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds())
    Set-Content -LiteralPath $commandPath -Value $command -Encoding utf8
    for ($i = 0; $i -lt 80; $i++) {
        if (-not (Get-Process anyconnect-split -ErrorAction SilentlyContinue)) { break }
        Start-Sleep -Milliseconds 500
    }
    $left = Get-Process anyconnect-split -ErrorAction SilentlyContinue
    if ($left) {
        Write-Warning 'graceful quit timed out, forcing stop'
        $left | Stop-Process -Force
        Start-Sleep -Seconds 2
    }
    Write-Output 'old build stopped'
}

# 2. 替换二进制。
foreach ($name in @('anyconnect-split.exe', 'anyconnect-ui.exe')) {
    Copy-Item -LiteralPath (Join-Path $Source $name) -Destination (Join-Path $InstallDir $name) -Force
    Write-Output "installed $name"
}

# 3. 启动新版本（需要管理员）。
if (-not $NoStart) {
    Start-Process -FilePath (Join-Path $InstallDir 'anyconnect-split.exe') -WorkingDirectory $InstallDir
    Write-Output 'new build started'
}
