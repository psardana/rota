PREFIX ?= $(HOME)/.local
APPS ?= $(HOME)/Applications
APP := build/Rota.app
UNAME := $(shell uname -s)
DESKTOP_DIR ?= $(HOME)/.local/share/applications
AUTOSTART_DIR ?= $(HOME)/.config/autostart

# The SQLite driver is pure Go, so no C compiler is needed and every target
# below cross-builds from any machine.
export CGO_ENABLED = 0

.PHONY: all build menubar test vet install install-menubar install-linux uninstall clean cross

ifeq ($(UNAME),Darwin)
all: build menubar
else
all: build
endif

build:
	go build -trimpath -o build/rota ./cmd/rota

test:
	go test ./...

vet:
	go vet ./...

# Linux and other binaries, for testing and releases.
cross:
	GOOS=linux GOARCH=amd64 go build -trimpath -o build/linux-amd64/rota ./cmd/rota
	GOOS=linux GOARCH=arm64 go build -trimpath -o build/linux-arm64/rota ./cmd/rota
	GOOS=darwin GOARCH=arm64 go build -trimpath -o build/darwin-arm64/rota ./cmd/rota

menubar:
	cd macos && swift build -c release
	rm -rf $(APP)
	mkdir -p $(APP)/Contents/MacOS
	cp macos/.build/release/RotaBar $(APP)/Contents/MacOS/RotaBar
	cp macos/Info.plist $(APP)/Contents/Info.plist
	codesign --force --sign - $(APP) >/dev/null

ifeq ($(UNAME),Darwin)
# Installs the command, starts the background service and adds the menu bar app.
install: build menubar
	mkdir -p $(PREFIX)/bin
	# A new file, not an overwrite: macOS kills a signed binary changed in place.
	cp build/rota $(PREFIX)/bin/rota.new && mv -f $(PREFIX)/bin/rota.new $(PREFIX)/bin/rota
	$(PREFIX)/bin/rota service install
	$(MAKE) install-menubar
else
# Installs the command, starts the systemd user service, and adds a launcher
# for the dashboard and the tray icon at login.
install: build
	mkdir -p $(PREFIX)/bin
	cp build/rota $(PREFIX)/bin/rota.new && mv -f $(PREFIX)/bin/rota.new $(PREFIX)/bin/rota
	$(PREFIX)/bin/rota service install
	$(MAKE) install-linux
endif

install-menubar:
	mkdir -p $(APPS)
	rm -rf $(APPS)/Rota.app
	cp -R $(APP) $(APPS)/Rota.app
	open $(APPS)/Rota.app

install-linux:
	mkdir -p $(DESKTOP_DIR) $(AUTOSTART_DIR)
	sed 's|^Exec=rota|Exec=$(PREFIX)/bin/rota|' linux/rota.desktop > $(DESKTOP_DIR)/rota.desktop
	sed 's|^Exec=rota|Exec=$(PREFIX)/bin/rota|' linux/rota-tray.desktop > $(AUTOSTART_DIR)/rota-tray.desktop
	(nohup $(PREFIX)/bin/rota tray >/dev/null 2>&1 &)

ifeq ($(UNAME),Darwin)
uninstall:
	-$(PREFIX)/bin/rota service uninstall
	-osascript -e 'tell application "Rota" to quit'
	rm -rf $(APPS)/Rota.app $(PREFIX)/bin/rota
else
uninstall:
	-$(PREFIX)/bin/rota service uninstall
	-pkill -x -f '$(PREFIX)/bin/rota tray'
	rm -f $(DESKTOP_DIR)/rota.desktop $(AUTOSTART_DIR)/rota-tray.desktop $(PREFIX)/bin/rota
endif

clean:
	rm -rf build macos/.build
