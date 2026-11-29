SIM_HOST ?= http://localhost:18080
BIN_DIR  ?= $(HOME)/.terraform.d/ucremote-dev

.PHONY: build vet test testacc sim-up sim-down update-spec generate docs install-local

build:
	go build ./...

vet:
	go vet ./...

test:
	go test ./...

# Acceptance tests run ONLY against the UC Core Simulator; they refuse any
# host whose /pub/version is not the simulator.
testacc:
	env -u UC_HOST -u UC_API_KEY TF_ACC=1 UCREMOTE_ACC_HOST=$(SIM_HOST) go test ./internal/provider/ -v -count=1 -timeout 20m

sim-up:
	docker compose -f sim/compose.yaml up -d
	@for i in $$(seq 1 60); do curl -sf $(SIM_HOST)/api/pub/version >/dev/null && exit 0; sleep 2; done; echo "simulator did not start"; exit 1

sim-down:
	docker compose -f sim/compose.yaml down -v

# Regenerate the Core-API client from api/core-api.json. oapi-codegen cannot
# format the spec's regex "format" values, so they are moved to "pattern"
# first (scripts/sanitize-spec.py; no semantic change for the client).
update-spec: ## re-vendor the UC Core-API spec (REF=<core-api sha>, default latest) and regenerate
	scripts/update-spec.sh $(REF)

generate:
	python3 scripts/sanitize-spec.py api/core-api.json > $(TMPDIR)/ucremote-core-api.json
	go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config internal/coreapi/oapi.yaml $(TMPDIR)/ucremote-core-api.json

docs:
	go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0 generate --provider-name ucremote

install-local:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/terraform-provider-ucremote .
	go build -o $(BIN_DIR)/ucremote-export ./cmd/ucremote-export
