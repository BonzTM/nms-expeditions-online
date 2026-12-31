#!/usr/bin/env bash
# Proves AC-31 with the Linux archive of the Go program: without a list of certificate
# authorities, the start stops before it changes anything and names the package ca-certificates.
# The control is the same image with this package. No container has a network.
#
# Usage: scripts/verify-no-bundle.sh <archive>
#   EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)
#
# Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.
# The variables in single quotes belong to the shell in the container.
# shellcheck disable=SC2016
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
base=debian:12-slim
run_id="$$-$RANDOM"
with_bundle="nms-verify-bundle:$run_id"
passed=0
failed=0

die() { echo "verify-no-bundle: $*" >&2; exit 2; }

cleanup() {
    docker ps --all --quiet --filter "label=nms-verify-run=$run_id" | xargs --no-run-if-empty docker rm --force >/dev/null 2>&1
    docker image rm --force "$with_bundle" >/dev/null 2>&1
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

# check <name> <evidence file> <command...>
check() {
    local name="$1" file="$2" result=FAIL
    shift 2
    if "$@"; then result=PASS passed=$((passed + 1)); else failed=$((failed + 1)); fi
    printf '%s\t%s\t%s\n' "$result" "$name" "$file" | tee -a "$evidence/results.tsv"
}

build_images() {
    docker build --quiet --tag nms-verify-runtime "$here/runtime" >"$evidence/image.txt" 2>&1 \
        || die "cannot build the image of the fake servers; see $evidence/image.txt"
    printf 'FROM %s\nRUN apt-get update -qq && apt-get install -y -qq --no-install-recommends ca-certificates\n' "$base" \
        | docker build --quiet --tag "$with_bundle" - >>"$evidence/image.txt" 2>&1 \
        || die "cannot build the image with the package; see $evidence/image.txt"
}

inside() { docker exec "$run_id-$1" sh -c "$2"; }

# create_computer <name> <image>: the fake servers are in a second container of the same network.
create_computer() {
    local options=(--detach --rm --init --label "nms-verify-run=$run_id")
    docker run "${options[@]}" --name "$run_id-$1" --hostname localhost --network none \
        --cap-add SYS_ADMIN --security-opt apparmor=unconfined "$2" sleep 600 >/dev/null || die "cannot start $2"
    docker run "${options[@]}" --name "$run_id-$1-servers" --network "container:$run_id-$1" --cap-add NET_ADMIN \
        nms-verify-runtime sleep 600 >/dev/null || die "cannot start the fake servers"
    docker cp "$archive" "$run_id-$1:/archive.tar.gz" >/dev/null || die "cannot copy the archive"
    docker cp "$here/runtime" "$run_id-$1-servers:/verify" >/dev/null || die "cannot copy the fake servers"
    # Docker mounts the hosts file from outside. The program gets a normal one, as on a computer.
    inside "$1" '
        set -e
        umount /etc/hosts
        printf "127.0.0.1 localhost\n192.0.2.7 printer.test\n" >/etc/hosts
        tar -xzf /archive.tar.gz -C /opt
        echo "{\"SeasonId\": 22}" >/opt/nms-expeditions-online/expedition.json
        [ "$(ls /sys/class/net)" = lo ]
    ' || die "cannot prepare $2"
    inside "$1-servers" 'for a in 8.8.8.8 1.1.1.1 203.0.113.10 203.0.113.66; do ip address add "$a/32" dev lo; done' \
        || die "cannot add the addresses"
    docker exec --detach "$run_id-$1-servers" sh -c 'python3 -B /verify/fake_servers.py >/tmp/servers.txt 2>&1'
    inside "$1-servers" 'for i in $(seq 100); do grep -q ready /tmp/servers.txt && exit 0; sleep 0.1; done; exit 1' \
        || die "the fake servers did not start"
}

# use <name> <evidence name> <keys>: the player types the keys. The exit code is the last line.
use() {
    printf '%b' "$3" | timeout 60 docker exec --interactive "$run_id-$1" /opt/nms-expeditions-online/run.sh \
        >"$evidence/$1-$2.txt" 2>&1
    printf '\nexit code: %s\n' "$?" >>"$evidence/$1-$2.txt"
}

# The keys are: 2 (run), Enter to stop or to return, one more Enter, 4 (exit).
# Every file that changed after the marker is in the list. The control is a file of this function.
run_proxy() {
    use "$1" install '1\ny\n\n4\n'
    inside "$1" 'grep -c nomanssky.com /etc/hosts' >"$evidence/$1-redirects.txt"
    inside "$1" 'touch /marker; sleep 0.1; touch /control'
    use "$1" run '2\n\n\n4\n'
    inside "$1" 'find / -xdev -newer /marker ! -type d' >"$evidence/$1-changed.txt"
}

has() { grep -qE -- "$2" "$evidence/$1.txt"; }
is_installed() { [ "$(cat "$evidence/$1-redirects.txt")" = 4 ]; }
names_the_package() { is_installed "$1" && has "$1-run" 'Install the package ca-certificates' && ! has "$1-run" 'Proxy is running!'; }
changed_nothing() { [ "$(cat "$evidence/$1-changed.txt")" = /control ]; }
starts() { is_installed "$1" && has "$1-run" 'Proxy is running!' && ! has "$1-run" 'ca-certificates'; }
has_bundle() { inside "$1" 'test -s /etc/ssl/certs/ca-certificates.crt'; }

main() {
    [ "$#" -eq 1 ] && [ -f "$1" ] || die "usage: scripts/verify-no-bundle.sh <archive>"
    archive="$1"
    evidence="${EVIDENCE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/verify-no-bundle.XXXXXX")}"
    mkdir -p "$evidence" || die "cannot create $evidence"
    : >"$evidence/results.tsv" || die "cannot write to $evidence"
    build_images
    create_computer without "$base"
    create_computer with "$with_bundle"
    if has_bundle without || ! has_bundle with; then die "the images do not differ in the bundle"; fi
    run_proxy without
    run_proxy with
    check "AC-31 without a CA bundle the start names the package" without-run.txt names_the_package without
    check "AC-31 the failed start changed no file" without-changed.txt changed_nothing without
    check "AC-31 with the package the proxy runs" with-run.txt starts with
    echo "$((passed + failed)) checks, $passed passed, $failed failed"
    echo "evidence: $evidence"
    [ "$failed" -eq 0 ]
}

main "$@"
