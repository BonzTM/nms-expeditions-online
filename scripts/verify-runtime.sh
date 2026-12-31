#!/usr/bin/env bash
# Uses the shipped program as a player does, in containers without a network, and keeps
# the evidence. Fake servers stand in for DNS and for the game servers. The program gets
# port 443 and a real /etc/hosts, but only those of the container.
#
# Usage: scripts/verify-runtime.sh [--keep] [--only <regex>] <program> [-- <command>...]
#   <program>            the Linux archive, a folder, or one executable file
#   <command>            starts it in its folder, as a user with sudo (default: ./run.sh)
#   --only <regex>       run only the checks whose name matches
#   --keep               start the proxy and stay up for manual checks until Ctrl+C
#   EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)
#
#   scripts/verify-runtime.sh dist/nms-expeditions-online-linux.tar.gz
#   scripts/verify-runtime.sh bin/nms-expeditions-online -- sudo ./nms-expeditions-online
#
# Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.
set -uo pipefail

# Settings of the developer's shell must not reach the program or change the run.
if [ -z "${VERIFY_CLEAN_ENV:-}" ]; then
    keep=(VERIFY_CLEAN_ENV=1)
    for variable in PATH HOME TMPDIR LANG EVIDENCE_DIR DOCKER_HOST DOCKER_CONTEXT DOCKER_CONFIG XDG_RUNTIME_DIR; do
        if [ -n "${!variable:-}" ]; then keep+=("$variable=${!variable}"); fi
    done
    exec env -i "${keep[@]}" bash "${BASH_SOURCE[0]}" "$@"
fi

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
run_id="$$-$RANDOM$RANDOM"
app_image="nms-verify-app:$run_id"
folder=/home/player/nms
work=""

die() { echo "verify-runtime: $*" >&2; exit 2; }

