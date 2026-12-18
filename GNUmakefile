default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

generate:
	./scripts/generated-headers.sh
	./scripts/third-party-licenses.sh
	cd tools; go generate ./...
	go run ./internal/schemasnapshot/cmd/schemasnapshot -o schema/provider.json

# Generated code (files with the "Code generated ... DO NOT EDIT." header) is
# skipped, as in CI: it is overwritten on regeneration and must not be edited.
# The file list is taken first so that a gofmt failure (e.g. a syntax error)
# fails the target instead of being hidden by the pipeline.
fmt:
	@files="$$(gofmt -s -l -e .)" || exit 1; \
	printf '%s\n' "$$files" | grep . | xargs -r grep -L '^// Code generated .* DO NOT EDIT\.$$' | xargs -r gofmt -s -w -e

test:
	go test -v -cover -timeout=120s -parallel=10 ./...

testacc:
	TF_ACC=1 go test -v -cover -timeout 120m ./...

.PHONY: fmt lint test testacc build install generate
