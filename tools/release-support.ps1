# Release helpers shared by the packaging entry point and isolated tests.
function Invoke-ReleaseCommand {
    param([string]$Command, [string[]]$Arguments)
    & $Command @Arguments | Out-Host
    if ($LASTEXITCODE -ne 0) {
        throw "$Command failed with exit code $LASTEXITCODE."
    }
}

# Check the actual bundled binaries without developer-installed tools on PATH.
# These commands print versions only; they must never establish a VPN session.
function Invoke-IsolatedToolVersion {
    param([string]$Path, [string]$Arguments, [string]$ExpectedPattern)
    $resolvedTool = (Resolve-Path -LiteralPath $Path -ErrorAction Stop).Path
    $start = New-Object System.Diagnostics.ProcessStartInfo
    $start.FileName = $resolvedTool
    $start.Arguments = $Arguments
    $start.WorkingDirectory = Split-Path -Parent $resolvedTool
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.WindowStyle = [Diagnostics.ProcessWindowStyle]::Hidden
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.EnvironmentVariables['PATH'] = [Environment]::SystemDirectory + ';' + $env:SystemRoot
    $process = New-Object System.Diagnostics.Process
    $process.StartInfo = $start
    try {
        if (!$process.Start()) { throw "Cannot start bundled tool: $resolvedTool" }
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if (!$process.WaitForExit(10000)) {
            $process.Kill()
            throw "Bundled tool version check timed out: $resolvedTool"
        }
        $output = ($stdout.GetAwaiter().GetResult() + $stderr.GetAwaiter().GetResult()).Trim()
        if ($process.ExitCode -ne 0 -or $output -notmatch $ExpectedPattern) {
            throw "Bundled tool cannot run independently: $resolvedTool (exit $($process.ExitCode)). Check its DLLs and architecture. $output"
        }
        return $output
    } finally {
        $process.Dispose()
    }
}

function Assert-BundledToolsRunnable {
    param([string]$PayloadDir)
    foreach ($relative in @('openconnect\openconnect.exe', 'openconnect\wintun.dll', 'tools\sing-box.exe')) {
        $file = Join-Path $PayloadDir $relative
        if (!(Test-Path -LiteralPath $file -PathType Leaf) -or (Get-Item -LiteralPath $file).Length -eq 0) {
            throw "Bundled runtime file is missing or empty: $relative"
        }
    }
    $openConnectVersion = Invoke-IsolatedToolVersion (Join-Path $PayloadDir 'openconnect\openconnect.exe') '--version' 'OpenConnect version'
    $singBoxVersion = Invoke-IsolatedToolVersion (Join-Path $PayloadDir 'tools\sing-box.exe') 'version' 'sing-box version'
    Write-Host ('Bundled runtime verified with system-only PATH: ' + ($openConnectVersion -split "`n")[0].Trim())
    Write-Host ('Bundled runtime verified with system-only PATH: ' + ($singBoxVersion -split "`n")[0].Trim())
}

