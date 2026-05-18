$ErrorActionPreference = 'Stop'

$root = Resolve-Path (Join-Path $PSScriptRoot '..\..')
$agentDir = Join-Path $root 'client\agent'
$guiDir = Join-Path $root 'client\gui'
$embeddedDir = Join-Path $guiDir 'embedded'

$env:GOPROXY = 'https://goproxy.cn,direct'
$env:PATH = "$env:USERPROFILE\go\bin;$env:PATH"

Write-Host '==> test agent'
Push-Location $agentDir
go test ./...

Write-Host '==> build compact agent'
go build -trimpath -ldflags "-s -w" -o agent.exe .
Pop-Location

New-Item -ItemType Directory -Force -Path $embeddedDir | Out-Null
$gzipPath = Join-Path $embeddedDir 'agent.exe.gz'
if (Test-Path $gzipPath) {
  Remove-Item -LiteralPath $gzipPath -Force
}

Write-Host '==> gzip embedded agent'
$source = [System.IO.File]::OpenRead((Join-Path $agentDir 'agent.exe'))
$target = [System.IO.File]::Create($gzipPath)
try {
  $gzip = [System.IO.Compression.GzipStream]::new($target, [System.IO.Compression.CompressionLevel]::Optimal)
  try {
    $source.CopyTo($gzip)
  } finally {
    $gzip.Dispose()
  }
} finally {
  $source.Dispose()
  $target.Dispose()
}

Write-Host '==> test gui'
Push-Location $guiDir
go test ./...

Write-Host '==> wails compact build'
wails build -trimpath -ldflags "-s -w" -o EdgeRDP.exe
Pop-Location

Write-Host 'Done: client\gui\build\bin\EdgeRDP.exe'
