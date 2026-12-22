# Builds the test with ESP-IDF 5.5 in E:\esp; idf.py's arguments work too, such as: flash -p COM4.
$env:MSYSTEM = $null
$env:IDF_TOOLS_PATH = 'E:\esp\tools'
. E:\esp\esp-idf\export.ps1 | Out-Null
Set-Location $PSScriptRoot
if ($args) { idf.py @args } else { idf.py build }
