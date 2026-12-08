param([string]$IPSelDist = $env:IPSEL_DIST)
$ErrorActionPreference = 'Stop'
$project = Split-Path -Parent $PSScriptRoot
$previousCGO = $env:CGO_ENABLED
Push-Location $project
try {
    if ($IPSelDist -and -not (Test-Path (Join-Path $IPSelDist 'ipsel.dll'))) { throw 'IPSelDist must contain ipsel.dll for this architecture' }
    if (-not $IPSelDist -and -not (Test-Path 'bin/ipsel.dll')) { throw 'Pass -IPSelDist /path/to/ip-sel/dist/<windows-target>' }
    $env:CGO_ENABLED = '1'
    $output = Join-Path $project 'bin/urio.exe'
    $staged = Join-Path $project 'bin/urio-new.exe'
    go build -trimpath -o $staged ./cmd/urio
    if ($LASTEXITCODE -ne 0) { throw 'build failed' }
    if (Test-Path -LiteralPath $output) {
        # A running executable may be renamed on Windows. Never stop its owner.
        Move-Item -LiteralPath $output -Destination ($output + '.obsolete-' + (Get-Date -Format 'yyyyMMdd-HHmmss-fff'))
    }
    if ($IPSelDist) {
        $dll = Join-Path $project 'bin/ipsel.dll'
        if (Test-Path $dll) { Move-Item $dll ($dll + '.obsolete-' + (Get-Date -Format 'yyyyMMdd-HHmmss-fff')) }
        Copy-Item (Join-Path $IPSelDist 'ipsel.dll') $dll
    }
    Move-Item -LiteralPath $staged -Destination $output
    Write-Output $output
} finally {
    if ($null -eq $previousCGO) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $previousCGO }
    Pop-Location
}
