# mcplens installer for Windows PowerShell:
#   irm https://raw.githubusercontent.com/0x-70da/mcplens/main/install.ps1 | iex
# Env: MCPLENS_VERSION=v1.0.0 (default latest), MCPLENS_INSTALL_DIR
$ErrorActionPreference = "Stop"
$Repo = "0x-70da/mcplens"
$Version = if ($env:MCPLENS_VERSION) { $env:MCPLENS_VERSION } else { "latest" }
$InstallDir = if ($env:MCPLENS_INSTALL_DIR) { $env:MCPLENS_INSTALL_DIR } else { "$env:LOCALAPPDATA\mcplens" }
$Arch = if ([Environment]::Is64BitOperatingSystem) {
  if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
} else { throw "32-bit Windows is not supported" }

if ($Version -eq "latest") {
  $Version = (Invoke-RestMethod "https://api.github.com/repos/$Repo/releases/latest").tag_name
}
$Num = $Version.TrimStart("v")
$Archive = "mcplens_${Num}_windows_${Arch}.zip"
$Base = "https://github.com/$Repo/releases/download/$Version"
$Tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $Tmp | Out-Null
try {
  Write-Host "downloading mcplens $Version (windows/$Arch)..."
  Invoke-WebRequest "$Base/$Archive" -OutFile "$Tmp\$Archive"
  Invoke-WebRequest "$Base/checksums.txt" -OutFile "$Tmp\checksums.txt"
  $Expected = (Get-Content "$Tmp\checksums.txt" | Where-Object { $_ -match " $Archive$" }) -split "\s+" | Select-Object -First 1
  $Actual = (Get-FileHash "$Tmp\$Archive" -Algorithm SHA256).Hash.ToLower()
  if ($Actual -ne $Expected.ToLower()) { throw "checksum mismatch for $Archive" }
  Expand-Archive "$Tmp\$Archive" -DestinationPath $Tmp -Force
  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  Copy-Item "$Tmp\mcplens.exe" "$InstallDir\mcplens.exe" -Force
  Write-Host "installed: $InstallDir\mcplens.exe ($(& "$InstallDir\mcplens.exe" --version))"
  if (($env:PATH -split ";") -notcontains $InstallDir) {
    Write-Host "note: add $InstallDir to your PATH"
  }
  Write-Host "next: mcplens up"
} finally {
  Remove-Item $Tmp -Recurse -Force -ErrorAction SilentlyContinue
}
