param(
    [Parameter(Mandatory)][string]$Name,
    [ValidateSet('ingest','bypass','cache')][string]$Mode = 'ingest',
    [int]$Rate = 500,
    [int]$Users = 50,
    [string]$Duration = '5m',
    [string]$Stream = 'load',
    [string]$Target = 'http://nginx-nginx-ingress-controller.ingress.svc'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot
$env:KUBECONFIG = Join-Path $root '.local/kubeconfig'
$results = Join-Path $root 'evidence'
New-Item -ItemType Directory -Force $results | Out-Null
$prefix = "/tmp/$Name"
"$(Get-Date -Format o) mode=$Mode target_rps=$Rate users=$Users duration=$Duration target=$Target stream=$Stream" |
    Tee-Object -FilePath (Join-Path $results "$Name.txt")
kubectl -n streamlab exec deployment/locust-runner -- env "TARGET_RPS=$Rate" "LOAD_USERS=$Users" "LOAD_MODE=$Mode" "LOAD_STREAM=$Stream" locust -f /scenarios/locustfile.py --headless -H $Target -u $Users -r $Users -t $Duration --only-summary --exit-code-on-error 0 --csv $prefix 2>&1 |
    Tee-Object -FilePath (Join-Path $results "$Name.txt") -Append
if ($LASTEXITCODE) { throw "Locust failed with exit code $LASTEXITCODE" }
foreach ($suffix in 'stats','stats_history','failures') {
    kubectl -n streamlab exec deployment/locust-runner -- cat "${prefix}_$suffix.csv" |
        Set-Content -Encoding utf8 -LiteralPath (Join-Path $results "${Name}_$suffix.csv")
    if ($LASTEXITCODE) { throw "Unable to retrieve $suffix" }
}
