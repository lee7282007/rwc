#!/bin/bash
# Builds the Vision helper next to the bundled server binary.
set -e
cd "$(dirname "$0")"
swiftc -O main.swift faces.swift -o ../../../app/server_binaries/rwc-vision
echo "OK: rwc-vision"
