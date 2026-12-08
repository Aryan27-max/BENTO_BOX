# Cross-compile every release binary and package it the way the release
# publishes it. Requires Go; produces artefacts that require nothing at all.
#
# Usage: .\scripts\build-release.ps1 [version]
#
# dist\ ends up holding bento-darwin-<arch>.zip, bento-linux-<arch>.tar.gz,
# bento-windows-<arch>.exe and checksums.txt, exactly as
# scripts/build-release.sh produces them: see scripts/package.

param([string]$Version = 'dev')

$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')

$module  = 'github.com/Aryan27-max/bento-box'
$ldflags = "-s -w -X $module/internal/cli.Version=$Version"

if (Test-Path dist) { Remove-Item -Recurse -Force dist }
New-Item -ItemType Directory dist | Out-Null
$buildDir = Join-Path ([IO.Path]::GetTempPath()) ("bento-build-" + [guid]::NewGuid())

# CGO_ENABLED=0 is what makes the output a static binary with no libc
# dependency, which is the whole promise of the release artefacts.
$env:CGO_ENABLED = '0'

$targets = @(
    @{ os = 'windows'; arch = 'amd64' },
    @{ os = 'windows'; arch = 'arm64' },
    @{ os = 'linux';   arch = 'amd64' },
    @{ os = 'linux';   arch = 'arm64' },
    @{ os = 'darwin';  arch = 'amd64' },
    @{ os = 'darwin';  arch = 'arm64' }
)

try {
    Write-Host "Building Bento Box $Version"
    foreach ($target in $targets) {
        $name = if ($target.os -eq 'windows') { 'bento.exe' } else { 'bento' }
        $output = Join-Path $buildDir "$($target.os)-$($target.arch)/$name"
        $env:GOOS = $target.os
        $env:GOARCH = $target.arch

        Write-Host ("  building {0,-24}" -f "$($target.os)/$($target.arch)") -NoNewline
        & go build -trimpath -ldflags $ldflags -o $output ./cmd/bento
        if ($LASTEXITCODE -ne 0) { throw "build failed for $($target.os)/$($target.arch)" }

        $size = [math]::Round((Get-Item $output).Length / 1MB, 1)
        Write-Host "ok  (${size} MB)"
    }
    Remove-Item Env:GOOS, Env:GOARCH

    Write-Host ''
    Write-Host 'Packaging'
    & go run ./scripts/package $buildDir dist
    if ($LASTEXITCODE -ne 0) { throw 'packaging failed' }
    Get-ChildItem dist | Format-Table Name, Length

    Write-Host 'Checksums'
    Get-Content dist/checksums.txt
}
finally {
    Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $buildDir -ErrorAction SilentlyContinue
}
