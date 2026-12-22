# Builds the test with ESP-IDF 5.5 in E:\esp; "flash -p COM6" and "monitor" work too.
$env:MSYSTEM = $null
$env:IDF_TOOLS_PATH = 'E:\esp\tools'
. E:\esp\esp-idf\export.ps1 | Out-Null
Set-Location $PSScriptRoot
idf.py ($(if ($args) { $args } else { 'build' }))
