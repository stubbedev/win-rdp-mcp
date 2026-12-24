#Requires -Version 7.4
#Requires -RunAsAdministrator

param([Parameter(Mandatory)][string]$Destination)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$maxEvents = 200
$agentHome = "C:\Users\$env:WIN_RDP_E2E_USER\AppData\Local\win-rdp-mcp"
$logs = @(
    'Microsoft-Windows-TerminalServices-LocalSessionManager/Operational'
    'Microsoft-Windows-TerminalServices-RemoteConnectionManager/Operational'
    'Microsoft-Windows-RemoteDesktopServices-RdpCoreTS/Operational'
    'Microsoft-Windows-Windows Defender/Operational'
    'Microsoft-Windows-CodeIntegrity/Operational'
    'Microsoft-Windows-AppLocker/EXE and DLL'
)
$failed = [Collections.Generic.List[string]]::new()

function Save-Evidence([string]$Name, [scriptblock]$Collect) {
    $path = Join-Path $Destination $Name
    try {
        & $Collect | Out-File -LiteralPath $path -Width 4096
    } catch {
        "Collecting this failed: $_" | Out-File -LiteralPath $path -Append
        $failed.Add("${Name}: $_")
    }
}

New-Item -ItemType Directory -Force -Path $Destination | Out-Null
$userSid = [Security.Principal.NTAccount]::new($env:WIN_RDP_E2E_USER).Translate([Security.Principal.SecurityIdentifier]).Value

Save-Evidence 'sessions.txt' { qwinsta.exe }

Save-Evidence 'processes.txt' {
    Get-Process -IncludeUserName | Sort-Object SessionId, ProcessName |
        Format-Table SessionId, UserName, Id, ProcessName -AutoSize
}

Save-Evidence 'session-processes.csv' {
    $filter = "*[System[EventID=4688 or EventID=4689] and EventData[Data[@Name='SubjectUserSid']='$userSid']]"
    Get-WinEvent -LogName Security -FilterXPath $filter -Oldest | ForEach-Object {
        $record = [ordered]@{ Time = $_.TimeCreated.ToUniversalTime().ToString('o'); Event = $_.Id }
        foreach ($data in ([xml]$_.ToXml()).Event.EventData.Data) { $record[$data.Name] = $data.InnerText }
        [pscustomobject]$record
    } | Select-Object Time, Event, NewProcessId, ProcessId, NewProcessName, ProcessName, ParentProcessName, CommandLine, Status |
        ConvertTo-Csv
}

Save-Evidence 'run-dialog-history.txt' {
    $history = "Registry::HKEY_USERS\$userSid\Software\Microsoft\Windows\CurrentVersion\Explorer\RunMRU"
    if (Test-Path -LiteralPath $history) {
        Get-ItemProperty -LiteralPath $history | Format-List *
    } else {
        'The Run dialog recorded no command for this user.'
    }
}

Save-Evidence 'agent-home.txt' {
    if (Test-Path -LiteralPath $agentHome) {
        Get-ChildItem -LiteralPath $agentHome
        Copy-Item -Path (Join-Path $agentHome '*.log') -Destination $Destination
    } else {
        "$agentHome does not exist: the agent never ran from the redirected drive."
    }
}

Save-Evidence 'defender-status.txt' { Get-MpComputerStatus | Format-List * }
Save-Evidence 'defender-detections.txt' { Get-MpThreatDetection | Format-List * }

foreach ($log in $logs) {
    Save-Evidence "$($log.Replace('Microsoft-Windows-', '') -replace '[/ ]', '-').txt" {
        if ((Get-WinEvent -ListLog $log).RecordCount) {
            Get-WinEvent -LogName $log -MaxEvents $maxEvents | Format-List TimeCreated, Id, LevelDisplayName, Message
        } else {
            "$log holds no events."
        }
    }
}

if ($failed.Count) {
    throw "Some diagnostics could not be collected:`n$($failed -join "`n")"
}
