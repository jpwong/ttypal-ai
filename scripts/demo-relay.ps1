param(
    [int]$Port = 17443,
    [switch]$Background
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $root "dist\ttypal.exe"
$certgen = Join-Path $root "dist\certgen.exe"
$dir = Join-Path $env:LOCALAPPDATA "ttypal\demo-relay"
$relayToml = Join-Path $dir "relay.toml"
$tokensToml = Join-Path $dir "tokens.toml"
$cert = Join-Path $dir "server.crt"
$key = Join-Path $dir "server.key"

New-Item -ItemType Directory -Force -Path $dir | Out-Null

if (-not (Test-Path $exe)) {
    throw "missing $exe; build it first: go build -o dist\ttypal.exe ./cmd/ttypal"
}
if (-not (Test-Path $certgen)) {
    throw "missing $certgen; build it first: go build -o dist\certgen.exe ./cmd/certgen"
}

if (-not (Test-Path $cert)) {
    Write-Host "generating development CA and server certificate..."
    & $certgen --out $dir --host 127.0.0.1 | Out-Null
}

$certPath = $cert.Replace('\', '/')
$keyPath = $key.Replace('\', '/')
$tokensPath = $tokensToml.Replace('\', '/')

@"
[listen]
host = "127.0.0.1"
port = $Port
tls_cert = "$certPath"
tls_key = "$keyPath"

[server]
public_url = "tls://127.0.0.1:$Port"

[auth]
tokens_file = "$tokensPath"

[log]
level = "info"
"@ | Set-Content -Path $relayToml -Encoding ASCII

@'
[credentials.lab-pc]
token = "dev"
[[credentials.lab-pc.publish]]
platform = "tester-01"
endpoints = ["*"]
[[credentials.lab-pc.consume]]
platform = "tester-01"
endpoints = ["*"]
mode = "rw"

[credentials.alice]
token = "alice"
[[credentials.alice.consume]]
platform = "tester-01"
endpoints = ["*"]
mode = "rw"

[credentials.bob]
token = "bob"
[[credentials.bob.consume]]
platform = "tester-01"
endpoints = ["*"]
mode = "ro"
'@ | Set-Content -Path $tokensToml -Encoding ASCII

Write-Host ""
Write-Host "relay dir : $dir"
Write-Host "endpoint  : tls://127.0.0.1:$Port"
Write-Host "endpoint  : tester-01/sv15   token: dev"
Write-Host "clients   : alice (rw), bob (ro)"
Write-Host ""
Write-Host "start the client with:"
Write-Host "  ttypal --port COM5 --baud 1500000 --raw ``"
Write-Host "    --bridge --bridge-relay tls://127.0.0.1:$Port ``"
Write-Host "    --bridge-platform tester-01 --bridge-endpoint sv15 --bridge-token dev --bridge-insecure"
Write-Host ""
Write-Host "(or start without --bridge and run: ttypal ctl -S COM5 bridge on)"

if ($Background) {
    $out = Join-Path $dir "relay.out"
    $errLog = Join-Path $dir "relay.err"
    Remove-Item $out, $errLog -ErrorAction SilentlyContinue
    $p = Start-Process -FilePath $exe `
        -ArgumentList @("relay", "--config", $relayToml) `
        -RedirectStandardOutput $out -RedirectStandardError $errLog `
        -WindowStyle Hidden -PassThru
    Set-Content -Path (Join-Path $dir "relay.pid") -Value $p.Id
    Start-Sleep -Seconds 1
    Write-Host "relay started in background: pid=$($p.Id)"
    Write-Host "logs: $errLog"
    Write-Host "stop: Stop-Process -Id $($p.Id)"
} else {
    Write-Host "starting relay in the foreground (Ctrl-C to stop)..."
    & $exe relay --config $relayToml
}
