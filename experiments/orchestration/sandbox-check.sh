#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 || ( $# == 2 && $2 != --elps ) || $(uname -s) != Linux || $(uname -m) != x86_64 ]]; then
    echo 'usage (Linux x86_64): bash sandbox-check.sh /absolute/path/to/scratch [--elps]' >&2
    exit 64
fi
[[ $1 = /* && -d $1 ]]
work=$(mktemp -d -- "$1/elps-sandbox.XXXXXXXX")
root=$(cd -- "$(dirname -- "$0")" && pwd)
CGO_ENABLED=0 GOPROXY=off go build -o "$work/probe" "$root/testdata/sandboxprobe/main.go"

sandbox() {
    local duration=$1 mode=$2
    /usr/bin/timeout -k 1s "$duration" \
        "$work/probe" launch "$work/probe" "$mode" </dev/null
}

QIT_SANDBOX_CANARY=synthetic-not-a-credential sandbox 5s check 9< "$work/probe"

status=0
sandbox 5s memory > "$work/memory.log" 2>&1 || status=$?
cat -- "$work/memory.log"
[[ $status == 42 ]]
grep -Fxq 'over-limit allocation rejected; exiting with status 42' "$work/memory.log"

status=0
sandbox 2s timeout > "$work/timeout.log" 2>&1 || status=$?
cat -- "$work/timeout.log"
[[ $status == 124 ]]
grep -Fxq 'timeout probe started' "$work/timeout.log"
echo 'sandbox smoke checks passed (fixed probe only)'

if [[ ${2:-} == --elps ]]; then
    (cd -- "$root" && CGO_ENABLED=0 GOPROXY=off go test -c -o "$work/elps.test" .)
    /usr/bin/timeout -k 1s 10s "$work/probe" launch "$work/elps.test" elps </dev/null
fi
