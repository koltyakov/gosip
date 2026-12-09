.PHONY: install update test-auth test-utils test-api test-api-p format lint generate coverage auth-precover

# Upgrades all dependencies to their latest minor/patch versions
update:
	go get -u ./... && go mod tidy

# Deprecated alias for `update`, kept for existing workflows
install: update

test-auth:
	mkdir -p tmp
	go test ./auth/... -v -race -count=1 -coverprofile=./tmp/auth_coverage.out

test-utils:
	mkdir -p tmp
	SPAUTH_ENVCODE=spo go test ./csom -v -race -count=1 -coverprofile=./tmp/csom_coverage.out
	SPAUTH_ENVCODE=spo go test ./cpass -v -race -count=1 -coverprofile=./tmp/cpass_coverage.out
	SPAUTH_ENVCODE=spo go test ./auth -v -race -count=1 -coverprofile=./tmp/dynauth_coverage.out

test-api:
	mkdir -p tmp
	SPAUTH_ENVCODE=spo SPAPI_HEAVY_TESTS=true go test ./api/... -v -race -count=1 -coverprofile=./tmp/api_coverage.out

test-api-p:
	mkdir -p tmp
	SPAUTH_ENVCODE=spo SPAPI_HEAVY_TESTS=true GOMAXPROCS=10 go test ./api/... -v -race -count=1 -coverprofile=./tmp/api_coverage.out

format:
	gofmt -s -w .

lint:
	golangci-lint run

generate:
	go install ./cmd/ggen/...
	go generate ./api/...
	$(MAKE) format

coverage:
	SPAUTH_ENVCODE=spo SPAPI_HEAVY_TESTS=true go test ./... -count=1 -coverprofile=coverage.out
	go tool cover -func=coverage.out
	go tool cover -html=coverage.out

auth-precover:
	bash ./test/scripts/cover-auth.sh
