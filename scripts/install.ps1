# Bento Box installer for Windows. In PowerShell:
#
#   irm https://raw.githubusercontent.com/Aryan27-max/BENTO_BOX/main/scripts/install.ps1 | iex
#
# Downloads the Bento built for this machine from the latest GitHub release,
# checks it against the release's SHA-256 checksums, puts it in ~\.bento\bin
# and starts it in this window. To pass options to Bento, run the script as a
# script block:
#
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/Aryan27-max/BENTO_BOX/main/scripts/install.ps1))) --profile web --dry-run
#
# Environment:
#   BENTO_VERSION       install this release (for example 0.2.1), not the latest
#   BENTO_INSTALL_DIR   where to put bento.exe (default: ~\.bento\bin)
#   BENTO_NO_RUN=1      install only; do not start Bento
#   BENTO_DOWNLOAD_URL  download from this base URL instead (mirrors, tests)
#
# Everything runs inside a script block so that, under `irm | iex`, nothing
# leaks into your PowerShell session, and errors are thrown rather than
# calling exit, which would close your window.

& {
    $ErrorActionPreference = 'Stop'
    # The progress bar makes downloads in Windows PowerShell many times slower.
    $ProgressPreference = 'SilentlyContinue'
    $bentoArgs = $args
    $repository = 'Aryan27-max/BENTO_BOX'

    # PowerShell 7 also runs on macOS and Linux, which need install.sh.
    if ($PSVersionTable.PSEdition -eq 'Core' -and -not $IsWindows) {
        throw "This installer is for Windows. On macOS and Linux, run this in a terminal:`n  curl -fsSL https://raw.githubusercontent.com/$repository/main/scripts/install.sh | sh"
    }
    if (-not [Environment]::Is64BitOperatingSystem) {
        throw 'Bento needs 64-bit Windows.'
    }
    $arch = 'amd64'
    try {
        if ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq 'Arm64') { $arch = 'arm64' }
    } catch { }
    if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { $arch = 'arm64' }

    $version = "$env:BENTO_VERSION".TrimStart('v')
    if ($env:BENTO_DOWNLOAD_URL) {
        $base = $env:BENTO_DOWNLOAD_URL.TrimEnd('/')
    } elseif ($version) {
        $base = "https://github.com/$repository/releases/download/v$version"
    } else {
        $base = "https://github.com/$repository/releases/latest/download"
    }

    # Windows PowerShell 5.1 does not offer TLS 1.2 by default; GitHub requires it.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $file = "bento-windows-$arch.exe"
    $work = Join-Path ([IO.Path]::GetTempPath()) ("bento-install-" + [guid]::NewGuid())
    New-Item -ItemType Directory $work | Out-Null
    try {
        Write-Host "Downloading $file from $base"
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$file" -OutFile (Join-Path $work $file)
        Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile (Join-Path $work 'checksums.txt')

        $expected = $null
        foreach ($line in Get-Content (Join-Path $work 'checksums.txt')) {
            $parts = $line.Trim() -split '\s+', 2
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $file) {
                $expected = $parts[0].ToLower()
                break
            }
        }
        if (-not $expected) { throw "checksums.txt lists no checksum for $file" }
        $actual = (Get-FileHash -Algorithm SHA256 (Join-Path $work $file)).Hash.ToLower()
        if ($actual -ne $expected) { throw "Checksum mismatch for ${file}: expected $expected, got $actual" }

        $dir = if ($env:BENTO_INSTALL_DIR) { $env:BENTO_INSTALL_DIR } else { Join-Path $HOME '.bento\bin' }
        New-Item -ItemType Directory -Force $dir | Out-Null
        $exe = Join-Path $dir 'bento.exe'
        Move-Item -Force (Join-Path $work $file) $exe
    } finally {
        Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
    }

    $installed = & $exe --version
    if ($LASTEXITCODE -ne 0) { throw 'The downloaded Bento does not run on this machine.' }
    Write-Host "Installed $installed to $exe"

    if ($env:BENTO_NO_RUN -eq '1') {
        Write-Host "Start it with: & '$exe'"
        return
    }
    & $exe @bentoArgs
} @args
