<#
.SYNOPSIS
    goreleasekit installer for Windows.

.DESCRIPTION
    Installs a binary published with the goreleasekit release contract:
    BINARY_VERSION_windows_ARCH.zip plus checksums.txt (SHA-256) on a GitHub
    release tagged vVERSION.

    Copy this file into your repository and set $DefaultRepo and
    $DefaultBinary, or pass -Repo and -Binary. Usage:

        irm https://raw.githubusercontent.com/OWNER/REPO/master/install.ps1 | iex
        & ([scriptblock]::Create((irm .../install.ps1))) -Version v1.2.3-rc.1 -AddToPath

    Parameters fall back to GORELEASEKIT_REPO, GORELEASEKIT_BINARY,
    GORELEASEKIT_VERSION, GORELEASEKIT_INSTALL_DIR and GORELEASEKIT_BASE_URL.

.PARAMETER Repo
    GitHub repository as OWNER/NAME.
.PARAMETER Binary
    Binary name, without .exe.
.PARAMETER Version
    Version to install, with or without v. Defaults to the latest stable release.
.PARAMETER InstallDir
    Installation directory. Defaults to %LOCALAPPDATA%\Programs\BINARY.
.PARAMETER AddToPath
    Add the installation directory to the user PATH.
#>
[CmdletBinding()]
param(
    [string]$Repo = $env:GORELEASEKIT_REPO,
    [string]$Binary = $env:GORELEASEKIT_BINARY,
    [string]$Version = $env:GORELEASEKIT_VERSION,
    [string]$InstallDir = $env:GORELEASEKIT_INSTALL_DIR,
    [switch]$AddToPath
)

Set-StrictMode -Version 3.0
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$DefaultRepo = ''
$DefaultBinary = ''

# Keep in sync with semver.Pattern; a Go test enforces it.
$SemverPattern = '^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$'
$MaxDownloadBytes = if ($env:GORELEASEKIT_MAX_DOWNLOAD_BYTES) { [long]$env:GORELEASEKIT_MAX_DOWNLOAD_BYTES } else { 268435456 }
$TimeoutSec = 600

function Fail([string]$Message) {
    throw "error: $Message"
}

