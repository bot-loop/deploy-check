# 로컬 kind에서 확인 Job 실행

저장소 루트에서 실행함. 필요한 것은 Go, Docker, kind v0.33.0, kubectl

## 만들기

- `KUBECONFIG`를 임시 파일로 지정해 개발자의 기본 kubeconfig를 바꾸지 않음

```sh
ctx=$(mktemp -d)
export KUBECONFIG="$ctx/kubeconfig"
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -o "$ctx/image/deploycheck" ./cmd/deploycheck
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -o "$ctx/image/demo" ./cmd/demo
cp -R mutate/testdata/suite "$ctx/image/expect"
docker build -t deploy-check:ci -f deploy/Dockerfile "$ctx/image"
docker build -t deploy-check-demo:ci -f deploy/kind/demo.Dockerfile "$ctx/image"
kind create cluster --config deploy/kind/cluster.yaml --wait 2m
kind load docker-image deploy-check:ci deploy-check-demo:ci --name deploy-check
kubectl apply -f deploy/rbac.yaml -f deploy/kind/demo.yaml
kubectl -n demo rollout status deployment/demo --timeout 2m
```

- 예시 기대값은 `mutate/testdata/suite`를 씀. 승인된 `expect/demo`는 아직 없음(#7)
- 도커 데몬이 레지스트리에 닿지 않으면 `crane pull --platform linux/$arch <이미지@다이제스트> hurl.tar`, `docker load -i hurl.tar`, `docker tag` 뒤 `docker build`에 `--build-arg HURL_IMAGE=<태그> --pull=false`를 줌

## 실행기 context

- 관리자 context를 쓰지 않음. Role이 모자라면 실행에서 드러남

```sh
token=$(kubectl create token deploycheck-runner -n deploy-check --duration 1h)
kubectl config set-credentials deploycheck-runner --token="$token" >/dev/null
kubectl config set-context deploycheck-runner --cluster kind-deploy-check --user deploycheck-runner
```

## 실행

```sh
go run ./cmd/deploycheck job --service demo --version v2 --image deploy-check:ci \
  --target http://demo.demo.svc:8080 --version-path /healthz --version-header X-Demo-Version \
  --bot-version 0.2.0 --trigger human --data-scope internal --context deploycheck-runner --out "$ctx/out"

DEPLOYCHECK_KIND_CONTEXT=deploycheck-runner DEPLOYCHECK_KIND_IMAGE=deploy-check:ci \
  go test -race -v -tags kind ./job/...
```

## 지우기

```sh
kind delete cluster --name deploy-check
docker image rm deploy-check:ci deploy-check-demo:ci
unset KUBECONFIG && rm -rf "$ctx"
```
