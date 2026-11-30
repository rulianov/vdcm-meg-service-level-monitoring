.PHONY: build test lint vet fmt run web generate test-integration tidy load-dataset load-engines load-http image corrplan test-integration-all test-deploy

GO ?= go
BIN := bin

build:
	$(GO) build -o $(BIN)/vdcm-monitor ./cmd/vdcm-monitor
	$(GO) build -o $(BIN)/vdcm-sim ./cmd/vdcm-sim
	$(GO) build -o $(BIN)/vdcm-capture ./cmd/vdcm-capture
	$(GO) build -o $(BIN)/corrplan ./cmd/corrplan

test:
	$(GO) test -race -count=1 ./...

test-integration:
	$(GO) test -race -count=1 -tags=integration ./test/...

vet:
	$(GO) vet ./...

fmt:
	gofmt -s -w $$(find . -name '*.go' -not -path './web/*' -not -path './reference/*')

lint: vet
	@test -z "$$(gofmt -s -l $$(find . -name '*.go' -not -path './web/*' -not -path './reference/*'))" || (echo "gofmt needed:"; gofmt -s -l $$(find . -name '*.go' -not -path './web/*' -not -path './reference/*'); exit 1)

# Every integration test, on one scratch database (VDCM_TEST_DATABASE_URL=postgres://postgres@127.0.0.1:54329/<fresh>?sslmode=disable).
# internal/store and internal/redstore roll the whole schema back: run each of them alone on a fresh database:
#   go test -race -count=1 -tags=integration ./internal/store     (and ./internal/redstore)
test-integration-all:
	@test -n "$(VDCM_TEST_DATABASE_URL)" || (echo "set VDCM_TEST_DATABASE_URL to a fresh scratch database"; exit 2)
	$(GO) test -race -count=1 -tags=integration -p 1 -timeout 40m $$($(GO) list ./... | grep -v -e 'internal/store$$' -e 'internal/redstore$$' -e node_modules)

# The deploy tooling (deploy/deploy-remote.sh, deploy/restore.sh, the backup service script, deploy/docker-compose) against fake docker/ssh/curl
# binaries: success, dump failure, low disk, retention, rollback, restore. No Docker, network or lab needed; runs shellcheck
# when it is installed. A name filter narrows it: make test-deploy T=rollback
test-deploy:
	bash deploy/test/run.sh $(T)
	bash deploy/test/compose.sh $(T)

tidy:
	$(GO) mod tidy

run: build
	./$(BIN)/vdcm-monitor --roles=api,collector,engine,notifier

# The dry run of the switch to the redundancy group model (docs/REDUNDANCY_ROLLOUT.md, step 3). Read-only: SELECTs only,
# never contacts a device. DSN is the lab database, for example through an ssh tunnel:
#   make corrplan DSN='postgres://user:pass@127.0.0.1:15432/vdcm?sslmode=disable'      (add ARGS=-json for JSON lines)
corrplan:
	@test -n "$(DSN)" || (echo "usage: make corrplan DSN=postgres://... [ARGS=-json]"; exit 2)
	$(GO) run ./cmd/corrplan -dsn "$(DSN)" $(ARGS)

# The container image for Kubernetes (deploy/kubernetes/README.md): IMAGE=registry.example.com/vdcm-monitor:1.0.0 make image
IMAGE ?= vdcm-monitor:dev
image:
	docker build -f deploy/docker/Dockerfile --build-arg VERSION=$(lastword $(subst :, ,$(IMAGE))) -t $(IMAGE) .

# Builds the UI and copies it where the Go binary embeds it from.
web:
	cd web && npm ci && npm run build
	rm -rf internal/webui/dist && mkdir -p internal/webui/dist && cp -R web/dist/. internal/webui/dist/

# Load tests (docs/LOAD_TEST.md). They need VDCM_LOAD_DATABASE_URL, a database named monitor_test_load*, and are
# behind the `load` build tag, so `make test` never runs them.
load-dataset:
	$(GO) test -tags=load -count=1 -timeout 60m -run TestBuildDataset -v ./test/load

load-engines:
	$(GO) test -tags=load -count=1 -timeout 60m -run TestEngineCycles -v ./test/load

load-http:
	$(GO) test -tags=load -count=1 -timeout 60m -run TestHTTPLoad -v ./cmd/vdcm-monitor
