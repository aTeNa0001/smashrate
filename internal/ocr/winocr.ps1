# Recognises text in an image with the Windows built-in OCR (Windows.Media.Ocr).
# Needs Windows PowerShell 5.1 (powershell.exe), which exposes the WinRT projection.
# Usage: powershell -NoProfile -ExecutionPolicy Bypass -File winocr.ps1 -Path img.png -Lang ja
#    or: ... -File winocr.ps1 -Serve
# With -Serve it stays up and answers one request per stdin line,
# "<lang><TAB><path>": the text lines, then a line holding only the record
# separator (0x1E); a failure is one line "!ERR <message>" before it. Starting
# PowerShell and loading WinRT takes seconds on the office mini PC, a
# recognition a fraction of one (2026-11-26: a 6-player record took 1.5-2.5
# minutes, one powershell.exe per name read).
param([string]$Path, [string]$Lang = "ja", [switch]$Serve)
$ErrorActionPreference = "Stop"
# The caller (smashrate) reads stdout as UTF-8; the default console encoding
# is the OEM code page (Shift-JIS on Japanese Windows), which garbles kana.
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType = WindowsRuntime]
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType = WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics.Imaging, ContentType = WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Globalization, ContentType = WindowsRuntime]
$asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1' })[0]
function Await($op, $type) { $t = $asTask.MakeGenericMethod($type).Invoke($null, @($op)); $t.Wait(); $t.Result }

$engines = @{}
function Get-Engine($lang) {
    if ($engines.ContainsKey($lang)) { return $engines[$lang] }
    $engine = $null
    if ($lang) { $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage([Windows.Globalization.Language]::new($lang)) }
    if (-not $engine) { $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages() }
    if (-not $engine) { throw "no OCR engine available (install the Japanese language pack / OCR feature)" }
    $engines[$lang] = $engine
    return $engine
}

function Read-Text($path, $lang) {
    $file = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync((Resolve-Path $path).Path)) ([Windows.Storage.StorageFile])
    $stream = Await ($file.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
    try {
        $decoder = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
        $bitmap = Await ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
        try {
            $result = Await ((Get-Engine $lang).RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])
            foreach ($line in $result.Lines) { [Console]::Out.WriteLine($line.Text) }
        } finally { $bitmap.Dispose() }
    } finally { $stream.Dispose() } # the caller deletes the file next
}

if (-not $Serve) {
    if (-not $Path) { throw "-Path is required" }
    Read-Text $Path $Lang
    exit 0
}
$end = [string][char]0x1E
while ($null -ne ($req = [Console]::In.ReadLine())) {
    $parts = $req.Split([char]9, 2)
    try {
        if ($parts.Count -ne 2) { throw "bad request" }
        Read-Text $parts[1] $parts[0]
    } catch {
        [Console]::Out.WriteLine("!ERR " + ($_.Exception.Message -replace '\s+', ' '))
    }
    [Console]::Out.WriteLine($end)
    [Console]::Out.Flush()
}
