# Rebuild from the current checkout and keep project settings separate from ~/.fusion.
$ErrorActionPreference = 'Stop'
$previousPath = $env:Path
$previousCGO = $env:CGO_ENABLED
$previousDB = $env:FUSION_DB_PATH
Push-Location -LiteralPath $PSScriptRoot
try {
    $env:CGO_ENABLED = '0'
    $dockerBin = Join-Path $env:ProgramFiles 'Docker\Docker\resources\bin'
    if (!(Get-Command docker.exe -ErrorAction SilentlyContinue) -and
        (Test-Path -LiteralPath "$dockerBin\docker.exe")) {
        $env:Path = "$dockerBin;$env:Path"
    }

    $buildFlags = @()
    if (Test-Path -LiteralPath '.\internal\providers\python-win-amd64.zip') {
        $buildFlags = @('-tags', 'portable', '-trimpath', '-buildvcs=false', '-ldflags=-s -w')
    }
    go build @buildFlags -o .\bin\fusion.exe ./cmd/fusion
    if ($LASTEXITCODE) { exit $LASTEXITCODE }

    $cli = @($args)
    if (!$cli.Count) { $cli = @('--tui') }
    if ($cli -contains '--demo') {
        if (!$env:FUSION_DB_PATH) { $env:FUSION_DB_PATH = 'fusion.demo.db' }
    } elseif ($cli[0] -notin @('version', '--version', '-v', 'help', '--help', '-h') -and
              !($cli -match '^--?config(=|$)')) {
        if (!(Test-Path -LiteralPath '.\config.local.toml')) {
            Copy-Item -LiteralPath '.\config.local.example.toml' -Destination '.\config.local.toml'
        }
        $cli = @($cli[0], '--config', 'config.local.toml') + @($cli | Select-Object -Skip 1)
    }
    & .\bin\fusion.exe @cli
    exit $LASTEXITCODE
} finally {
    Pop-Location
    $env:Path = $previousPath
    $env:CGO_ENABLED = $previousCGO
    $env:FUSION_DB_PATH = $previousDB
}