# Run the real bundled sing-box against configs produced by the production
# builder. Explicit JSON PASS events keep absent tests and skipped tools from
# satisfying the release gate.
function Assert-GeneratedSingBoxConfigs {
    param(
        [Parameter(Mandatory=$true)][string]$RepositoryRoot,
        [Parameter(Mandatory=$true)][string]$SingBoxPath
    )
    if (![IO.Path]::IsPathRooted($SingBoxPath) -or !(Test-Path -LiteralPath $SingBoxPath -PathType Leaf)) {
        throw 'Generated-config validation requires an existing absolute bundled sing-box path.'
    }
    $resolvedTool = (Resolve-Path -LiteralPath $SingBoxPath).Path
    $testNames = @('TestPackagedSingBoxAcceptsGeneratedConfigs', 'TestPackagedSingBoxAcceptsRuleFileConfigs')
    $expectedTests = @($testNames)
    foreach ($base in @('domestic-direct', 'VPN-preferred', 'domestic-direct-full-tunnel', 'VPN-preferred-full-tunnel')) {
        foreach ($suffix in @('', '-isp-dns', '-file-rule-set', '-isp-dns-file-rule-set')) {
            $expectedTests += $testNames[0] + '/' + $base + $suffix
        }
        foreach ($suffix in @('', '-isp')) { $expectedTests += $testNames[1] + '/' + $base + $suffix }
    }
    $previousTool = [Environment]::GetEnvironmentVariable('ANYCONNECT_PACKAGED_SINGBOX', 'Process')
    Push-Location -LiteralPath $RepositoryRoot
    try {
        $env:ANYCONNECT_PACKAGED_SINGBOX = $resolvedTool
        $output = @(& go test -json ./internal/tun -run ('^(' + ($testNames -join '|') + ')$') -count=1 2>&1)
        if ($LASTEXITCODE -ne 0) {
            throw ('Bundled sing-box generated-config validation failed: ' + ($output -join [Environment]::NewLine))
        }
        $passed = @{}
        foreach ($line in $output) {
            try { $event = $line.ToString() | ConvertFrom-Json -ErrorAction Stop }
            catch { throw "Invalid generated-config test report: $line" }
            if ($event.Action -in @('skip', 'fail')) {
                throw "Bundled sing-box generated-config validation did not pass: $($event.Test) ($($event.Action))."
            }
            if ($event.Action -eq 'pass' -and $event.Test) { $passed[$event.Test] = $true }
        }
        foreach ($name in $expectedTests) {
            if (!$passed.ContainsKey($name)) { throw "Missing successful generated-config validation: $name" }
        }
        Write-Host "Bundled sing-box accepted all $($expectedTests.Count - $testNames.Count) generated-config cases."
    } finally {
        [Environment]::SetEnvironmentVariable('ANYCONNECT_PACKAGED_SINGBOX', $previousTool, 'Process')
        Pop-Location
    }
}

function Assert-ReleaseVersion {
    param([string]$Version)
    if ($Version -notmatch '^\d+\.\d+\.\d+\.\d+$') {
        throw 'Version must contain four numeric components, e.g. 1.0.1.0.'
    }
    foreach ($part in $Version.Split('.')) {
        $number = 0
        if (![int]::TryParse($part, [ref]$number) -or $number -gt 65535) {
            throw 'Each version component must be between 0 and 65535.'
        }
    }
}

function Assert-EmbeddedVersion {
    # go build silently ignores a mistyped -X variable, so verify the release
    # version string is really embedded in the built executable (A4/T1-13).
    # Keep this file ASCII-only: Windows PowerShell 5.1 reads BOM-less files
    # with the ANSI code page.
    param([string]$Path, [string]$Version)
    Assert-ReleaseVersion $Version
    $bytes = [IO.File]::ReadAllBytes($Path)
    $text = [Text.Encoding]::GetEncoding(28591).GetString($bytes)
    if ($text.IndexOf($Version, [StringComparison]::Ordinal) -lt 0) {
        throw "Built executable does not embed release version ${Version}: $Path"
    }
}

