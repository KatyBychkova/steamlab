$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$root = Split-Path $PSScriptRoot
Push-Location $root
try {
    $local = Join-Path $root '.local'
    $charts = Join-Path $local 'charts'
    New-Item -ItemType Directory -Force $charts | Out-Null
    $kind = Join-Path $local 'kind.exe'
    if (!(Test-Path $kind)) { $kind = (Get-Command kind).Source }
    $helm = Join-Path $local 'helm/windows-amd64/helm.exe'
    if (!(Test-Path $helm)) { $helm = (Get-Command helm).Source }
    $env:KUBECONFIG = Join-Path $local 'kubeconfig'
    $env:HELM_CACHE_HOME = Join-Path $local 'helm-cache'
    $env:HELM_CONFIG_HOME = Join-Path $local 'helm-config'
    $env:HELM_DATA_HOME = Join-Path $local 'helm-data'
    $env:KIND_EXPERIMENTAL_PROVIDER = 'docker'

    if ((& $kind get clusters) -notcontains 'streamlab') {
        & $kind create cluster --name streamlab --image kindest/node:v1.33.1 --wait 120s --kubeconfig $env:KUBECONFIG
    } elseif (!(Test-Path $env:KUBECONFIG)) {
        & $kind export kubeconfig --name streamlab --kubeconfig $env:KUBECONFIG
    }
    if ((kubectl config current-context) -ne 'kind-streamlab') {
        throw 'Expected the isolated kind-streamlab context'
    }

    curl.exe -fsSLo "$local/metrics-server.yaml" https://github.com/kubernetes-sigs/metrics-server/releases/download/v0.7.2/components.yaml
    kubectl apply -f "$local/metrics-server.yaml"
    kubectl -n kube-system patch deployment metrics-server --patch-file k8s/metrics-server-patch.json

    if (!(Test-Path "$charts/redis-20.13.4.tgz")) {
        & $helm pull oci://registry-1.docker.io/bitnamicharts/redis --version 20.13.4 --destination $charts
    }
    if (!(Test-Path "$charts/prometheus-27.20.0.tgz")) {
        & $helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update
        & $helm pull prometheus-community/prometheus --version 27.20.0 --destination $charts
    }
    if (!(Test-Path "$charts/grafana-9.2.10.tgz")) {
        & $helm repo add grafana https://grafana.github.io/helm-charts --force-update
        & $helm pull grafana/grafana --version 9.2.10 --destination $charts
    }
    $nginx = "$charts/kubernetes-ingress-4.0.1/charts/nginx-ingress"
    if (!(Test-Path "$nginx/Chart.yaml")) {
        curl.exe -fsSLo "$charts/nginx-ingress-source.tgz" https://codeload.github.com/nginx/kubernetes-ingress/tar.gz/refs/tags/v4.0.1
        tar -xzf "$charts/nginx-ingress-source.tgz" --exclude '*/crds' -C $charts kubernetes-ingress-4.0.1/charts/nginx-ingress
    }

    docker build --provenance=false --sbom=false -t streamlab:1.2.0 .
    & $kind load docker-image streamlab:1.2.0 --name streamlab

    & $helm upgrade --install redis "$charts/redis-20.13.4.tgz" -n streamlab --create-namespace -f k8s/redis-values.yaml --wait --timeout 5m
    & $helm upgrade --install nginx $nginx -n ingress --create-namespace -f k8s/nginx-values.yaml --wait --timeout 5m
    kubectl apply -f k8s/app.yaml
    kubectl -n streamlab create configmap locust-scenarios --from-file=load --dry-run=client -o yaml | kubectl apply -f -
    kubectl apply -f k8s/load-runner.yaml
    & $helm upgrade --install prometheus "$charts/prometheus-27.20.0.tgz" -n monitoring --create-namespace -f k8s/prometheus-values.yaml --wait --timeout 5m
    kubectl -n monitoring create configmap streamlab-dashboards --from-file=k8s/dashboards --dry-run=client -o yaml | kubectl apply -f -
    & $helm upgrade --install grafana "$charts/grafana-9.2.10.tgz" -n monitoring -f k8s/grafana-values.yaml --wait --timeout 5m
    kubectl -n streamlab rollout status deployment/streamlab --timeout=120s
    kubectl -n streamlab rollout status deployment/locust-runner --timeout=150s
    kubectl -n streamlab get pods,ingress,hpa
} finally {
    Pop-Location
}