function Resolve-Inputs {
    if (-not $script:Repo) { $script:Repo = $DefaultRepo }
    if (-not $script:Binary) { $script:Binary = $DefaultBinary }
    $script:BaseUrl = if ($env:GORELEASEKIT_BASE_URL) { $env:GORELEASEKIT_BASE_URL.TrimEnd('/') } else { 'https://github.com' }

    if ($script:Repo -cnotmatch '^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$' -or ($script:Repo -split '/') -contains '.' -or ($script:Repo -split '/') -contains '..') { Fail "invalid repository '$script:Repo': expected OWNER/NAME (set -Repo)" }
    if ($script:Binary -cnotmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$') { Fail "invalid binary name '$script:Binary' (set -Binary)" }
    if ($script:BaseUrl -cnotmatch '^https?://') { Fail 'GORELEASEKIT_BASE_URL must be an http or https URL' }
    if ($script:BaseUrl.StartsWith('https://')) {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    }
}

function Get-Arch {
    $arch = $env:PROCESSOR_ARCHITEW6432
    if (-not $arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
    switch ($arch) {
        'AMD64' { return 'amd64' }
        'ARM64' { return 'arm64' }
        default { Fail "unsupported architecture: $arch" }
    }
}

function Get-FinalUri([string]$Uri) {
    $response = Invoke-WebRequest -Uri $Uri -Method Head -UseBasicParsing -TimeoutSec $TimeoutSec
    $base = $response.BaseResponse
    if ($base.PSObject.Properties['ResponseUri']) { return $base.ResponseUri.AbsoluteUri }
    return $base.RequestMessage.RequestUri.AbsoluteUri
}

function Resolve-Tag {
    if ($script:Version) {
        if ($script:Version -cnotmatch $SemverPattern) { Fail "invalid version '$script:Version': expected MAJOR.MINOR.PATCH[-PRERELEASE]" }
        return 'v' + $script:Version.TrimStart('v')
    }
    try {
        $final = Get-FinalUri "$script:BaseUrl/$script:Repo/releases/latest"
    } catch {
        Fail "cannot resolve the latest release of ${script:Repo}: $($_.Exception.Message)"
    }
    $marker = '/releases/tag/'
    $index = $final.LastIndexOf($marker)
    if ($index -lt 0) { Fail "$script:Repo has no published release" }
    $tag = [Uri]::UnescapeDataString($final.Substring($index + $marker.Length))
    if (-not $tag.StartsWith('v') -or $tag -cnotmatch $SemverPattern) { Fail "latest release tag '$tag' is not a valid version" }
    if ($tag.Contains('-')) { Fail "latest release $tag is a prerelease; pass -Version to install it explicitly" }
    return $tag
}

function Get-Asset([string]$Uri, [string]$Path) {
    # Stream with a hard cap instead of trusting Content-Length, like the Go
    # updater. HttpWebRequest follows redirects and works on PowerShell 5.1+.
    $response = $null
    $output = $null
    try {
        $request = [System.Net.WebRequest]::Create($Uri)
        $request.Timeout = $TimeoutSec * 1000
        $request.ReadWriteTimeout = $TimeoutSec * 1000
        $response = $request.GetResponse()
        if ($response.ContentLength -gt $MaxDownloadBytes) { Fail "download exceeds $MaxDownloadBytes bytes: $Uri" }
        $stream = $response.GetResponseStream()
        $output = [System.IO.File]::Create($Path)
        $buffer = New-Object byte[] 65536
        $total = 0
        while (($read = $stream.Read($buffer, 0, $buffer.Length)) -gt 0) {
            $total += $read
            if ($total -gt $MaxDownloadBytes) { Fail "download exceeds $MaxDownloadBytes bytes: $Uri" }
            $output.Write($buffer, 0, $read)
        }
    } catch {
        if ($_.Exception.Message -like 'error: *') { throw }
        Fail "download failed: ${Uri}: $($_.Exception.Message)"
    } finally {
        if ($output) { $output.Dispose() }
        if ($response) { $response.Dispose() }
    }
}

function Test-Checksum([string]$Dir, [string]$Archive) {
    $expected = @(
        Get-Content -LiteralPath (Join-Path $Dir 'checksums.txt') | ForEach-Object {
            $fields = $_ -split '\s+', 2
            if ($fields.Count -eq 2 -and ($fields[1] -ceq $Archive -or $fields[1] -ceq "*$Archive")) { $fields[0] }
        }
    )
    if ($expected.Count -ne 1) { Fail "checksums.txt must list $Archive exactly once" }
    if ($expected[0] -notmatch '^[0-9A-Fa-f]{64}$') { Fail "malformed checksum for $Archive" }
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $Dir $Archive)).Hash
    if ($actual.ToLowerInvariant() -ne $expected[0].ToLowerInvariant()) {
        Fail "checksum mismatch for ${Archive}: want $($expected[0].ToLowerInvariant()), got $($actual.ToLowerInvariant())"
    }
}

