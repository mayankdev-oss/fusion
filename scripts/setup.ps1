# Windows build, verification and installation. Optional services are not needed for demo mode.
param([switch]$InstallHelpers)
$ErrorActionPreference = 'Stop'
$previousCGO = $env:CGO_ENABLED
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    if (!(Get-Command go.exe -ErrorAction SilentlyContinue)) {
        throw 'Install Go 1.26.3 or newer and reopen PowerShell.'
    }
    if ($InstallHelpers) {
        python -m pip install 'trendspyg==2.0.0'
        if ($LASTEXITCODE) { throw 'Could not install the optional Trends helper.' }
    }

    $env:CGO_ENABLED = '0'
    go mod download
    if ($LASTEXITCODE) { throw 'Go dependency download failed.' }
    go mod verify
    if ($LASTEXITCODE) { throw 'Go dependency verification failed.' }
    go vet ./...
    if ($LASTEXITCODE) { throw 'Go vet failed.' }
    go test -count=1 ./...
    if ($LASTEXITCODE) { throw 'Go tests failed.' }
    $buildFlags = @()
    if (Test-Path -LiteralPath '.\internal\providers\python-win-amd64.zip') {
        $buildFlags = @('-tags', 'portable', '-trimpath', '-buildvcs=false', '-ldflags=-s -w')
    }
    go build @buildFlags -o .\bin\fusion.exe ./cmd/fusion
    if ($LASTEXITCODE) { throw 'Build failed. Close any running project binary and retry.' }
    go install @buildFlags ./cmd/fusion
    if ($LASTEXITCODE) { throw 'Install failed. Close any running installed fusion.exe and retry.' }
    Write-Host 'Ready. From the project root, run .\run.ps1 or .\run.ps1 --demo.'
} finally {
    Pop-Location
    $env:CGO_ENABLED = $previousCGO
}
