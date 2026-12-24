#Requires -Version 5.1
#Requires -RunAsAdministrator

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$testedBuild = 26100
$rdpPort = 3389
$listenerWait = [TimeSpan]::FromSeconds(90)
$beyondLoopback = '1.0.0.0-126.255.255.255', '128.0.0.0-255.255.255.255', '::2-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff'
$userName = 'win-rdp-e2e'
$passwordFile = Join-Path $env:RUNNER_TEMP 'win-rdp-e2e.pass'
$terminalServer = 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server'
$listenerKey = "$terminalServer\WinStations\RDP-Tcp"
$auditPolicy = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System\Audit'
$processCreation = '{0CCE922B-69AE-11D9-BED3-505054503030}'
$processTermination = '{0CCE922C-69AE-11D9-BED3-505054503030}'
$privacyPolicy = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\OOBE'

function New-Password {
    $bytes = New-Object byte[] 16
    $generator = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $generator.GetBytes($bytes) } finally { $generator.Dispose() }
    'Aa1-' + [BitConverter]::ToString($bytes).Replace('-', '')
}

function Get-CertificateSHA256([Security.Cryptography.X509Certificates.X509Certificate2]$Certificate) {
    $sha256 = [Security.Cryptography.SHA256]::Create()
    try { [BitConverter]::ToString($sha256.ComputeHash($Certificate.RawData)).Replace('-', '') } finally { $sha256.Dispose() }
}

function Get-ListenerCertificate {
    $setting = Get-CimInstance -Namespace 'root/cimv2/TerminalServices' -ClassName Win32_TSGeneralSetting -Filter "TerminalName='RDP-Tcp'"
    Get-ChildItem -Path 'Cert:\LocalMachine\Remote Desktop' | Where-Object Thumbprint -EQ $setting.SSLCertificateSHA1Hash
}

if ($env:RUNNER_ENVIRONMENT -ne 'github-hosted') {
    throw 'This script creates an administrator and enables Remote Desktop, so it runs only on a disposable GitHub-hosted runner.'
}

$build = [Environment]::OSVersion.Version.Build
if ($build -ne $testedBuild) {
    throw "The runner is Windows build $build, but this test covers build $testedBuild; pick a runner image with that build."
}

$password = New-Password
Write-Output "::add-mask::$password"
Set-Content -LiteralPath $passwordFile -Value $password -NoNewline
New-LocalUser -Name $userName -Password (ConvertTo-SecureString $password -AsPlainText -Force) -PasswordNeverExpires | Out-Null
Add-LocalGroupMember -SID 'S-1-5-32-544' -Member $userName

New-Item -Path $privacyPolicy -Force | Out-Null
Set-ItemProperty -Path $privacyPolicy -Name DisablePrivacyExperience -Value 1

if (-not (Test-Path -LiteralPath $auditPolicy)) {
    New-Item -Path $auditPolicy | Out-Null
}
Set-ItemProperty -Path $auditPolicy -Name ProcessCreationIncludeCmdLine_Enabled -Value 1
foreach ($subcategory in $processCreation, $processTermination) {
    auditpol.exe /set "/subcategory:$subcategory" /success:enable /failure:enable | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "auditpol could not turn on auditing for $subcategory (exit code $LASTEXITCODE)."
    }
}

Set-NetFirewallProfile -All -Enabled True
foreach ($protocol in 'TCP', 'UDP') {
    New-NetFirewallRule -DisplayName "Block $protocol $rdpPort from the network" -Direction Inbound -Action Block `
        -Protocol $protocol -LocalPort $rdpPort -RemoteAddress $beyondLoopback | Out-Null
}

Set-ItemProperty -Path $listenerKey -Name UserAuthentication -Value 1
Set-ItemProperty -Path $listenerKey -Name SecurityLayer -Value 2
Set-ItemProperty -Path $listenerKey -Name fDisableCdm -Value 0
Set-ItemProperty -Path $listenerKey -Name fDisableClip -Value 0
Set-ItemProperty -Path $terminalServer -Name fDenyTSConnections -Value 0
Set-Service -Name TermService -StartupType Manual
Restart-Service -Name TermService -Force

$deadline = [DateTime]::UtcNow + $listenerWait
while ($true) {
    $listening = Get-NetTCPConnection -State Listen -LocalPort $rdpPort -ErrorAction Ignore
    $certificate = if ($listening) { Get-ListenerCertificate }
    if ($certificate) { break }
    if ([DateTime]::UtcNow -gt $deadline) {
        throw "Remote Desktop did not listen on port $rdpPort with a certificate within $listenerWait (listening: $([bool]$listening))."
    }
    Start-Sleep -Seconds 1
}

@(
    "WIN_RDP_E2E_TARGET=127.0.0.1:$rdpPort"
    "WIN_RDP_E2E_USER=$userName"
    "WIN_RDP_E2E_PASS_FILE=$passwordFile"
    "WIN_RDP_E2E_TLS_CERT_SHA256=$(Get-CertificateSHA256 $certificate)"
) | Add-Content -LiteralPath $env:GITHUB_ENV

Write-Output "Remote Desktop is up on Windows build $build for the local administrator $userName."