function Expand-Binary([string]$ArchivePath, [string]$Exe, [string]$Destination) {
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [System.IO.Compression.ZipFile]::OpenRead($ArchivePath)
    try {
        $target = $null
        foreach ($entry in $zip.Entries) {
            $name = $entry.FullName
            # Same rules as the Go updater: reject absolute paths, drive
            # letters, backslashes, parent references and symlinks.
            if (-not $name -or $name.StartsWith('/') -or $name.Contains('\') -or $name -match '^[A-Za-z]:' -or
                ($name -split '/') -contains '..') {
                Fail "unsafe archive entry: $name"
            }
            $unixMode = ($entry.ExternalAttributes -shr 16) -band 0xF000
            if ($unixMode -ne 0 -and $unixMode -ne 0x8000 -and $unixMode -ne 0x4000) { Fail "unsafe archive entry: $name" }
            if ($name -ceq $Exe -or $name -ceq "./$Exe") {
                if ($target) { Fail "duplicated archive entry: $name" }
                $target = $entry
            }
        }
        if (-not $target) { Fail "archive does not contain $Exe at its root" }
        [System.IO.Compression.ZipFileExtensions]::ExtractToFile($target, $Destination, $true)
    } finally {
        $zip.Dispose()
    }
}

function Install-Binary([string]$Source, [string]$Target) {
    # A running executable cannot be overwritten but can be renamed: move it
    # aside, move the new file in, and restore the backup on failure.
    $backup = "$Target.old"
    if (Test-Path -LiteralPath $backup) { Remove-Item -LiteralPath $backup -Force }
    $hadPrevious = Test-Path -LiteralPath $Target
    if ($hadPrevious) { Move-Item -LiteralPath $Target -Destination $backup }
    try {
        Move-Item -LiteralPath $Source -Destination $Target
    } catch {
        if ($hadPrevious) { Move-Item -LiteralPath $backup -Destination $Target }
        Fail "cannot install ${Target}: $($_.Exception.Message)"
    }
    if ($hadPrevious) { Remove-Item -LiteralPath $backup -Force -ErrorAction SilentlyContinue }
}

function Test-InPath([string]$PathList, [string]$Dir) {
    $wanted = $Dir.TrimEnd('\')
    foreach ($entry in ($PathList -split ';')) {
        if ($entry.Trim('"').TrimEnd('\') -ieq $wanted) { return $true }
    }
    return $false
}

function Add-UserPath([string]$Dir) {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    try {
        $current = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        if (Test-InPath $current $Dir) { return $false }
        $updated = if ($current.TrimEnd(';')) { $current.TrimEnd(';') + ';' + $Dir } else { $Dir }
        $key.SetValue('Path', $updated, [Microsoft.Win32.RegistryValueKind]::ExpandString)
    } finally {
        $key.Dispose()
    }
    # Setting a user variable through .NET broadcasts WM_SETTINGCHANGE so new
    # terminals pick up the change.
    [Environment]::SetEnvironmentVariable('GORELEASEKIT_PATH_REFRESH', '1', 'User')
    [Environment]::SetEnvironmentVariable('GORELEASEKIT_PATH_REFRESH', $null, 'User')
    return $true
}

function Main {
    Resolve-Inputs
    $arch = Get-Arch
    $tag = Resolve-Tag
    $exe = "$script:Binary.exe"
    $archive = "$($script:Binary)_$($tag.Substring(1))_windows_$arch.zip"
    $dir = $script:InstallDir
    if (-not $dir) {
        if (-not $env:LOCALAPPDATA) { Fail 'LOCALAPPDATA is not set; pass -InstallDir' }
        $dir = Join-Path (Join-Path $env:LOCALAPPDATA 'Programs') $script:Binary
    }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("goreleasekit-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading $script:Binary $tag for windows/$arch"
        $download = "$script:BaseUrl/$script:Repo/releases/download/$tag"
        Get-Asset "$download/checksums.txt" (Join-Path $tmp 'checksums.txt')
        Get-Asset "$download/$archive" (Join-Path $tmp $archive)
        Test-Checksum $tmp $archive

        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        $target = Join-Path $dir $exe
        $staged = Join-Path $dir ".$exe.new-$PID"
        Expand-Binary (Join-Path $tmp $archive) $exe $staged
        try {
            Install-Binary $staged $target
        } finally {
            if (Test-Path -LiteralPath $staged) { Remove-Item -LiteralPath $staged -Force }
        }
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    Write-Host "Installed $script:Binary $tag to $target"
    if ($AddToPath) {
        if (Add-UserPath $dir) { Write-Host "Added $dir to your user PATH; open a new terminal to use it." }
    } elseif (-not (Test-InPath $env:Path $dir)) {
        Write-Host "$dir is not in your PATH. Re-run with -AddToPath or add it manually."
    }
}

Main
