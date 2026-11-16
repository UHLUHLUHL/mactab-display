$ErrorActionPreference = 'Stop'
try {
$probeRoot = Join-Path $env:TEMP ('MacTab-G0-' + [guid]::NewGuid().ToString('N'))
$source = Join-Path $probeRoot 'source'
$destination = Join-Path $probeRoot 'destination'
New-Item -ItemType Directory -Path $source, $destination | Out-Null
$fixture = Join-Path $source 'input-share-g0.txt'
[System.IO.File]::WriteAllText($fixture, "Input Share G0 fixture`r`n", [System.Text.UTF8Encoding]::new($false))
$original = (Get-FileHash -Algorithm SHA256 -LiteralPath $fixture).Hash
Write-Host '1. Drag the fixture from the source Explorer window into the G0 window.'
Write-Host '2. Check Hold-to-resume, then drag it again and KEEP THE BUTTON DOWN.'
Write-Host '3. Move into the destination Explorer folder and release once.'
Write-Host '4. Close the G0 window. This checks LOCAL OLE only, not cross-OS or image continuity.'
# The diagnostic opens its own matching pair once, including when run directly.
& (Join-Path $PSScriptRoot 'MacTab-G0.exe') --native-drag-probe --probe-folder $probeRoot 2>&1 |
    Tee-Object -FilePath (Join-Path $probeRoot 'probe.log')
$copied = Join-Path $destination 'input-share-g0.txt'
$preserved = (Test-Path -LiteralPath $fixture) -and ((Get-FileHash -Algorithm SHA256 -LiteralPath $fixture).Hash -eq $original)
$validCopy = (Test-Path -LiteralPath $copied) -and ((Get-FileHash -Algorithm SHA256 -LiteralPath $copied).Hash -eq $original)
Write-Host ('Original preserved: ' + $preserved)
Write-Host ('Destination fixture copy verified: ' + $validCopy)
Write-Host ('Fixture and log folder: ' + $probeRoot)
Write-Host 'The full G0 remains unverified until actual Mac-Windows handoff and source-image continuity pass.'
} catch {
 Write-Host ('G0 launcher error: ' + $_.Exception.Message) -ForegroundColor Red
} finally {
 Read-Host 'Press Enter to close this diagnostic console'
}
