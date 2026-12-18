<#
Registers smashrate as a scheduled task that starts at logon of the current
user and is started again within a minute if it exits or crashes. Run from the folder that holds smashrate.exe
and smashrate.toml, in an elevated PowerShell:

    powershell -ExecutionPolicy Bypass -File deploy\install-task.ps1

Remove with:  Unregister-ScheduledTask -TaskName smashrate -Confirm:$false
#>
param(
    [string]$Exe = (Join-Path (Get-Location) "smashrate.exe"),
    [string]$WorkDir = (Get-Location).Path,
    [string]$TaskName = "smashrate"
)
if (-not (Test-Path $Exe)) { throw "smashrate.exe not found at $Exe (go build -o smashrate.exe ./cmd/smashrate)" }

$action = New-ScheduledTaskAction -Execute $Exe -Argument "serve" -WorkingDirectory $WorkDir
# The task's "restart on failure" only covers a failure to start, not a
# server that exits or crashes later (measured: killed, never came back). So
# besides logon, a time trigger fires every minute; while serve runs it is
# ignored (MultipleInstances IgnoreNew), after a crash it starts it again
# (measured: back in 36 s). A repetition on the logon trigger itself only
# starts counting at the next logon, so it is a separate trigger.
# To stop the server for maintenance, Disable-ScheduledTask first.
$trigger = @(
    (New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME),
    (New-ScheduledTaskTrigger -Once -At (Get-Date).Date -RepetitionInterval (New-TimeSpan -Minutes 1))
)
$settings = New-ScheduledTaskSettingsSet -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -StartWhenAvailable -DontStopIfGoingOnBatteries -AllowStartIfOnBatteries `
    -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskName $TaskName
Write-Host "Registered and started task '$TaskName' ($Exe serve in $WorkDir)"
