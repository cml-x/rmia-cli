# Installs rmia on Windows and sets the region it talks to.
#
#   irm https://github.com/cml-x/rmia-cli/releases/latest/download/install.ps1 | iex
#   iex "& { $(irm https://github.com/cml-x/rmia-cli/releases/latest/download/install.ps1) } -Region eu"
#
# irm | iex passes no argument to the script; wrapped in & { }, it takes -Region, -Version, -Dir.
#
# Options:
#   -Region <name>     region of the platform, https://<name>.platform.rmia.io
#                      (default https://platform.rmia.io)
#   -Version <tag>     version to install, such as v0.3.2 (default the latest)
#   -Dir <folder>      where to place rmia.exe (default %LOCALAPPDATA%\Programs\rmia), added to
#                      the PATH of the user
#
# The same as install.sh: the archive is checked against the checksums of the release before it
# is installed, then rmia config init writes ~/.rmia/config.json for the region.
param(
  [string]$Region = "",
  [string]$Version = $env:RMIA_VERSION,
  [string]$Dir = $(if ($env:RMIA_INSTALL_DIR) { $env:RMIA_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "Programs\rmia" })
)

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = "cml-x/rmia-cli"
switch ($env:PROCESSOR_ARCHITECTURE) {
  "AMD64" { $arch = "amd64" }
  "ARM64" { $arch = "arm64" }
  default { throw "rmia: no build for $($env:PROCESSOR_ARCHITECTURE)" }
}
$base = if ($Version) { "https://github.com/$repo/releases/download/$Version" } else { "https://github.com/$repo/releases/latest/download" }
$archive = "rmia_windows_$arch.zip"

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("rmia-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  try {
    Invoke-WebRequest -UseBasicParsing "$base/$archive" -OutFile (Join-Path $tmp $archive)
  } catch { throw "rmia: $base/$archive cannot be downloaded" }
  try {
    Invoke-WebRequest -UseBasicParsing "$base/checksums.txt" -OutFile (Join-Path $tmp "checksums.txt")
  } catch { throw "rmia: the checksums cannot be downloaded" }

  $want = Get-Content (Join-Path $tmp "checksums.txt") |
    ForEach-Object { $sum, $file = $_ -split "\s+", 2; if ($file -eq $archive) { $sum } } |
    Select-Object -First 1
  $got = (Get-FileHash (Join-Path $tmp $archive) -Algorithm SHA256).Hash.ToLower()
  if (-not $want -or $want -ne $got) { throw "rmia: the checksum of $archive does not match, nothing installed" }

  Expand-Archive -Force (Join-Path $tmp $archive) (Join-Path $tmp "out")
  New-Item -ItemType Directory -Force -Path $Dir | Out-Null
  $exe = Join-Path $Dir "rmia.exe"
  Copy-Item -Force (Join-Path $tmp "out\rmia.exe") $exe
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
Write-Output "rmia $(& $exe version) installed in $Dir"

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not (($userPath -split ";") -contains $Dir)) {
  [Environment]::SetEnvironmentVariable("Path", ((@($userPath, $Dir) | Where-Object { $_ }) -join ";"), "User")
}
if (-not (($env:Path -split ";") -contains $Dir)) { $env:Path = "$env:Path;$Dir" }

$init = @("config", "init")
if ($Region) { $init += @("--region", $Region) }
& $exe @init
if ($LASTEXITCODE -ne 0) { throw "rmia: config init failed" }
