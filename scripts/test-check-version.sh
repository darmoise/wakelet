#!/usr/bin/env bash
# Tests for scripts/check-version.sh. Run: scripts/test-check-version.sh
set -euo pipefail

dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script=$dir/check-version.sh
fail=0

# expect CODE ARG: run the script with one argument and compare the exit code.
expect() {
	local want=$1 got=0
	shift
	bash "$script" "$@" >/dev/null 2>&1 || got=$?
	if [ "$got" -ne "$want" ]; then
		printf 'FAIL: args=%q want=%s got=%s\n' "$*" "$want" "$got"
		fail=1
	fi
}

for v in v1.2.3 v0.2.0 v1.2.3-rc.1 v10.20.30-beta-2; do
	expect 0 "$v"
done

long=v1.2.3-$(printf 'a%.0s' $(seq 1 70))
for v in 1.2.3 v1 v1.2 v01.2.3 v1.2.3- v1.2.3+build \
	'v1.2.3; rm -rf /' '' ../x 'v1.2.3 x' 'v1.2.3 ' $'v1.2.3\n' $'v1.2.3\nx' $'v1.2.3\r' "$long"; do
	expect 2 "$v"
done
expect 2
expect 2 v1.2.3 extra

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "all check-version tests passed"
