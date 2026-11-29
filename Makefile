PREFIX ?= $(HOME)/.local
APPS ?= $(HOME)/Applications
APP := build/Rota.app

.PHONY: all build menubar test vet install install-menubar uninstall clean

all: build menubar

build:
	go build -trimpath -o build/rota ./cmd/rota

test:
	go test ./...

vet:
	go vet ./...

menubar:
	cd macos && swift build -c release
	rm -rf $(APP)
	mkdir -p $(APP)/Contents/MacOS
	cp macos/.build/release/RotaBar $(APP)/Contents/MacOS/RotaBar
	cp macos/Info.plist $(APP)/Contents/Info.plist
	codesign --force --sign - $(APP) >/dev/null

# Installs the command, starts the background service and adds the menu bar app.
install: build menubar
	mkdir -p $(PREFIX)/bin
	# A new file, not an overwrite: macOS kills a signed binary changed in place.
	cp build/rota $(PREFIX)/bin/rota.new && mv -f $(PREFIX)/bin/rota.new $(PREFIX)/bin/rota
	$(PREFIX)/bin/rota service install
	$(MAKE) install-menubar

install-menubar:
	mkdir -p $(APPS)
	rm -rf $(APPS)/Rota.app
	cp -R $(APP) $(APPS)/Rota.app
	open $(APPS)/Rota.app

uninstall:
	-$(PREFIX)/bin/rota service uninstall
	-osascript -e 'tell application "Rota" to quit'
	rm -rf $(APPS)/Rota.app $(PREFIX)/bin/rota

clean:
	rm -rf build macos/.build
