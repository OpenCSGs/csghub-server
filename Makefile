.PHONY: test lint cover mock_wire mock_gen swag migrate_local

build:
	go build -o ./bin/csghub-server ./cmd/csghub-server

test:
	go test ./...

lint:
	golangci-lint run

cover:
	go test -coverprofile=cover.out ./...
	go tool cover -html=cover.out -o cover.html
	open cover.html

mock_wire:
	@echo "Running wire for component mocks..."
	@go run -mod=mod github.com/google/wire/cmd/wire opencsg.com/csghub-server/component/...
	@if [ $$? -eq 0 ]; then \
		echo "Renaming component wire_gen.go to wire_gen_test.go..."; \
		mv component/wire_gen.go component/wire_gen_test.go; \
		echo "Renaming component/callback wire_gen.go to wire_gen_test.go..."; \
		mv component/callback/wire_gen.go component/callback/wire_gen_test.go; \
	else \
		echo "Wire failed, skipping renaming."; \
	fi

# mockery below 2.53.8 crashes on go1.27 (go/packages "package without types"
# internal error), and go.mod already requires go >= 1.27, so the guard fails
# fast instead of letting the tool die mid-generation.
MOCKERY_MIN_VERSION := 2.53.8

mock_gen:
	@version=$$(mockery --version 2>/dev/null | grep -oE 'v[0-9.]+' | head -1); \
	if [ -z "$$version" ]; then \
		echo "error: mockery not found. Install with:"; \
		echo "  go install github.com/vektra/mockery/v2@v$(MOCKERY_MIN_VERSION)"; \
		exit 1; \
	elif [ "$${version#v}" \< "$(MOCKERY_MIN_VERSION)" ]; then \
		echo "error: mockery $$version is incompatible with go1.27 (go/packages failure)."; \
		echo "Upgrade with:"; \
		echo "  go install github.com/vektra/mockery/v2@v$(MOCKERY_MIN_VERSION)"; \
		exit 1; \
	fi
	mockery

# Verify the committed mocks are current: regenerate and fail on any diff.
# Meaningful once the repo-wide v2.53.8 header normalization has landed;
# until then the header rewrite alone makes it fail.
mock_check: mock_gen
	git diff --exit-code _mocks/ plugins/ || \
		(echo "mocks are stale: run 'make mock_gen' and commit the result"; exit 1)

swag:
	swag init --pd -d cmd/csghub-server/cmd/start,api/router,api/handler,builder/store/database,common/types,accounting/handler,user/handler,moderation/handler,moderation/component,component,dataviewer/handler,aigateway/handler,aigateway/types,notification/handler -g server.go

migrate_local:
	go run cmd/csghub-server/main.go migration migrate --config local.toml
	
db_migrate:
	@go run cmd/csghub-server/main.go migration migrate --config local.toml

db_rollback:
	@go run cmd/csghub-server/main.go migration rollback --config local.toml

error_doc:
	@go run cmd/csghub-server/main.go errorx doc-gen

error_scan:
	@go run cmd/csghub-server/main.go errorx scan --dir $(dir) -v

notify_gen:
	@go run cmd/csghub-server/main.go notification notify-gen -l Info