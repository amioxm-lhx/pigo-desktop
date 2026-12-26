# pigo-desktop packaging entry point.
#
# Run from the repository root:
#   make package          # package for the host platform (macOS or Windows)
#   make package-mac      # macOS .app + .dmg (native macOS only)
#   make package-win      # Windows NSIS/MSI installers (native Windows only)
#   make check            # typecheck, lint and tests
#   make artifacts        # list the installers produced by the last build
#
# macOS signing/notarization variables are passed through unchanged:
#   APPLE_SIGNING_IDENTITY, APPLE_ID, APPLE_PASSWORD, APPLE_TEAM_ID,
#   APPLE_API_KEY, APPLE_API_ISSUER, APPLE_API_KEY_PATH,
#   MAC_ARCH (must match the native host architecture), TAURI_CLI.
# Windows packaging honors TAURI_CLI.

DESKTOP_DIR := desktop
BUNDLE_DIR := $(DESKTOP_DIR)/target/release/bundle
VERSION := $(shell node -p "require('./$(DESKTOP_DIR)/package.json').version")
BOOK_DIR := book-pigo-desktop
BOOK_PDF := $(BOOK_DIR)/pigo-desktop架构与实现.pdf

ifeq ($(OS),Windows_NT)
HOST_PLATFORM := windows
else
UNAME_S := $(shell uname -s 2>/dev/null || echo unknown)
ifeq ($(UNAME_S),Darwin)
HOST_PLATFORM := macos
else ifeq ($(UNAME_S),Linux)
HOST_PLATFORM := linux
else
HOST_PLATFORM := $(UNAME_S)
endif
endif

.DEFAULT_GOAL := help
.PHONY: help version deps dev build build-js build-host build-agent \
	package package-mac package-win artifacts clean distclean \
	book book-pigo-desktop \
	typecheck lint test test-js test-host check check-release

help:
	@echo 'pigo-desktop $(VERSION) ($(HOST_PLATFORM) host)'
	@echo 'Usage: make <target>'
	@echo 'Packaging:'
	@echo '  package         Build the version package for the host platform (macOS/Windows)'
	@echo '  package-mac     Build pigo-desktop.app and .dmg on macOS'
	@echo '  package-win     Build NSIS/MSI installers on Windows'
	@echo '  artifacts       List installers under $(BUNDLE_DIR)'
	@echo '  clean           Remove previous package artifacts'
	@echo '  distclean       Remove package artifacts plus desktop build output/cargo cache'
	@echo 'Documentation:'
	@echo '  book            Build book-pigo-desktop and convert it to PDF'
	@echo '  book-pigo-desktop  Same as book'
	@echo 'Development:'
	@echo '  deps            Install pnpm workspace dependencies (frozen lockfile)'
	@echo '  build           Build host-core, Go agent sidecar and renderer packages'
	@echo '  build-host      Build Rust host-core (release)'
	@echo '  build-agent     Build Go agent sidecar'
	@echo '  build-js        Build renderer and workspace packages'
	@echo '  dev             Start the desktop app in development mode'
	@echo '  typecheck       Run workspace and desktop type checks'
	@echo '  lint            Run Biome and workspace linters'
	@echo '  test            Run workspace tests and host-core tests'
	@echo '  test-js         Run workspace package tests only'
	@echo '  test-host       Run Rust host-core tests only'
	@echo '  check           Run typecheck, lint and test'
	@echo '  check-release   Verify version surfaces and release documents'
	@echo '  version         Print the packaged app version'

version:
	@echo $(VERSION)

deps:
	cd $(DESKTOP_DIR) && pnpm install --frozen-lockfile

dev:
	cd $(DESKTOP_DIR) && pnpm dev

build:
	cd $(DESKTOP_DIR) && pnpm build:host && pnpm build:agent && pnpm build:js

build-host:
	cd $(DESKTOP_DIR) && pnpm build:host

build-agent:
	cd $(DESKTOP_DIR) && pnpm build:agent

build-js:
	cd $(DESKTOP_DIR) && pnpm build:js

package:
ifeq ($(HOST_PLATFORM),macos)
	@$(MAKE) --no-print-directory package-mac
else ifeq ($(HOST_PLATFORM),windows)
	@$(MAKE) --no-print-directory package-win
else
	@echo "error: no packaging lane for host platform '$(HOST_PLATFORM)'; use package-mac on macOS or package-win on Windows"
	@exit 1
endif

ifeq ($(HOST_PLATFORM),macos)
package-mac:
	cd $(DESKTOP_DIR) && pnpm package:mac
	@$(MAKE) --no-print-directory artifacts
else
package-mac:
	@echo "error: package-mac must run on macOS (host is $(HOST_PLATFORM))"
	@exit 1
endif

ifeq ($(HOST_PLATFORM),windows)
package-win:
	cd $(DESKTOP_DIR) && powershell.exe -NoProfile -ExecutionPolicy Bypass -File scripts/build-windows.ps1
	@$(MAKE) --no-print-directory artifacts
else
package-win:
	@echo "error: package-win must run on Windows (host is $(HOST_PLATFORM))"
	@exit 1
endif

artifacts:
	@node -e "const fs=require('fs'),path=require('path'); const root='$(BUNDLE_DIR)'; const out=[]; const walk=(d)=>{ if(!fs.existsSync(d)) return; for(const e of fs.readdirSync(d,{withFileTypes:true})){ const p=path.join(d,e.name); if(e.isDirectory()){ if(e.name.endsWith('.app')) out.push(p); else walk(p); } else if(/\.(dmg|exe|msi|zip|appimage|deb|rpm)$$/i.test(e.name)) out.push(p); }}; walk(root); if(out.length) console.log(out.join('\n')); else console.log('No package artifacts found under '+root);"

clean:
	@node -e "const fs=require('fs'); for(const p of ['$(DESKTOP_DIR)/dist','$(DESKTOP_DIR)/sidecar/build','$(BUNDLE_DIR)']) fs.rmSync(p,{recursive:true,force:true});"

distclean: clean
	cd $(DESKTOP_DIR) && pnpm clean

book: book-pigo-desktop

book-pigo-desktop:
	bash $(BOOK_DIR)/build_pdf.sh
	@test -s "$(BOOK_PDF)" || { echo "error: PDF was not produced at $(BOOK_PDF)"; exit 1; }

typecheck:
	cd $(DESKTOP_DIR) && pnpm typecheck

lint:
	cd $(DESKTOP_DIR) && pnpm lint

test:
	cd $(DESKTOP_DIR) && pnpm test

test-js:
	cd $(DESKTOP_DIR) && pnpm build:js && pnpm -r --if-present test

test-host:
	cd $(DESKTOP_DIR) && pnpm test:host

check: typecheck lint test

check-release:
	cd $(DESKTOP_DIR) && pnpm check:release-docs
