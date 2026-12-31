# The native non-gui version is pure Go.
# It should build with just Go on Windows, Linux, and Mac.
# The windows amd64 gui version is built with mingw-w64 on the path
# requires sh (and date and rm) on path (e.g. from msys2)

BUILT:=$(shell date "+%b %-d %Y %H:%M")

GOOS = $(shell go env GOOS)
GOARCH = $(shell go env GOARCH)
LDFLAGS = -s -w -X 'main.builtDate=$(BUILT)'
GOAMD64 = v2
GOARM64 = v8.1
GO_ENV = GOAMD64=$(GOAMD64) GOARM64=$(GOARM64)
BUILD = build -v -buildvcs=true -trimpath

EXE =
ifdef PATHEXT
EXE = .exe
endif

# build compiles the native non-gui version
build :
	@go version
	$(if $(GOFLAGS),@echo '$(GOFLAGS)')
	CGO_ENABLED=0 \
	$(GO_ENV) \
	go $(BUILD) $(BUILDARGS) -o gs_$(GOOS)_$(GOARCH)$(EXE) \
	  -ldflags "$(LDFLAGS)"
ifeq ($(GOOS),darwin)
	codesign --force --sign - gs_$(GOOS)_$(GOARCH)$(EXE)
endif
	  
race :
	@go version
	CGO_ENABLED=1 \
	$(GO_ENV) \
	go $(BUILD) -race -o gs_$(GOOS)_$(GOARCH)$(EXE) \
	  -ldflags "$(LDFLAGS)"

define BUILD_BINARY
	$(eval GO_VARS := $(subst _, ,$*))
	$(eval GOOS := $(word 1,$(GO_VARS)))
	$(eval GOARCH := $(word 2,$(GO_VARS)))
	CGO_ENABLED=0 \
	GOARCH=$(GOARCH) GOOS=$(GOOS) \
	$(GO_ENV) \
	go $(BUILD) -o $@ -ldflags "$(LDFLAGS)"
endef

gs_% : FORCE
	$(call BUILD_BINARY)
ifeq ($(GOOS),darwin)
	codesign --force --sign - $@
endif

gs_%.exe : FORCE
	$(call BUILD_BINARY)

WINGUI = -X main.mode=gui -H windowsgui
	
gs_windows_amd64_gui.exe : FORCE gsuneido_windows_amd64.syso
	@go version
	go run cmd/deps/deps.go
	CGO_ENABLED=1 \
	go $(BUILD) -tags gui -ldflags "$(LDFLAGS) $(WINGUI)" -o $@

gsuneido_windows_amd64.syso : res/suneido.rc res/suneido.manifest
	windres -F pe-x86-64 -o gsuneido_windows_amd64.syso res/suneido.rc

gui: gs_windows_amd64_gui.exe

both: build gui
	
DEPLOY_BINS = gs_windows_amd64.exe gs_windows_amd64_gui.exe \
	gs_linux_arm64 gs_linux_amd64

# The certs in dbms/ are public, so deploy generates private ones
# and uses deploy-overlay.json to embed them instead.
# Setting GOFLAGS also overrides any from the environment e.g. -tags=dbg
deploy : git-status
	@mkdir -p deploy-certs
	openssl req -x509 -nodes -newkey rsa:2048 -days 3650 \
		-keyout deploy-certs/server.key -out deploy-certs/server.crt -subj "/CN=gsuneido" \
		-addext "subjectAltName = DNS:localhost,IP:127.0.0.1"
	openssl req -x509 -nodes -newkey rsa:2048 -days 3650 \
		-keyout deploy-certs/client.key -out deploy-certs/client.crt -subj "/CN=gsuneido" \
		-addext "basicConstraints=critical,CA:TRUE"
	$(MAKE) GOFLAGS="-overlay=deploy-overlay.json" $(DEPLOY_BINS)
	@if grep -a -l -F -e "$$(sed -n 5p dbms/server.crt | tr -d '\r')" \
		-e "$$(sed -n 5p dbms/client.crt | tr -d '\r')" $(DEPLOY_BINS); then \
		echo "ERROR: public certs in release binaries"; exit 1; fi
	@mkdir -p deploy
	cp gs_windows_amd64.exe deploy/gsport.exe
	cp gs_windows_amd64_gui.exe deploy/gsuneido.exe
	mv gs_linux_amd64 gs_linux_arm64 deploy
	rm -f deploy-certs/server.crt deploy-certs/server.key \
		deploy-certs/client.crt deploy-certs/client.key

# NOTE: requires test e.g. from msys
git-status :
	@test -z "$(shell git status --porcelain)"

PBT_PKGS     = ./typechecker/internal/engine/ ./typechecker/typealgebra/
PBT_ITERS   ?= 500
PBT_TIMEOUT ?= 30m

test :
	CGO_ENABLED=0 \
	go test -short -vet=off -timeout 30s ./...

pbt :
	go test $(PBT_PKGS) -run TestProp -count=1 \
	  -timeout $(PBT_TIMEOUT) -rapid.checks=$(PBT_ITERS)

# the tests without -short
longtest :
	CGO_ENABLED=0 \
	go test -vet=off -timeout 5m ./...

fulltest: build longtest pbt
	go test -run "^$$" -fuzz=FuzzRandom -fuzztime=60s ./dbms/query/
	./gs_$(GOOS)_$(GOARCH)$(EXE) etatests.ss	
	./gs_$(GOOS)_$(GOARCH)$(EXE) "QueryFuzz.Cmdline(60)"	

racetest :
	go test -race -short -count=1 ./...

sujs :
	go build -ldflags "-s -w" -o sujs_$(GOOS)_$(GOARCH)$(EXE) ./cmd/sujs
ifeq ($(GOOS),darwin)
	codesign --force --sign - sujs_$(GOOS)_$(GOARCH)$(EXE)
endif

generate :
	go generate -x ./...

clean :
	go clean -cache -testcache

release:
	./gsuneido -dump stdlib
	./gsuneido -dump suneidoc
	./gsuneido -dump imagebook
	-mkdir release
	mv stdlib.su suneidoc.su imagebook.su release
	cd release && \
	  rm suneido.db ; \
	  ../gsuneido -load stdlib && \
	  ../gsuneido -load suneidoc && \
	  ../gsuneido -load imagebook

help:
	@echo "make [target]"
	@echo "build"
	@echo "    compile a native non-gui version using public TLS certs"
	@echo "gui"
	@echo "    compile a native Windows gui version"
	@echo "both"
	@echo "    both non-gui and gui (Windows)"
	@echo "gs_<GOOS>_<GOARCH>[.exe]"
	@echo "    compile windows/linux/darwin amd64/arm64 version"
	@echo "deploy"
	@echo "    build and copy to deploy directory using new TLS certs"
	@echo "    windows_amd64.exe windows_amd64_gui gs_linux_arm64 gs_linux_amd64"
	@echo "test"
	@echo "    run tests"
	@echo "fulltest"
	@echo "    run tests including fuzzing"
	@echo "clean"
	@echo "    clean the go build caches"

.PHONY : FORCE build test longtest pbt fulltest generate clean race racetest release \
    help deploy git-status both gui sujs
