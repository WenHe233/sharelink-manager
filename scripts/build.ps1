param([switch]$SkipInstall)
$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
Push-Location $projectRoot
try {
    & python scripts/check_release.py
    if ($LASTEXITCODE -ne 0) { throw 'Project version validation failed' }
    & python -m unittest discover -s scripts -p 'test_*.py'
    if ($LASTEXITCODE -ne 0) { throw 'Release script tests failed' }
    Push-Location (Join-Path $projectRoot 'frontend')
    try {
        if (-not $SkipInstall) {
            & npm.cmd ci --no-fund --no-audit
            if ($LASTEXITCODE -ne 0) { throw 'npm ci failed' }
        }
        & npm.cmd run build
        if ($LASTEXITCODE -ne 0) { throw 'Frontend build failed' }
    } finally { Pop-Location }
    & go test ./... -count=1
    if ($LASTEXITCODE -ne 0) { throw 'Backend tests failed' }
    & go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'Backend checks failed' }
    & python scripts/make_notices.py
    if ($LASTEXITCODE -ne 0) { throw 'License collection failed' }
    & go run github.com/wailsapp/wails/v2/cmd/wails@v2.17.1 build -s -platform windows/amd64 -webview2 embed -trimpath -o sharelink-manager.exe
    if ($LASTEXITCODE -ne 0) { throw 'Desktop build failed' }
    $productVersion = (Get-Content -Raw -LiteralPath (Join-Path $projectRoot 'wails.json') | ConvertFrom-Json).info.productVersion
    $fileInfo = (Get-Item -LiteralPath (Join-Path $projectRoot 'build\bin\sharelink-manager.exe')).VersionInfo
    if ($fileInfo.FileVersion -ne "$productVersion.0" -or $fileInfo.ProductName -ne 'sharelink-manager') { throw 'Windows product metadata mismatch' }
    $releaseDir = Join-Path $projectRoot 'release'
    New-Item -ItemType Directory -Force -Path $releaseDir | Out-Null
    Copy-Item -LiteralPath (Join-Path $projectRoot 'build\bin\sharelink-manager.exe') -Destination (Join-Path $releaseDir 'sharelink-manager.exe') -Force
    Copy-Item -LiteralPath (Join-Path $projectRoot 'docs\使用说明.txt') -Destination $releaseDir -Force
    Copy-Item -LiteralPath (Join-Path $projectRoot 'THIRD_PARTY_NOTICES.txt') -Destination $releaseDir -Force
    Copy-Item -LiteralPath (Join-Path $projectRoot 'LICENSE'),(Join-Path $projectRoot 'UPSTREAM.md') -Destination $releaseDir -Force
    $zipPath = Join-Path $releaseDir ('sharelink-manager-' + $productVersion + '-windows-x64.zip')
    Compress-Archive -LiteralPath (Join-Path $releaseDir 'sharelink-manager.exe'),(Join-Path $releaseDir '使用说明.txt'),(Join-Path $releaseDir 'THIRD_PARTY_NOTICES.txt'),(Join-Path $releaseDir 'LICENSE'),(Join-Path $releaseDir 'UPSTREAM.md') -DestinationPath $zipPath -Force
    & python scripts/package_source.py
    if ($LASTEXITCODE -ne 0) { throw 'Source packaging failed' }
    Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $releaseDir 'sharelink-manager.exe'),$zipPath,(Join-Path $releaseDir ('sharelink-manager-' + $productVersion + '-source.zip')) |
        ForEach-Object { $_.Hash.ToLowerInvariant() + '  ' + (Split-Path -Leaf $_.Path) } |
        Set-Content -LiteralPath (Join-Path $releaseDir 'SHA256SUMS.txt') -Encoding utf8
    & python scripts/check_release.py --artifacts $releaseDir --notes (Join-Path $releaseDir 'RELEASE_NOTES.md')
    if ($LASTEXITCODE -ne 0) { throw 'Release artifact verification failed' }
    Get-Item -LiteralPath (Join-Path $releaseDir 'sharelink-manager.exe'),$zipPath | Select-Object Name,Length
} finally { Pop-Location }
