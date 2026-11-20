BINARY      ?= turanga
WIN_BINARY   ?= turanga.exe
# Версия по умолчанию задаётся в main.go. При необходимости её можно
# переопределить при сборке: make build VERSION=v0.4
VERSION      ?=

# Для кросс-компиляции Windows (CGO нужен для sqlite3):
# make windows CC=x86_64-w64-mingw32-gcc
WIN_CC       ?= x86_64-w64-mingw32-gcc
WIN_GOOS     ?= windows
WIN_GOARCH   ?= amd64

GOFLAGS      := -trimpath
LDFLAGS      := -s -w
ifneq ($(strip $(VERSION)),)
LDFLAGS      += -X main.version=$(VERSION)
endif

STATICCHECK ?= go run honnef.co/go/tools/cmd/staticcheck@latest

.PHONY: all build windows nibbler migrate test race vet fmt check staticcheck clean

all: build

build:
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) .

windows:
	GOOS=$(WIN_GOOS) GOARCH=$(WIN_GOARCH) CGO_ENABLED=1 CC=$(WIN_CC) \
		go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(WIN_BINARY) .

nibbler:
	go build $(GOFLAGS) -o nibbler ./apps/nibbler

migrate:
	go build $(GOFLAGS) -o migrate ./apps/migrate

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

staticcheck:
	$(STATICCHECK) ./...

check:
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then echo "Неотформатированные файлы:"; echo "$$files"; echo "Выполните 'make fmt'"; exit 1; fi
	go vet ./...
	$(STATICCHECK) ./...
	go test ./...

clean:
	rm -f $(BINARY) $(WIN_BINARY) nibbler migrate
