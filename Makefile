#Walrus CLI: сборка, установка и проверки.
#
#make build                          -> ./walrus
#make install                        -> $(BINDIR)/walrus
#make install BINDIR=/usr/local/bin  -> конкретный каталог
#make update                         -> git pull --ff-only + установка в $(LOCALBINDIR)
#make dist                           -> dist/walrus-<os>-<arch>.tar.gz
#make test

GO ?= go
BIN := walrus
WEB_BIN := walrus-web
BINDIR ?= $(shell $(GO) env GOBIN)
ifeq ($(BINDIR),)
BINDIR := $(shell $(GO) env GOPATH)/bin
endif
# Каталог установки для `make update`: там же, где обычно лежит walrus
# на этой машине. Переопределяется: make update LOCALBINDIR=/usr/local/bin
LOCALBINDIR ?= $(HOME)/.local/bin
DISTDIR ?= dist
GOOS ?= $(shell $(GO) env GOOS)
GOARCH ?= $(shell $(GO) env GOARCH)
DISTNAME := $(BIN)-$(GOOS)-$(GOARCH)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X github.com/luthorwa/walrus/internal/version.Version=$(VERSION) \
	-X github.com/luthorwa/walrus/internal/version.Commit=$(COMMIT) \
	-X github.com/luthorwa/walrus/internal/version.Date=$(BUILD_DATE)
PLATFORMS ?= darwin/amd64 darwin/arm64 linux/amd64 linux/arm64

.PHONY: build install update dist release-assets test fmt vet vulncheck clean web web-deps

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/walrus

# Веб-интерфейс. Перед первой локальной сборкой нужен xterm.js:
#   make web-deps
# В Docker вендоринг выполняется стадией Dockerfile, make web-deps не нужен.
web:
	CGO_ENABLED=0 $(GO) build -trimpath -o $(WEB_BIN) ./cmd/walrus-web

web-deps:
	sh ./scripts/web/vendor-xterm.sh

install:
	install -d "$(BINDIR)"
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o "$(BINDIR)/$(BIN)" ./cmd/walrus

# Обновление уже установленной версии: подтянуть main и переустановить.
# По умолчанию ставит в ~/.local/bin; другой каталог:
#   make update LOCALBINDIR=/usr/local/bin
update:
	git pull --ff-only
	$(MAKE) install BINDIR="$(LOCALBINDIR)"
	"$(LOCALBINDIR)/$(BIN)" list >/dev/null

dist:
	install -d "$(DISTDIR)/$(DISTNAME)/bin"
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) $(GO) build -trimpath -ldflags "$(LDFLAGS)" \
		-o "$(DISTDIR)/$(DISTNAME)/bin/$(BIN)" ./cmd/walrus
	tar -C "$(DISTDIR)" -czf "$(DISTDIR)/$(DISTNAME).tar.gz" "$(DISTNAME)"
	rm -rf "$(DISTDIR)/$(DISTNAME)"

# Сырые бинарники для GitHub Releases + checksums.txt (их скачивает walrus update).
release-assets:
	install -d "$(DISTDIR)"
	set -e; \
	files=""; \
	for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		out="$(DISTDIR)/$(BIN)-$$os-$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o "$$out" ./cmd/walrus; \
		files="$$files $(BIN)-$$os-$$arch"; \
	done; \
	cd "$(DISTDIR)"; \
	if command -v sha256sum >/dev/null 2>&1; then \
		sha256sum $$files > checksums.txt; \
	else \
		shasum -a 256 $$files > checksums.txt; \
	fi

test:
	$(GO) test ./... -count=1

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

# Проверка известных уязвимостей в зависимостях и стандартной библиотеке.
# Требует сети: скачивает базу уязвимостей и сам govulncheck. Ненулевой код
# не валит make: govulncheck возвращает 3 и тогда, когда уязвимость есть
# только в неиспользуемых путях (сейчас так с github.com/docker/docker),
# поэтому итог нужно читать в выводе.
vulncheck:
	-$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./...

clean:
	rm -f $(BIN) $(WEB_BIN)
	rm -rf $(DISTDIR)
