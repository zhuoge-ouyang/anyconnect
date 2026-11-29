$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'release-support.ps1')
$root = Split-Path -Parent $PSScriptRoot
$testDir = Join-Path $root ('artifacts\package-staging\release-tests-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $testDir | Out-Null
$script:checks = 0

function Assert-True {
    param([bool]$Condition, [string]$Message)
    if (!$Condition) { throw $Message }
    $script:checks++
}
function Assert-Throws {
    param([scriptblock]$Action, [string]$Pattern)
    $message = ''
    try { & $Action | Out-Null } catch { $message = $_.Exception.Message }
    Assert-True ($message -like $Pattern) "Expected error matching '$Pattern', got '$message'"
}

Assert-ReleaseVersion '1.0.1.0'
Assert-ReleaseVersion '65535.0.0.0'
foreach ($invalid in @('', '1.2.3', '1.2.3.4.5', '-1.0.0.0', '65536.0.0.0', '9999999999999.0.0.0')) {
    Assert-Throws { Assert-ReleaseVersion $invalid } '*version*'
}
$embedded = Join-Path $testDir 'embedded.bin'
[IO.File]::WriteAllBytes($embedded, [byte[]](@(0, 1, 2) + [Text.Encoding]::ASCII.GetBytes('1.0.13.0') + @(0)))
Assert-EmbeddedVersion -Path $embedded -Version '1.0.13.0'
$script:checks++
Assert-Throws { Assert-EmbeddedVersion -Path $embedded -Version '1.0.14.0' } '*does not embed release version*'
$unsigned = New-ReleaseSigningSettings -Mode Unsigned
Assert-True ($unsigned.Mode -eq 'Unsigned') 'Unsigned must be labeled explicitly.'
Assert-Throws { New-ReleaseSigningSettings -Mode Unsigned -CertificateThumbprint ('A' * 40) } '*require*Authenticode*'
Assert-Throws { New-ReleaseSigningSettings -Mode Authenticode } '*real publisher*'
Assert-Throws { New-ReleaseSigningSettings -Mode Authenticode -Publisher 'Test Publisher' } '*thumbprint*'
Assert-Throws { New-ReleaseSigningSettings -Mode Authenticode -Publisher 'Test Publisher' -CertificateThumbprint ('A' * 40) -TimestampUrl 'file:///tmp' } '*timestamp URL*'

$resource = Join-Path $testDir 'resource.json'
$source = Join-Path $root 'cmd\winres\winres.json'
$before = (Get-FileHash -LiteralPath $source).Hash
$testPublisher = -join [char[]]@(0x6D4B, 0x8BD5, 0x53D1, 0x5E03, 0x8005)
New-ReleaseResource -Source $source -Destination $resource -Version '1.2.3.4' -Publisher $testPublisher
$data = Get-Content -LiteralPath $resource -Raw -Encoding UTF8 | ConvertFrom-Json
Assert-True ($data.RT_VERSION.'#1'.'0000'.info.'0409'.CompanyName -eq $testPublisher) 'Publisher mismatch.'
Assert-True ($data.RT_VERSION.'#1'.'0000'.fixed.file_version -eq '1.2.3.4') 'Version mismatch.'
Assert-True ($data.RT_MANIFEST.'#1'.'0409'.identity.version -eq '1.2.3.4') 'Manifest mismatch.'
Assert-True (Test-Path -LiteralPath (Join-Path $testDir $data.RT_GROUP_ICON.APP.'0000')) 'Relative icon resource must exist.'
Assert-True ((Get-FileHash -LiteralPath $source).Hash -eq $before) 'Source resource was modified.'

$hostExe = (Get-Process -Id $PID).Path
Invoke-ReleaseCommand $hostExe @('-NoProfile', '-Command', 'exit 0')
Assert-Throws { Invoke-ReleaseCommand $hostExe @('-NoProfile', '-Command', 'exit 23') } '*exit code 23*'

# Exercise the isolated launch seam; no network or system configuration changes.
$originalPath = $env:PATH
$commandHost = Join-Path ([Environment]::SystemDirectory) 'cmd.exe'
$versionOutput = Invoke-IsolatedToolVersion $commandHost '/d /c echo runtime-test' '^runtime-test$'
Assert-True ($versionOutput -eq 'runtime-test') 'Version stdout must be preserved.'
$pathOutput = Invoke-IsolatedToolVersion $commandHost '/d /c echo %PATH%' '.'
Assert-True ($pathOutput -eq ([Environment]::SystemDirectory + ';' + $env:SystemRoot)) 'Tool must not use developer PATH.'
Assert-True ($env:PATH -eq $originalPath) 'Parent PATH must remain unchanged.'
Assert-Throws { Invoke-IsolatedToolVersion $commandHost '/d /c exit 23' '.' } '*exit 23*'
Assert-Throws { Invoke-IsolatedToolVersion $commandHost '/d /c echo wrong-tool' '^expected-tool$' } '*cannot run independently*'
$missingBundle = Join-Path $testDir 'missing-runtime'
New-Item -ItemType Directory -Path $missingBundle | Out-Null
Assert-Throws { Assert-BundledToolsRunnable $missingBundle } '*openconnect.exe*'
New-Item -ItemType Directory -Path (Join-Path $missingBundle 'openconnect') | Out-Null
Copy-Item -LiteralPath $commandHost -Destination (Join-Path $missingBundle 'openconnect\openconnect.exe')
Assert-Throws { Assert-BundledToolsRunnable $missingBundle } '*wintun.dll*'

# Exercise the generated-config gate with isolated JSON test events. The real
# production builder / bundled executable matrix is exercised separately by Go.
$script:configTestEvents = @()
$script:configTestExit = 0
$script:configTestArguments = @()
$testSingBox = Join-Path $testDir 'sing-box-fixture.exe'
Copy-Item -LiteralPath $commandHost -Destination $testSingBox
function go {
    param([Parameter(ValueFromRemainingArguments=$true)][string[]]$Arguments)
    $script:configTestArguments = $Arguments
    Assert-True ($env:ANYCONNECT_PACKAGED_SINGBOX -eq $testSingBox) 'Config gate must pass the exact bundled executable path.'
    $global:LASTEXITCODE = $script:configTestExit
    foreach ($event in $script:configTestEvents) { $event | ConvertTo-Json -Compress }
}
$configTestName = 'TestPackagedSingBoxAcceptsGeneratedConfigs'
$configRuleTestName = 'TestPackagedSingBoxAcceptsRuleFileConfigs'
$configCases = @($configTestName, $configRuleTestName)
foreach ($base in @('domestic-direct', 'VPN-preferred', 'domestic-direct-full-tunnel', 'VPN-preferred-full-tunnel')) {
    foreach ($suffix in @('', '-isp-dns', '-file-rule-set', '-isp-dns-file-rule-set')) { $configCases += $configTestName + '/' + $base + $suffix }
    foreach ($suffix in @('', '-isp')) { $configCases += $configRuleTestName + '/' + $base + $suffix }
}
$script:configTestEvents = @($configCases | ForEach-Object { [pscustomobject]@{ Action = 'pass'; Test = $_ } })
$allConfigPasses = $script:configTestEvents
$originalConfigTool = [Environment]::GetEnvironmentVariable('ANYCONNECT_PACKAGED_SINGBOX', 'Process')
$originalLocation = (Get-Location).Path
try {
    $env:ANYCONNECT_PACKAGED_SINGBOX = 'preserve-config-test-sentinel'
    Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox
    Assert-True ($script:configTestArguments -contains '-json' -and $script:configTestArguments -contains '-count=1') 'Config tests must emit uncached structured results.'
    Assert-True ($env:ANYCONNECT_PACKAGED_SINGBOX -eq 'preserve-config-test-sentinel') 'Successful config gate must restore environment.'
    Assert-True ((Get-Location).Path -eq $originalLocation) 'Successful config gate must restore working directory.'
    Assert-Throws { Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath 'relative.exe' } '*existing absolute*'
    $script:configTestEvents = @([pscustomobject]@{ Action = 'skip'; Test = $configTestName })
    Assert-Throws { Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox } '*did not pass*skip*'
    $script:configTestEvents = @([pscustomobject]@{ Action = 'fail'; Test = $configTestName })
    Assert-Throws { Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox } '*did not pass*fail*'
    $script:configTestEvents = @()
    Assert-Throws { Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox } '*Missing successful*'
    $script:configTestEvents = @($allConfigPasses | Where-Object { $_.Test -ne ($configTestName + '/domestic-direct-isp-dns') })
    Assert-Throws { Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox } '*Missing successful*isp-dns*'
    $script:configTestEvents = $allConfigPasses
    $script:configTestExit = 23
    Assert-Throws { Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox } '*validation failed*'
    Assert-True ($env:ANYCONNECT_PACKAGED_SINGBOX -eq 'preserve-config-test-sentinel') 'Failing config gate must restore environment.'
    Assert-True ((Get-Location).Path -eq $originalLocation) 'Failing config gate must restore working directory.'
    $script:configTestExit = 0
    [Environment]::SetEnvironmentVariable('ANYCONNECT_PACKAGED_SINGBOX', $null, 'Process')
    $script:configTestEvents = $allConfigPasses
    Assert-GeneratedSingBoxConfigs -RepositoryRoot $root -SingBoxPath $testSingBox
    Assert-True ($null -eq [Environment]::GetEnvironmentVariable('ANYCONNECT_PACKAGED_SINGBOX', 'Process')) 'Config gate must restore an absent environment value.'
} finally {
    [Environment]::SetEnvironmentVariable('ANYCONNECT_PACKAGED_SINGBOX', $originalConfigTool, 'Process')
}

# Signature validation is isolated: no certificate creation, import or network calls.
$script:commands = @()
function Invoke-ReleaseCommand {
    param([string]$Command, [string[]]$Arguments)
    $script:commands += ,$Arguments
}
$script:fakeSignature = [pscustomobject]@{
    Status = 'Valid'; SignerCertificate = [pscustomobject]@{ Thumbprint = 'A' * 40 }
    TimeStamperCertificate = [pscustomobject]@{ Subject = 'test timestamp' }
}
function Get-AuthenticodeSignature { param([string]$LiteralPath) return $script:fakeSignature }
$settings = [pscustomobject]@{
    Mode = 'Authenticode'; Tool = 'test-signtool'; Thumbprint = 'A' * 40
    Store = 'LocalMachine'; TimestampUrl = 'https://timestamp.example.test'
}
Invoke-ReleaseSigning -Path 'test application.exe' -Settings $settings
Assert-True ($script:commands.Count -eq 2) 'Expected signing followed by verification.'
Assert-True ($script:commands[0] -contains '/sm') 'Machine-store selection missing.'
Assert-True ($script:commands[0] -contains '/tr') 'RFC 3161 timestamp missing.'
Assert-True ($script:commands[1] -contains '/pa') 'Authenticode verification missing.'
$script:fakeSignature.TimeStamperCertificate = $null
Assert-Throws { Invoke-ReleaseSigning 'test.exe' $settings } '*verification failed*'
$script:fakeSignature.TimeStamperCertificate = 'timestamp'
$script:fakeSignature.SignerCertificate.Thumbprint = 'B' * 40
Assert-Throws { Invoke-ReleaseSigning 'test.exe' $settings } '*verification failed*'
$script:fakeSignature.Status = 'NotTrusted'
Assert-Throws { Invoke-ReleaseSigning 'test.exe' $settings } '*verification failed*'

$payload = Join-Path $testDir 'payload'
New-Item -ItemType Directory -Path $payload | Out-Null
Copy-Item -LiteralPath $source -Destination (Join-Path $payload 'resource.json')
$manifest = Join-Path $testDir 'manifest.json'
Write-ReleaseManifest -PayloadDir $payload -Destination $manifest -Version '1.2.3.4' -SigningMode Unsigned
$inventory = Get-Content -LiteralPath $manifest -Raw | ConvertFrom-Json
Assert-True ($inventory.files.Count -eq 1) 'Payload manifest file count mismatch.'
Assert-True ($inventory.files[0].path -eq 'resource.json') 'Manifest must use relative paths.'
Assert-True ($inventory.files[0].sha256 -eq $before) 'Manifest hash mismatch.'
Write-Host "PASS: $script:checks release checks. Isolated evidence: $testDir"
