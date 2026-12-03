BIN_DIR := bin
INSTALL_DIR ?= $(HOME)/bin

.PHONY: all build build-go build-transport build-calendar build-menubar test install clean

all: build

build: build-go build-transport build-calendar build-menubar

build-go:
	@mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/minitoo ./cmd/minitoo

build-transport:
	@mkdir -p $(BIN_DIR)
	swiftc -O -framework IOBluetooth -framework Foundation transport/MiniTooTransport.swift -o $(BIN_DIR)/minitoo-transport

build-calendar:
	@mkdir -p $(BIN_DIR)
	swiftc -O -framework EventKit -framework Foundation \
		-Xlinker -sectcreate -Xlinker __TEXT -Xlinker __info_plist -Xlinker calendar/Info.plist \
		calendar/MiniTooCalendar.swift -o $(BIN_DIR)/minitoo-calendar
	codesign --force --sign - $(BIN_DIR)/minitoo-calendar

build-menubar:
	@mkdir -p $(BIN_DIR)
	swiftc -O -framework AppKit -framework Foundation menubar/MiniTooMenuBar.swift -o $(BIN_DIR)/minitoo-menubar

test:
	go test -race ./...

install: build
	@mkdir -p $(INSTALL_DIR)
	install -m 0755 $(BIN_DIR)/minitoo $(INSTALL_DIR)/minitoo
	install -m 0755 $(BIN_DIR)/minitoo-transport $(INSTALL_DIR)/minitoo-transport
	install -m 0755 $(BIN_DIR)/minitoo-calendar $(INSTALL_DIR)/minitoo-calendar
	install -m 0755 $(BIN_DIR)/minitoo-menubar $(INSTALL_DIR)/minitoo-menubar

clean:
	rm -rf $(BIN_DIR)
