# tokshare 一行安装脚本（Windows PowerShell）
# 用法示例：
#   irm https://your-server.example/download/install.ps1 | iex
#   & ([scriptblock]::Create((irm https://your-server.example/download/install.ps1))) -Server https://your-server.example -Key XXXX-XXXX-XXXX
#   & ([scriptblock]::Create((irm https://your-server.example/download/install.ps1))) -Server https://your-server.example -Pool XXXX-XXXX-XXXX -Name 昵称

[CmdletBinding()]
param(
    [string]$Server = $env:TOKSHARE_SERVER,
    [string]$Key = "",
    [string]$Pool = "",
    [string]$Name = "",
    [string]$Channel = "stable",
    [string]$Policy = "",
    [switch]$NonInteractive
)

$ErrorActionPreference = "Stop"

if ([string]::IsNullOrWhiteSpace($Server)) {
    throw "请通过 -Server <URL> 或环境变量 TOKSHARE_SERVER 指定 tokshare 服务器地址"
}
$Server = $Server.TrimEnd("/")

$archRaw = $env:PROCESSOR_ARCHITECTURE
switch -Wildcard ($archRaw.ToLowerInvariant()) {
    "amd64" { $arch = "amd64" }
    "arm64" { $arch = "arm64" }
    default { throw "不支持的架构: $archRaw" }
}

$homeDir = if ($env:TOKSHARE_HOME) { $env:TOKSHARE_HOME } else { Join-Path $HOME ".tokshare" }
$binDir = Join-Path $homeDir "bin"
$tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tokshare-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null

try {
    $manifestUrl = "$Server/download/manifest-$Channel.json"
    Write-Host "正在获取发布清单: $manifestUrl"
    $envJson = Invoke-RestMethod -Uri $manifestUrl -UseBasicParsing
    if (-not $envJson.payload) {
        throw "清单格式无效"
    }
    $payloadBytes = [System.Convert]::FromBase64String($envJson.payload)
    $payloadText = [System.Text.Encoding]::UTF8.GetString($payloadBytes)
    $manifest = $payloadText | ConvertFrom-Json

    $artifact = $manifest.artifacts | Where-Object { $_.os -eq "windows" -and $_.arch -eq $arch } | Select-Object -First 1
    if (-not $artifact) {
        throw "清单中未找到匹配 windows/$arch 的安装包"
    }

    $archivePath = Join-Path $tmpDir $artifact.file
    Write-Host "正在下载安装包: $($artifact.file)"
    Invoke-WebRequest -Uri "$Server/download/$($artifact.file)" -OutFile $archivePath -UseBasicParsing

    $gotHash = (Get-FileHash -Path $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($gotHash -ne $artifact.sha256.ToLowerInvariant()) {
        throw "安装包 SHA-256 校验失败（预期 $($artifact.sha256)，实际 $gotHash）"
    }

    $extractDir = Join-Path $tmpDir "extract"
    Expand-Archive -Path $archivePath -DestinationPath $extractDir -Force

    New-Item -ItemType Directory -Path $binDir -Force | Out-Null
    foreach ($bin in @("tokshare.exe", "tokshare-launcher.exe")) {
        $src = Join-Path $extractDir $bin
        if (Test-Path $src) {
            $dst = Join-Path $binDir $bin
            if (Test-Path $dst) {
                $prev = "$dst.prev"
                if (Test-Path $prev) { Remove-Item $prev -Force -ErrorAction SilentlyContinue }
                Move-Item -Path $dst -Destination $prev -Force
            }
            Move-Item -Path $src -Destination $dst -Force
        }
    }

    $tokExe = Join-Path $binDir "tokshare.exe"
    if (-not (Test-Path $tokExe)) {
        throw "安装包中缺少 tokshare.exe"
    }

    $installArgs = @("install", "--server", $Server)
    if ($Key) { $installArgs += @("--key", $Key) }
    if ($Pool) { $installArgs += @("--pool", $Pool) }
    if ($Name) { $installArgs += @("--name", $Name) }
    if ($Channel) { $installArgs += @("--channel", $Channel) }
    if ($Policy) { $installArgs += @("--policy", $Policy) }
    if ($NonInteractive) { $installArgs += "--non-interactive" }

    & $tokExe @installArgs
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
} finally {
    if (Test-Path $tmpDir) {
        Remove-Item -Path $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
