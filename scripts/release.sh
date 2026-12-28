#!/bin/sh
# Writes in dist/ the files people download, with their checksums. The version is the
# installer's own:
#   scripts/release.sh 1.5.6
set -eu
version=$1
cd "$(dirname "$0")/.."
name=tabularia-installer
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

# Without cgo the program asks nothing of the system's libraries: it starts on an old Linux too.
build() {
	echo "$1 $2"
	CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -o "$tmp/$1-$2/" \
		-ldflags "-s -w -X github.com/JumpAsAService/Tabularia-easy-installer/cli.Build=$version" ./cmd/$name
}
build windows amd64
for arch in arm64 amd64; do build darwin $arch; build linux $arch; done

# Their names have no version: the address of the latest is always the same.
mkdir -p dist
cp "$tmp/windows-amd64/$name.exe" dist/$name-windows.exe
go run ./scripts/mac dist/$name-mac.zip "$tmp/darwin-arm64/$name" "$tmp/darwin-amd64/$name"
for arch in arm64 amd64; do
	tar -czf dist/$name-linux-$arch.tar.gz -C "$tmp/linux-$arch" --owner=0 --group=0 --mode=755 $name
done
(cd dist && sha256sum $name-windows.exe $name-mac.zip $name-linux-*.tar.gz | tee SHA256SUMS)

"$tmp/$(go env GOOS)-$(go env GOARCH)/$name" version # it starts, and knows its version
