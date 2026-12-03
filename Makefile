.PHONY: build build-all test vet clean

LDFLAGS := -s -w

build:
	mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/mywa ./cmd/mywa

build-all:
	./build.sh

test:
	CGO_ENABLED=0 go test -v ./...

vet:
	CGO_ENABLED=0 go vet ./...

clean:
	rm -rf dist
