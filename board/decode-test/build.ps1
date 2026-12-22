# Builds the decoding test with ESP-IDF 5.5 in E:\esp. $env:CLIP is the H.264 recording to decode;
# it is a recording of someone's screen, so it stays outside the repository.
$env:MSYSTEM = $null
$env:IDF_TOOLS_PATH = 'E:\esp\tools'
if (-not $env:CLIP) { throw 'Set $env:CLIP to an H.264 file.' }
. E:\esp\esp-idf\export.ps1 | Out-Null
Set-Location $PSScriptRoot
if ($args) { idf.py @args } else { idf.py build }
