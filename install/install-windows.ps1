param(
    [switch]$Uninstall,
    [switch]$NoLaunch
)

$ErrorActionPreference = "Stop"

$InstallDir = Join-Path $env:LOCALAPPDATA "myWA"
$TargetExe = Join-Path $InstallDir "myWA.exe"
$StartMenuShortcut = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\myWA.lnk"
$DesktopShortcut = Join-Path ([Environment]::GetFolderPath("Desktop")) "myWA.lnk"
$UninstallRegKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\myWA"

function Stop-MyWA {
    $procs = Get-Process -ErrorAction SilentlyContinue | Where-Object {
        $_.ProcessName -in @("myWA", "mywa-windows-amd64") -and
        ($_.Path -eq $TargetExe -or -not $_.Path)
    }
    foreach ($p in $procs) {
        try {
            Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
        } catch {}
    }
    for ($i = 0; $i -lt 15; $i++) {
        $still = Get-Process -ErrorAction SilentlyContinue | Where-Object {
            $_.ProcessName -in @("myWA", "mywa-windows-amd64") -and $_.Path -eq $TargetExe
        }
        if (-not $still) { break }
        Start-Sleep -Milliseconds 200
    }
}

if ($Uninstall) {
    Stop-MyWA
    Remove-Item -Force -ErrorAction SilentlyContinue $StartMenuShortcut, $DesktopShortcut, $TargetExe
    Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $InstallDir "install-windows.ps1"), (Join-Path $InstallDir "Uninstall-myWA-Windows.bat")
    Remove-Item -Path $UninstallRegKey -Recurse -Force -ErrorAction SilentlyContinue
    Write-Host "Removed myWA shortcuts, Apps & Features entry, and $TargetExe."
    Write-Host "Your portable data folder in $InstallDir\data was preserved (delete $InstallDir manually if you want a full wipe)."
    exit 0
}

$ScriptDir = if ($PSScriptRoot) { $PSScriptRoot } elseif ($MyInvocation.MyCommand.Path) { Split-Path -Parent $MyInvocation.MyCommand.Path } else { (Get-Location).Path }
$CurrDir = (Get-Location).Path
$Candidates = @(
    (Join-Path $CurrDir "mywa-windows-amd64.exe"),
    (Join-Path $ScriptDir "mywa-windows-amd64.exe"),
    (Join-Path $ScriptDir "..\dist\mywa-windows-amd64.exe"),
    (Join-Path $CurrDir "myWA.exe"),
    (Join-Path $ScriptDir "myWA.exe")
)

$SourceExe = $Candidates | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
if (-not $SourceExe) {
    throw "Could not find mywa-windows-amd64.exe in current folder, next to this script, or in ..\dist\"
}

Stop-MyWA

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Copy-Item -Force -LiteralPath $SourceExe -Destination $TargetExe
Unblock-File -LiteralPath $TargetExe -ErrorAction SilentlyContinue

foreach ($helper in @("install-windows.ps1", "Uninstall-myWA-Windows.bat")) {
    $srcHelper = Join-Path $ScriptDir $helper
    if (-not (Test-Path -LiteralPath $srcHelper)) {
        $srcHelper = Join-Path $CurrDir $helper
    }
    if (Test-Path -LiteralPath $srcHelper) {
        $dstHelper = Join-Path $InstallDir $helper
        if ($srcHelper -ne $dstHelper) {
            Copy-Item -Force -LiteralPath $srcHelper -Destination $dstHelper
        }
        Unblock-File -LiteralPath $dstHelper -ErrorAction SilentlyContinue
    }
}

$Shell = New-Object -ComObject WScript.Shell
foreach ($LnkPath in @($StartMenuShortcut, $DesktopShortcut)) {
    $Shortcut = $Shell.CreateShortcut($LnkPath)
    $Shortcut.TargetPath = $TargetExe
    $Shortcut.WorkingDirectory = $InstallDir
    $Shortcut.IconLocation = "$TargetExe,0"
    $Shortcut.Description = "Personal WhatsApp Daily Greeting Sender"
    $Shortcut.Save()
}

New-Item -Path $UninstallRegKey -Force | Out-Null
Set-ItemProperty -Path $UninstallRegKey -Name "DisplayName" -Value "myWA"
Set-ItemProperty -Path $UninstallRegKey -Name "DisplayVersion" -Value "1.2.1"
Set-ItemProperty -Path $UninstallRegKey -Name "Publisher" -Value "Crysanthus Silva"
Set-ItemProperty -Path $UninstallRegKey -Name "InstallLocation" -Value $InstallDir
Set-ItemProperty -Path $UninstallRegKey -Name "DisplayIcon" -Value "$TargetExe,0"
Set-ItemProperty -Path $UninstallRegKey -Name "UninstallString" -Value "powershell.exe -NoProfile -ExecutionPolicy Bypass -File `"$InstallDir\install-windows.ps1`" -Uninstall"
Set-ItemProperty -Path $UninstallRegKey -Name "NoModify" -Value 1 -Type DWord
Set-ItemProperty -Path $UninstallRegKey -Name "NoRepair" -Value 1 -Type DWord

Write-Host "Installed myWA to $TargetExe"
Write-Host "Created Start Menu & Desktop shortcuts and Apps & Features entry."

if (-not $NoLaunch) {
    $reply = Read-Host "Launch myWA now? [Y/n]"
    if ([string]::IsNullOrWhiteSpace($reply) -or $reply.Trim().ToLowerInvariant() -notin @("n", "no")) {
        Start-Process -FilePath $TargetExe -WorkingDirectory $InstallDir
    }
}
