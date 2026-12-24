#Requires -Version 7.4
#Requires -RunAsAdministrator

param([Parameter(Mandatory)][string]$Destination)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$maxEvents = 200

New-Item -ItemType Directory -Force -Path $Destination | Out-Null

qwinsta.exe | Out-File -LiteralPath (Join-Path $Destination 'sessions.txt')
Get-Process -IncludeUserName | Sort-Object SessionId, ProcessName | Format-Table SessionId, UserName, Id, ProcessName -AutoSize |
    Out-File -LiteralPath (Join-Path $Destination 'processes.txt') -Width 300

$agentHome = "C:\Users\$env:WIN_RDP_E2E_USER\AppData\Local\win-rdp-mcp"
if (Test-Path -LiteralPath $agentHome) {
    Get-ChildItem -LiteralPath $agentHome | Out-File -LiteralPath (Join-Path $Destination 'agent-home.txt')
    Copy-Item -Path (Join-Path $agentHome '*.log') -Destination $Destination
} else {
    "$agentHome does not exist: the agent never ran from the redirected drive." |
        Out-File -LiteralPath (Join-Path $Destination 'agent-home.txt')
}

foreach ($component in 'TerminalServices-LocalSessionManager', 'TerminalServices-RemoteConnectionManager', 'RemoteDesktopServices-RdpCoreTS') {
    Get-WinEvent -LogName "Microsoft-Windows-$component/Operational" -MaxEvents $maxEvents |
        Format-List TimeCreated, Id, LevelDisplayName, Message |
        Out-File -LiteralPath (Join-Path $Destination "$component.txt") -Width 300
}
