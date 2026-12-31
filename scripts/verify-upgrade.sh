#!/usr/bin/env bash
# Proves AC-30 on Linux: the published 1.1.3 and the Go program clean up after each other.
# Both real programs run in one container without a network, as in scripts/verify-runtime.sh.
#
# Usage: scripts/verify-upgrade.sh <archive of 1.1.3> <Go archive>
#   EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)
#
# Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
container=""

die() { echo "verify-upgrade: $*" >&2; exit 2; }

cleanup() {
    if [ -n "$container" ]; then docker rm --force "$container" >/dev/null 2>&1; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

# unpack <archive> <folder>
unpack() {
    docker cp "$1" "$container:/tmp/archive.tar.gz" >/dev/null || die "cannot copy $1"
    docker exec --user player "$container" sh -c \
        "mkdir '$2' && tar -xzf /tmp/archive.tar.gz --strip-components=1 -C '$2'" || die "cannot unpack $1"
}

# The first start of 1.1.3 installs its Python package. After that, nothing needs a network.
install_old_program() {
    printf '4\n' | timeout 120 docker exec --interactive --user player --env TERM=xterm "$container" \
        /home/player/old/run.sh >"$evidence/first-start.txt" 2>&1 \
        || die "1.1.3 did not start; see $evidence/first-start.txt"
}

# Docker mounts both files from outside. The programs get normal ones, as on a computer.
isolate() {
    docker network disconnect bridge "$container" || die "cannot remove the network"
    docker exec "$container" sh -c '
        set -e
        umount /etc/hosts /etc/resolv.conf
        echo "127.0.0.1 localhost" >/etc/hosts
        echo "nameserver 127.0.0.1" >/etc/resolv.conf
        for address in 8.8.8.8 1.1.1.1 203.0.113.10 203.0.113.20 203.0.113.66; do
            ip address add "$address/32" dev lo
        done
    ' >&2 || die "cannot isolate the container"
}

main() {
    [ "$#" -eq 2 ] && [ -f "$1" ] && [ -f "$2" ] || die "usage: scripts/verify-upgrade.sh <archive of 1.1.3> <Go archive>"
    evidence="${EVIDENCE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/verify-upgrade.XXXXXX")}"
    mkdir -p "$evidence" || die "cannot create $evidence"
    docker build --quiet --tag nms-verify-runtime "$here/runtime" >"$evidence/image.txt" 2>&1 \
        || die "cannot build the image; see $evidence/image.txt"
    container="$(docker run --detach --rm --init --hostname localhost --label nms-verify=upgrade \
        --cap-add SYS_ADMIN --cap-add NET_ADMIN --security-opt apparmor=unconfined \
        nms-verify-runtime sleep 900)" || die "cannot start the container"
    unpack "$1" /home/player/old
    unpack "$2" /home/player/new
    install_old_program
    docker cp "$here/runtime" "$container:/verify" >/dev/null || die "cannot copy the driver"
    isolate

    # Only isolate needs the two extra capabilities. The programs run without them.
    docker exec "$container" setpriv --bounding-set=-sys_admin,-net_admin python3 -B /verify/upgrade.py
    local result="$?"
    docker cp "$container:/verify/evidence/." "$evidence" >/dev/null || die "the driver did not finish"
    [ "$(wc -l <"$evidence/results.tsv")" -eq 4 ] || die "4 checks were expected; see $evidence/results.tsv"
    echo "4 checks: $(grep -c ^PASS "$evidence/results.tsv") passed"
    echo "evidence: $evidence"
    return "$result"
}

main "$@"