cleanup() {
    trap '' INT TERM HUP
    docker ps --all --quiet --filter "label=nms-verify-run=$run_id" | xargs --no-run-if-empty docker rm --force >/dev/null 2>&1
    docker image rm --force "$app_image" >/dev/null 2>&1
    if [ -n "$work" ]; then rm -rf -- "$work"; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

# Bash handles a signal only between commands. A wait ends at once.
patiently() { "$@" & wait "$!"; }

# create <name> <image> <docker options...>: the container ends by itself when this script is killed.
create() {
    local name="$1" image="$2" life=900
    shift 2
    if [ "$keep_up" = yes ]; then life=28800; fi
    docker run --detach --rm --init --name "nms-verify-$run_id-$name" --hostname localhost \
        --label "nms-verify-run=$run_id" "$@" "$image" sleep "$life" >/dev/null \
        || die "cannot start the container $name"
}

inside() { docker exec "nms-verify-$run_id-$1" "${@:2}"; }

copy_program() {
    if [ -d "$program" ]; then
        cp -R "$program/." "$work/app"
    elif [[ "$program" == *.tar.gz ]]; then
        tar -xzf "$program" --strip-components=1 -C "$work/app"
    else
        install -m 755 "$program" "$work/app/"
    fi || die "cannot read $program"
    docker cp "$work/app" "nms-verify-$run_id-setup:$folder" >/dev/null || die "cannot copy the program"
    inside setup chown -R player:player "$folder" || die "cannot give the program to the player"
}

# The first start can need the internet, for example to install packages. It only opens the
# menu and leaves it. Every check runs later, without a network.
first_start() {
    # shellcheck disable=SC2016  # The shell in the container expands "$@".
    if ! patiently docker exec --interactive --user player --workdir "$folder" --env TERM=xterm \
        "nms-verify-$run_id-setup" bash -c 'printf "4\n" | timeout 120 "$@"' bash "${command[@]}" \
        >"$evidence/first-start.txt" 2>&1; then
        tail -n 5 "$evidence/first-start.txt" >&2
        die "the program did not start and end with 0; see $evidence/first-start.txt"
    fi
}

prepare_image() {
    patiently docker build --quiet --tag nms-verify-runtime "$here/runtime" >"$evidence/image.txt" 2>&1 \
        || die "cannot build the image; see $evidence/image.txt"
    create setup nms-verify-runtime
    copy_program
    first_start
    docker cp "$here/runtime" "nms-verify-$run_id-setup:/verify" >/dev/null || die "cannot copy the driver"
    docker commit "nms-verify-$run_id-setup" "$app_image" >/dev/null || die "cannot keep the prepared container"
}

# isolate <name>: Docker mounts /etc/hosts from outside. Such a file has no mode or owner of
# its own and cannot be replaced, so the container gets a normal one.
isolated_options=(--network none --cap-add SYS_ADMIN --cap-add NET_ADMIN --security-opt apparmor=unconfined)
isolate() {
    docker exec "nms-verify-$run_id-$1" sh -c '
        set -e
        umount /etc/hosts /etc/resolv.conf
        echo "127.0.0.1 localhost" >/etc/hosts
        echo "nameserver 127.0.0.1" >/etc/resolv.conf
        for address in 8.8.8.8 1.1.1.1 203.0.113.10 203.0.113.20 203.0.113.66; do
            ip address add "$address/32" dev lo
        done
    ' >&2 || die "cannot isolate the container $1"
}

# Only isolate needs the two extra capabilities. The program runs without them.
drive() {
    docker exec --workdir "$folder" "nms-verify-$run_id-$1" \
        setpriv --bounding-set=-sys_admin,-net_admin python3 -B /verify/drive.py "${@:2}"
}

# run_group <group>: writes the evidence of one group. Its exit code is 0 when the group is complete.
run_group() {
    create "$1" "$app_image" "${isolated_options[@]}"
    isolate "$1"
    drive "$1" --group "$1" --only "$only" -- "${command[@]}" || return 1
    docker cp "nms-verify-$run_id-$1:/verify/evidence" "$work/$1" >/dev/null || return 1
}

# Each group has its own container, so the groups run at the same time.
run_groups() {
    local group count expected=0 pids=() groups=()
    while read -r group count; do
        groups+=("$group")
        expected=$((expected + count))
    done < <(inside setup python3 -B /verify/drive.py --groups --only "$only")
    [ "$expected" -gt 0 ] || die "no check has a name like '$only'"
    for group in "${groups[@]}"; do
        run_group "$group" &
        pids+=("$!")
    done
    local pid incomplete=0
    for pid in "${pids[@]}"; do wait "$pid" || incomplete=1; done
    for group in "${groups[@]}"; do
        [ -f "$work/$group/results.tsv" ] || continue
        cat "$work/$group/results.tsv" >>"$evidence/results.tsv"
        rm "$work/$group/results.tsv"
        cp -R "$work/$group/." "$evidence/"
    done
    [ "$incomplete" -eq 0 ] || die "a group did not finish; see $evidence"
    [ "$(wc -l <"$evidence/results.tsv")" -eq "$expected" ] || die "$expected checks were expected; see $evidence/results.tsv"
}

stay_up() {
    local name="nms-verify-$run_id-keep"
    create keep "$app_image" "${isolated_options[@]}"
    isolate keep
    cat <<EOF
Ask the proxy:   docker exec --user player $name curl -k https://merged-nms-static.nomanssky.com/season
Open a shell:    docker exec --interactive --tty --user player --workdir $folder $name bash
Stop everything: Ctrl+C
EOF
    patiently drive keep --keep -- "${command[@]}"
}

count_of() { grep -c "^$1" "$evidence/results.tsv"; }

read_arguments() {
    keep_up=no
    only=""
    program=""
    command=(./run.sh)
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --keep) keep_up=yes ;;
            --only) only="${2:-}"; shift ;;
            --) shift; command=("$@"); break ;;
            -*) die "unknown argument: $1" ;;
            *) program="$1" ;;
        esac
        shift
    done
    [ -e "$program" ] || die "usage: scripts/verify-runtime.sh [--keep] [--only <regex>] <program> [-- <command>...]"
}

main() {
    read_arguments "$@"
    evidence="${EVIDENCE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/verify-evidence.XXXXXX")}"
    work="$(mktemp -d "${TMPDIR:-/tmp}/verify-work.XXXXXX")" || die "cannot create a temporary folder"
    mkdir "$work/app" || die "cannot create $work/app"
    mkdir -p "$evidence" || die "cannot create $evidence"
    : >"$evidence/results.tsv" || die "cannot write to $evidence"
    docker version >/dev/null 2>&1 || die "Docker is not available"

    prepare_image
    if [ "$keep_up" = yes ]; then stay_up; return; fi
    run_groups
    echo "$(wc -l <"$evidence/results.tsv") checks: $(count_of PASS) passed, $(count_of FAIL) failed, $(count_of SKIP) skipped"
    echo "evidence: $evidence"
    [ "$(count_of PASS)" -eq "$(wc -l <"$evidence/results.tsv")" ] # a skipped check proves nothing
}

main "$@"
