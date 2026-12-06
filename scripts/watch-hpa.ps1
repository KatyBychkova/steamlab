param([int]$Samples = 40, [int]$IntervalSeconds = 10, [string]$Name = '04-hpa')
$root = Split-Path $PSScriptRoot
$env:KUBECONFIG = Join-Path $root '.local/kubeconfig'
New-Item -ItemType Directory -Force (Join-Path $root 'evidence') | Out-Null
$destination = Join-Path $root "evidence/$Name.txt"
& {
    for ($i = 0; $i -lt $Samples; $i++) {
        Get-Date -Format o
        kubectl -n streamlab get hpa streamlab
        kubectl -n streamlab top pod -l app=streamlab
        if ($i + 1 -lt $Samples) { Start-Sleep -Seconds $IntervalSeconds }
    }
} | Tee-Object -FilePath $destination
