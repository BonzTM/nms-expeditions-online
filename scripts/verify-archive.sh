#!/usr/bin/env bash
# Proves AC-20: a player unpacks the Linux archive on a clean distribution, and starts it
# with ./run.sh. When run.sh names a command, this script runs exactly that command.
#
# Usage: scripts/verify-archive.sh <archive> <image>
#   EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)
#
# Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.

# The variables in single quotes belong to the shell in the container.
# shellcheck disable=SC2016
set -uo pipefail

app="/home/player/My Games/nms-expeditions-online"
container=""
passed=0
failed=0

die() { echo "verify-archive: $*" >&2; exit 2; }

cleanup() {
    if [ -n "$container" ]; then docker rm --force "$container" >/dev/null 2>&1; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

record() {
    printf '%s\t%s\t%s\n' "$1" "$2" "$3" | tee -a "$evidence/results.tsv"
    if [ "$1" = PASS ]; then passed=$((passed + 1)); else failed=$((failed + 1)); fi
}

# check <name> <evidence file> <command...>
check() {
    local name="$1" file="$2"
    shift 2
    if "$@"; then record PASS "$name" "$file"; else record FAIL "$name" "$file"; fi
}

as_root() { docker exec "$container" sh -c "$1"; }
as_player() { docker exec --user player --workdir "${2:-/}" "$container" bash -c "$1"; }

# start <evidence name> <command>: chooses 4 (exit) in the menu. Keeps the output and the exit code.
start() {
    printf '4\n' | timeout 180 docker exec --interactive --env TERM=xterm --user player --workdir "${3:-/}" "$container" \
        bash -c "$2" >"$evidence/$1.txt" 2>&1
    printf '\nexit code: %s\n' "$?" >>"$evidence/$1.txt"
}

has() { grep -qE -- "$2" "$evidence/$1.txt"; }
exits() { grep -qx "exit code: $2" "$evidence/$1.txt"; }
installed_nothing() { showed_menu "$1" && ! has "$1" 'Installing'; }
showed_menu() { exits "$1" 0 && has "$1" '4\W+Exit'; }
printed_command() { sed -n 's/^  \(sudo .*\)$/\1/p' "$evidence/$1.txt" | head -n 1; }
refused_with() { ! exits "$1" 0 && has "$1" "$2" && [ -n "$(printed_command "$1")" ]; }

# follow <evidence name>: runs the command that run.sh printed, as the player.
follow() {
    local command
    command="$(printed_command "$1")"
    [ -n "$command" ] || return 1
    # A package can ask a question on the terminal. Its answer is not part of the proof.
    timeout 300 docker exec --user player --env DEBIAN_FRONTEND=noninteractive "$container" bash -c "yes | { $command; }" \
        >"$evidence/$1-followed.txt" 2>&1
}

create_container() {
    container="$(docker run --detach --init --label nms-verify=archive "$1" sleep 1800)" || die "cannot start $1"
    as_root '
        set -e
        if command -v apt-get; then
            apt-get update -qq
            DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends sudo
            rm -rf /var/lib/apt/lists/*
        else
            pacman -Syu --noconfirm --needed sudo
        fi
        useradd --create-home --shell /bin/bash player
        echo "player ALL=(ALL) NOPASSWD: ALL" >/etc/sudoers.d/player
        echo "Defaults env_keep+=DEBIAN_FRONTEND" >>/etc/sudoers.d/player
        echo "Defaults logfile=/var/log/sudo-commands.log, loglinelen=0" >>/etc/sudoers.d/player
        chmod 440 /etc/sudoers.d/player
    ' >"$evidence/prepare.txt" 2>&1 || die "cannot prepare $1; see $evidence/prepare.txt"
    docker cp "$archive" "$container:/tmp/archive.tar.gz" >/dev/null || die "cannot copy the archive"
    as_player 'mkdir -p "$HOME/My Games" && tar -xzf /tmp/archive.tar.gz -C "$HOME/My Games"' || die "cannot unpack the archive"
}

nothing_installed() { as_root "! test -e '$app/.venv'"; }
root_is_refused() { ! exits root 0 && has root 'root' && nothing_installed; }
root_ran_only_the_program() {
    as_root 'cat /var/log/sudo-commands.log' >"$evidence/sudo.txt"
    [ "$(grep -c 'COMMAND=' "$evidence/sudo.txt")" -eq 1 ] \
        && grep -qE 'COMMAND=.*/\.venv/bin/python .*-m nms_expeditions_online' "$evidence/sudo.txt"
}
player_owns_everything() {
    as_root "find '$app' -printf '%u\n' | sort | uniq -c" >"$evidence/owners.txt"
    [ "$(awk '{print $2}' "$evidence/owners.txt")" = player ] && as_root "test -d '$app/.venv'"
}
argument_is_absolute() {
    as_root 'tail -n 1 /var/log/sudo-commands.log' >>"$evidence/argument.txt"
    grep -qE -- "-m nms_expeditions_online '?/home/player/Downloads/my expedition.json'?$" "$evidence/argument.txt"
}

drive_missing_python() {
    start no-python "'$app/run.sh'"
    check "AC-20 without Python, run.sh names the command" no-python.txt refused_with no-python 'Python 3 is not installed'
    check "AC-20 the named command for Python works" no-python-followed.txt follow no-python
}

drive_old_python() {
    as_root 'apt-get update -qq && apt-get install -y -qq python3' >>"$evidence/prepare.txt" 2>&1 || die "cannot install python3"
    start old-python "'$app/run.sh'"
    check "AC-20 with an old Python, run.sh names the command" old-python.txt refused_with old-python 'Python 3\.11 or newer'
    check "AC-20 the named command for a newer Python works" old-python-followed.txt follow old-python
}

drive_missing_venv() {
    as_root 'dpkg -l | awk "/^ii +python3[.0-9]*-venv/ {print \$2}" | xargs apt-get remove -y' \
        >>"$evidence/prepare.txt" 2>&1 || die "cannot remove the venv package"
    start no-venv "'$app/run.sh'"
    check "AC-20 without the venv module, run.sh names the command" no-venv.txt refused_with no-venv 'venv module'
    check "AC-20 the named command for venv works" no-venv-followed.txt follow no-venv
}

drive_start() {
    as_root ': >/var/log/sudo-commands.log'
    start first ./run.sh "$app"
    check "AC-20 ./run.sh starts the program" first.txt showed_menu first
    check "AC-20 root runs the program and nothing else" sudo.txt root_ran_only_the_program
    check "AC-20 the player owns .venv and every other file" owners.txt player_owns_everything
}

drive_offline() {
    docker network disconnect bridge "$container" || die "cannot remove the network"
    start second "'$app/run.sh'" /usr
    check "AC-20 a later start from another folder installs nothing" second.txt installed_nothing second
    as_player 'mkdir -p ~/Downloads && echo "{}" >~/Downloads/"my expedition.json"'
    start argument "'$app/run.sh' 'my expedition.json'" /home/player/Downloads
    check "AC-20 run.sh passes a relative path on" argument.txt argument_is_absolute
    # Without the cache of pip, an installation needs the network.
    as_player "rm -rf ~/.cache/pip && echo '# changed' >>'$app/requirements.txt'"
    start changed "'$app/run.sh'"
    check "AC-20 changed requirements start an installation" changed.txt has changed 'Installing the required packages'
    check "AC-20 a failed installation stops with a reason" changed.txt has changed 'could not be installed'
    docker network connect bridge "$container" || die "cannot restore the network"
    start recovered "'$app/run.sh'"
    check "AC-20 the next start repairs the installation" recovered.txt showed_menu recovered
}

main() {
    [ "$#" -eq 2 ] || die "usage: scripts/verify-archive.sh <archive> <image>"
    archive="$1"
    [ -f "$archive" ] || die "$archive does not exist"
    evidence="${EVIDENCE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/verify-archive.XXXXXX")}"
    mkdir -p "$evidence" || die "cannot create $evidence"
    : >"$evidence/results.tsv" || die "cannot write to $evidence"

    create_container "$2"
    start root "sudo '$app/run.sh'"
    check "AC-20 run.sh refuses root and installs nothing" root.txt root_is_refused
    if [ "$2" = ubuntu:22.04 ]; then drive_old_python; else drive_missing_python; fi
    if as_root 'command -v apt-get' >/dev/null; then drive_missing_venv; fi
    drive_start
    drive_offline

    echo "$2: $((passed + failed)) checks, $passed passed, $failed failed"
    echo "evidence: $evidence"
    [ "$failed" -eq 0 ]
}

main "$@"
