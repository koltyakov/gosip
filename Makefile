.PHONY: install update test test-live test-auth test-utils test-api test-api-p test-api-matrix test-mock format lint generate coverage auth-precover

# Upgrades all dependencies to their latest minor/patch versions
update:
	go get -u ./... && go mod tidy

# Deprecated alias for `update`, kept for existing workflows
install: update

# Tests run against the in-process SharePoint mock (./test/spmock) by default,
# no SharePoint environment or network access is required.
# GOSIP_TEST_ENV=live switches any target to a real environment, using private
# configs in ./config (see ./test/README.md), e.g. `GOSIP_TEST_ENV=live make test-api`.

test:
	go test ./... -race -count=1

test-live:
	GOSIP_TEST_ENV=live go test ./... -count=1 -v

test-auth:
	mkdir -p tmp
	go test ./auth/... -v -race -count=1 -coverprofile=./tmp/auth_coverage.out

test-utils:
	mkdir -p tmp
	go test ./csom -v -race -count=1 -coverprofile=./tmp/csom_coverage.out
	go test ./cpass -v -race -count=1 -coverprofile=./tmp/cpass_coverage.out
	go test ./auth -v -race -count=1 -coverprofile=./tmp/dynauth_coverage.out

test-api:
	mkdir -p tmp
	go test ./api/... -v -race -count=1 -coverprofile=./tmp/api_coverage.out

test-api-p:
	mkdir -p tmp
	GOMAXPROCS=10 go test ./api/... -v -race -count=1 -coverprofile=./tmp/api_coverage.out

# Runs API tests through every user context auth strategy against the mock
test-api-matrix:
	for strategy in spo-user spo-adfs spo-azurecreds spo-device onprem-ntlm onprem-adfs onprem-wap onprem-wap-adfs onprem-fba onprem-tmg; do \
		echo "=== $$strategy" && GOSIP_TEST_AUTH=$$strategy go test ./api/... -count=1 || exit 1; \
	done

# SharePoint mock self tests (auth flows, metadata conformance)
test-mock:
	go test ./test/... -race -count=1

format:
	gofmt -s -w .

lint:
	golangci-lint run

generate:
	go install ./cmd/ggen/...
	go generate ./api/...
	$(MAKE) format

coverage:
	go test ./... -count=1 -coverprofile=coverage.out
	go tool cover -func=coverage.out
	go tool cover -html=coverage.out

auth-precover:
	bash ./test/scripts/cover-auth.sh
