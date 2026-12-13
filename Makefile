BINARY := desktop-audio-mic
PKG := ./cmd/desktop-audio-mic
LDFLAGS := -s -w

.PHONY: build build-linux build-linux-arm64 build-windows test vet clean

build: build-linux build-windows

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(BINARY)-linux-amd64 $(PKG)

build-linux-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(BINARY)-linux-arm64 $(PKG)

build-windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/$(BINARY)-windows-amd64.exe $(PKG)

test:
	go test -race -v ./...

vet:
	go vet ./...
	GOOS=windows GOARCH=amd64 go vet ./...

clean:
	rm -rf dist