function New-ReleaseResource {
    param([string]$Source, [string]$Destination, [string]$Version, [string]$Publisher)
    Assert-ReleaseVersion $Version
    $resource = Get-Content -LiteralPath $Source -Raw | ConvertFrom-Json
    $sourceDir = Split-Path -Parent $Source
    # go-winres resolves image paths relative to the generated JSON directory.
    $iconName = [IO.Path]::GetFileNameWithoutExtension($Destination) + '.ico'
    Copy-Item -LiteralPath (Join-Path $sourceDir $resource.RT_GROUP_ICON.APP.'0000') `
        -Destination (Join-Path (Split-Path -Parent $Destination) $iconName) -Force
    $resource.RT_GROUP_ICON.APP.'0000' = $iconName
    $resource.RT_MANIFEST.'#1'.'0409'.identity.version = $Version
    $versionInfo = $resource.RT_VERSION.'#1'.'0000'
    $versionInfo.fixed.file_version = $Version
    $versionInfo.fixed.product_version = $Version
    $versionInfo.info.'0409'.FileVersion = $Version
    $versionInfo.info.'0409'.ProductVersion = $Version
    $versionInfo.info.'0409'.CompanyName = $Publisher
    $json = $resource | ConvertTo-Json -Depth 20
    [IO.File]::WriteAllText($Destination, $json, (New-Object Text.UTF8Encoding($false)))
}

function New-ReleaseSigningSettings {
    param(
        [ValidateSet('Unsigned', 'Authenticode')][string]$Mode,
        [string]$Publisher, [string]$CertificateThumbprint,
        [ValidateSet('CurrentUser', 'LocalMachine')][string]$CertificateStore,
        [string]$SignToolPath, [string]$TimestampUrl
    )
    if ($Mode -eq 'Unsigned') {
        if ($CertificateThumbprint -or $SignToolPath -or $TimestampUrl) {
            throw 'Signing parameters require -SigningMode Authenticode.'
        }
        Write-Warning 'Unsigned build: no verified publisher identity; not an antivirus clearance.'
        return [pscustomobject]@{ Mode = $Mode }
    }
    if ([string]::IsNullOrWhiteSpace($Publisher)) {
        throw 'Authenticode requires the real publisher name via -Publisher.'
    }
    if ($CertificateThumbprint -notmatch '^[A-Fa-f0-9]{40}$') {
        throw 'Authenticode requires an exact 40-character certificate thumbprint.'
    }
    $timestampUri = $null
    if (![Uri]::TryCreate($TimestampUrl, [UriKind]::Absolute, [ref]$timestampUri) -or
        $timestampUri.Scheme -notin @('http', 'https')) {
        throw 'An explicit RFC 3161 HTTP(S) timestamp URL is required.'
    }
    $certificate = Get-Item -LiteralPath "Cert:\$CertificateStore\My\$CertificateThumbprint" -ErrorAction Stop
    if (!$certificate.HasPrivateKey -or $certificate.NotBefore -gt (Get-Date) -or $certificate.NotAfter -le (Get-Date)) {
        throw 'Signing certificate must be valid now and have an accessible private key.'
    }
    if ('1.3.6.1.5.5.7.3.3' -notin @($certificate.EnhancedKeyUsageList | ForEach-Object { $_.ObjectId.Value })) {
        throw 'Certificate must have the code-signing extended key usage.'
    }
    if ([string]::IsNullOrWhiteSpace($SignToolPath)) {
        $SignToolPath = (Get-Command signtool.exe -CommandType Application -ErrorAction Stop).Source
    }
    if (!(Test-Path -LiteralPath $SignToolPath -PathType Leaf)) {
        throw "SignTool not found: $SignToolPath"
    }
    return [pscustomobject]@{
        Mode = $Mode; Tool = $SignToolPath; Thumbprint = $CertificateThumbprint
        Store = $CertificateStore; TimestampUrl = $TimestampUrl
    }
}

function Invoke-ReleaseSigning {
    param([string]$Path, $Settings)
    if ($Settings.Mode -eq 'Unsigned') { return }
    $signArgs = @('sign', '/sha1', $Settings.Thumbprint, '/s', 'My', '/fd', 'SHA256',
        '/tr', $Settings.TimestampUrl, '/td', 'SHA256')
    if ($Settings.Store -eq 'LocalMachine') { $signArgs += '/sm' }
    Invoke-ReleaseCommand $Settings.Tool ($signArgs + @($Path))
    Invoke-ReleaseCommand $Settings.Tool @('verify', '/pa', '/all', '/tw', $Path)
    $signature = Get-AuthenticodeSignature -LiteralPath $Path
    if ($signature.Status -ne 'Valid' -or !$signature.SignerCertificate -or
        $signature.SignerCertificate.Thumbprint -ne $Settings.Thumbprint -or
        !$signature.TimeStamperCertificate) {
        throw "Release signature or timestamp verification failed: $Path"
    }
}

function Write-ReleaseManifest {
    param([string]$PayloadDir, [string]$Destination, [string]$Version, [string]$SigningMode)
    $payloadRoot = (Resolve-Path -LiteralPath $PayloadDir).Path.TrimEnd('\') + '\'
    $entries = @(Get-ChildItem -LiteralPath $PayloadDir -Recurse -File |
        Where-Object { $_.Name -notin @('.gitignore', 'README.txt') } |
        Sort-Object FullName | ForEach-Object {
            $signature = $null
            if ($_.Extension -in @('.exe', '.dll')) {
                $signature = (Get-AuthenticodeSignature -LiteralPath $_.FullName).Status.ToString()
            }
            [ordered]@{
                path = $_.FullName.Substring($payloadRoot.Length).Replace('\', '/')
                bytes = $_.Length
                sha256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash
                authenticode = $signature
            }
        })
    $manifest = [ordered]@{
        version = $Version; signingMode = $SigningMode
        generatedAtUtc = [DateTime]::UtcNow.ToString('o'); files = $entries
    }
    [IO.File]::WriteAllText($Destination, ($manifest | ConvertTo-Json -Depth 6), (New-Object Text.UTF8Encoding($false)))
}
