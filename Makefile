BIN_DIR := bin
INSTALL_DIR ?= $(HOME)/bin

.PHONY: all build build-go build-transport test install clean

all: build

build: build-go build-transport

build-go:
	@mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/minitoo ./cmd/minitoo

build-transport:
	@mkdir -p $(BIN_DIR)
	swiftc -O -framework IOBluetooth -framework Foundation transport/MiniTooTransport.swift -o $(BIN_DIR)/minitoo-transport

test:
	go test -race ./...

install: build
	@mkdir -p $(INSTALL_DIR)
	install -m 0755 $(BIN_DIR)/minitoo $(INSTALL_DIR)/minitoo
	install -m 0755 $(BIN_DIR)/minitoo-transport $(INSTALL_DIR)/minitoo-transport

clean:
	rm -rf $(BIN_DIR)
