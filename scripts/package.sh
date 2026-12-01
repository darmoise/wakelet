#!/usr/bin/env bash
# Build a release archive for wakelet.
#
# Usage: scripts/package.sh VERSION GOOS GOARCH [OUTDIR]
#
# GOOS is "linux" (tar.gz) or "windows" (zip). A relative OUTDIR given by the
# caller is resolved against the caller's working directory; the default
# "dist" is resolved against the repository root.
set -euo pipefail

usage() {
	echo "usage: $0 VERSION linux|windows GOARCH [OUTDIR]" >&2
	exit 2
}

[ $# -ge 3 ] && [ $# -le 4 ] || usage

version=$1
goos=$2
goarch=$3

if ! [[ $version =~ ^[A-Za-z0-9._+-]+$ ]]; then
	echo "invalid version: $version" >&2
	exit 2
fi
case $goos in
linux | windows) ;;
*) usage ;;
esac
if ! [[ $goarch =~ ^[a-z0-9]+$ ]]; then
	echo "invalid GOARCH: $goarch" >&2
	exit 2
fi

root=$(cd "$(dirname "$0")/.." && pwd)

# Resolve the output directory before changing directory.
if [ $# -eq 4 ]; then
	outdir=$4
else
	outdir=$root/dist
fi
mkdir -p "$outdir"
outdir=$(cd "$outdir" && pwd)

cd "$root"

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

name="wakelet-${version}-${goos}-${goarch}"
exe=wakelet
[ "$goos" = windows ] && exe=wakelet.exe

mkdir "$stage/$name"
CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
	go build -trimpath -ldflags "-s -w -X main.version=${version}" \
	-o "$stage/$name/$exe" ./cmd/wakelet
cp README.md "$stage/$name/"
if [ -f LICENSE ]; then
	cp LICENSE "$stage/$name/"
fi

if [ "$goos" = linux ]; then
	archive="$name.tar.gz"
	tar -czf "$outdir/$archive" -C "$stage" "$name"
else
	archive="$name.zip"
	rm -f "$outdir/$archive"
	if command -v zip >/dev/null 2>&1; then
		(cd "$stage" && zip -qr "$outdir/$archive" "$name")
	else
		(cd "$stage" && python3 -I -m zipfile -c "$outdir/$archive" "$name")
	fi
fi

(cd "$outdir" && sha256sum "$archive" > "$archive.sha256")
echo "created $outdir/$archive"
