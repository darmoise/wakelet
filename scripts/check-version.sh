#!/usr/bin/env bash
# Validate a release version string.
#
# Usage: scripts/check-version.sh VERSION
#
# Accepted: vMAJOR.MINOR.PATCH with an optional "-suffix" (for example
# v1.2.3 or v1.2.3-rc.1). No leading zeros, no "+metadata", at most 64
# characters. Prints the version and exits 0 if valid; otherwise prints
# "invalid version: ..." to stderr and exits 2.
set -euo pipefail

if [ $# -ne 1 ]; then
	echo "usage: $0 VERSION" >&2
	exit 2
fi

version=$1
re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$'

if [ -z "$version" ] || [ "${#version}" -gt 64 ] || ! [[ $version =~ $re ]]; then
	echo "invalid version: $version" >&2
	exit 2
fi

printf '%s\n' "$version"
