VERSION ?= $(shell git describe --tags 2>/dev/null || echo 0.1)
# NeoPine's own OAuth clients (docs/oauth.md): set them in oauth.mk, not in git.
-include oauth.mk
# The names for signing the macOS programs of a release (.env.example): in .env, not in git.
-include .env
AUTH := github.com/tenox7/neopine/internal/auth
LDFLAGS := -s -w -X github.com/tenox7/neopine/internal/ui.Version=$(VERSION) \
	-X $(AUTH).GoogleClientID=$(NEOPINE_GOOGLE_ID) \
	-X $(AUTH).GoogleClientSecret=$(NEOPINE_GOOGLE_SECRET) \
	-X $(AUTH).MicrosoftClientID=$(NEOPINE_MICROSOFT_ID)
GOFLAGS := -trimpath -ldflags "$(LDFLAGS)"
PLATFORMS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64
# aix and plan9 need forks of some libraries: they build with ports.mod, not go.mod.
PORTS := plan9/386 plan9/amd64 plan9/arm aix/ppc64

.PHONY: all build test race check devmail mailtest mailtest-stop mailtest-check mailtest-try mailtest-seed dovecot dovecot-stop itest spooltest cclienttest dist ports release install clean

all: build

build:
	go build $(GOFLAGS) -o neopine ./cmd/neopine

test:
	go test ./...

race:
	go test -race ./...

check:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt: files above need gofmt -w"; exit 1; }
	go vet $$(go list ./... | grep -v /third_party/)
	go test -race ./...

# Test mail servers in Docker, one folder each in tools/mailtest (compose.yml
# and server.toml: ports, logins). Users you@ and friend@neopine.example,
# password neopine, 127.0.0.1 only. S="dovecot cyrus" picks some (folder names).
#   mailtest-check  log in, list folders, send, wait for delivery: on each server
#   mailtest-try    NeoPine with one account per server (config in .mailtest/)
#   mailtest-seed   demo mail into you@ on each server whose INBOX is empty
MAILTEST := docker compose -f tools/mailtest/compose.yml
mailtest:
	@$(MAILTEST) up -d --build --wait --quiet-pull $(S)

mailtest-stop:
	-$(MAILTEST) down -v

mailtest-check: mailtest
	go run ./tools/mailtest/check $(S)

mailtest-try: build mailtest
	-go run ./tools/mailtest/check -seed -config .mailtest/cfg $(S)
	NEOPINE_CONFIG_DIR=$(CURDIR)/.mailtest/cfg NEOPINE_CACHE_DIR=$(CURDIR)/.mailtest/cache \
		NEOPINE_DATA_DIR=$(CURDIR)/.mailtest/data ./neopine

mailtest-seed: mailtest
	go run ./tools/mailtest/check -seed $(S)

# Old names.
dovecot: mailtest
dovecot-stop: mailtest-stop

# NeoPine's IMAP store test (TestLive) and the check, on every mailtest server.
itest: mailtest
	go run ./tools/mailtest/check -live $(S)

devmail:
	go run ./tools/devmail $(ARGS)

dist:
	@mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "dist/neopine-$$os-$$arch$$ext"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build $(GOFLAGS) -o dist/neopine-$$os-$$arch$$ext ./cmd/neopine || exit 1; \
	done

# The aix and plan9 programs in dist/. 386 without SSE2, for old PCs.
ports:
	@mkdir -p dist
	@for p in $(PORTS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		echo "dist/neopine-$$os-$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch GO386=softfloat go build -modfile=ports.mod $(GOFLAGS) -o dist/neopine-$$os-$$arch ./cmd/neopine || exit 1; \
	done

# A release, made on a Mac: all changes committed and pushed, then
#   git tag vX.Y.Z && git push origin vX.Y.Z && make release
# goreleaser builds the programs for all systems (.goreleaser.yaml), signs and
# notarizes the macOS ones (tools/macsign.sh) and puts them on the GitHub release.
# The certificate and the Apple login stay in the keychain of the Mac.
release:
	@test -n "$(DEV_ID)" || { echo "DEV_ID is not set: copy .env.example to .env and fill it in"; exit 1; }
	@test -n "$(NOTARY_PROFILE)" || { echo "NOTARY_PROFILE is not set: copy .env.example to .env and fill it in"; exit 1; }
	@GITHUB_TOKEN="$$(gh auth token)" DEV_ID="$(DEV_ID)" NOTARY_PROFILE="$(NOTARY_PROFILE)" \
		NEOPINE_GOOGLE_ID="$(NEOPINE_GOOGLE_ID)" NEOPINE_GOOGLE_SECRET="$(NEOPINE_GOOGLE_SECRET)" NEOPINE_MICROSOFT_ID="$(NEOPINE_MICROSOFT_ID)" \
		goreleaser release --clean $(ARGS)

install:
	go install $(GOFLAGS) ./cmd/neopine

clean:
	rm -rf neopine dist

# TestLiveSpool: /var/mail in Debian (Docker), with mail delivered while NeoPine writes.
spooltest:
	GOOS=linux GOARCH=$$(go env GOARCH) CGO_ENABLED=0 go test -c -o tools/spooltest/mbox.test ./internal/backend/local/mbox/
	docker run --rm --platform linux/$$(go env GOARCH) -v $(CURDIR)/tools/spooltest:/t debian:stable-slim sh /t/run.sh
	rm -f tools/spooltest/mbox.test

# TestCClient: Pine's c-client (Debian uw-mailutils, Docker) and NeoPine read each other's folders.
cclienttest:
	GOOS=linux GOARCH=$$(go env GOARCH) CGO_ENABLED=0 go test -c -o tools/spooltest/local.test ./internal/backend/local/
	docker run --rm --platform linux/$$(go env GOARCH) -v $(CURDIR)/tools/spooltest:/t debian:bookworm-slim sh /t/cclient.sh
	rm -f tools/spooltest/local.test
