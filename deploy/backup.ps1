<#
Writes a consistent copy of the database to data\backup\smashrate-YYYYMMDD.db
with "smashrate.exe backup" (SQLite VACUUM INTO, safe while the server runs;
the copy is integrity-checked before it replaces the day's earlier one) and
keeps the last 30. Every run is appended to data\backup\backup.log.

Install this script next to smashrate.exe and smashrate.toml (setup.ps1 does):
it works from its own folder, so the scheduled task needs no working
directory. It exits 1 when the backup fails, so the task shows a failure
instead of a silent success.
Schedule daily:
  schtasks /Create /TN smashrate-backup /SC DAILY /ST 04:00 /TR "powershell -NoProfile -ExecutionPolicy Bypass -File <install dir>\backup.ps1"
#>
param([string]$Dir = "data\backup", [int]$Keep = 30)
# not "Stop" globally: PowerShell 5 turns a native program's stderr into a
# terminating error under 2>&1, and the failure would never reach the log
Set-Location -LiteralPath $PSScriptRoot -ErrorAction Stop
New-Item -ItemType Directory -Force $Dir -ErrorAction Stop | Out-Null
$log = Join-Path $Dir "backup.log"
$dst = Join-Path $Dir ("smashrate-" + (Get-Date -Format "yyyyMMdd") + ".db")
$out = & .\smashrate.exe backup $dst 2>&1 | Out-String
$code = $LASTEXITCODE
Add-Content -LiteralPath $log -Value ((Get-Date -Format "yyyy-MM-dd HH:mm:ss") + " exit=$code " + $out.Trim())
if ($code -ne 0) {
    Write-Error "backup failed: $out"
    exit 1
}
Get-ChildItem $Dir -Filter "smashrate-*.db" | Sort-Object Name -Descending | Select-Object -Skip $Keep | Remove-Item -Force
Write-Host $out.Trim()
