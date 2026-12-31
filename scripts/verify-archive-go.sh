#!/usr/bin/env bash
# Proves AC-24: a player unpacks the Linux archive of the Go program on a clean distribution
# that has no Python and no network, and starts it with ./run.sh.
#
# Usage: scripts/verify-archive-go.sh <archive> <image>
#   EVIDENCE_DIR=<path>  keep the evidence here (default: a new temporary folder)
#
# Exit 0: every check passed. Exit 1: a check failed. Exit 2: it could not run.

# The variables in single quotes belong to the shell in the container.
# shellcheck disable=SC2016
set -uo pipefail

app="/home/player/My Games/nms-expeditions-online"
downloads="/home/player/Downloads"
container=""
passed=0
failed=0

die() { echo "verify-archive-go: $*" >&2; exit 2; }

cleanup() {
    if [ -n "$container" ]; then docker rm --force "$container" >/dev/null 2>&1; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

# check <name> <evidence file> <command...>
check() {
    local name="$1" file="$2" result=FAIL
    shift 2
    if "$@"; then
        result=PASS
        passed=$((passed + 1))
    else
        failed=$((failed + 1))
    fi
    printf '%s\t%s\t%s\n' "$result" "$name" "$file" | tee -a "$evidence/results.tsv"
}

as_root() { docker exec "$container" sh -c "$1"; }

# start <evidence name> <folder> <command>: the player types 4 (exit), after the lines in $typed.
typed=""
start() {
    printf '%s4\n' "$typed" | timeout 60 docker exec --interactive --env TERM=xterm --user player --workdir "$2" \
        "$container" bash -c "$3" >"$evidence/$1.txt" 2>&1
    printf '\nexit code: %s\n' "$?" >>"$evidence/$1.txt"
}

has() { grep -qE -- "$2" "$evidence/$1.txt"; }
exits() { grep -qx "exit code: $2" "$evidence/$1.txt"; }
showed_menu() { exits "$1" 0 && has "$1" '4\W+Exit'; }
showed_season() { showed_menu "$1" && has "$1" "SeasonId=$2\b"; }

# Only the program needs sudo here, so the player gets it before the network goes.
prepare() {
    container="$(docker run --detach --init --hostname localhost --tmpfs /media/disk:mode=1777,noexec --label nms-verify=archive "$1" sleep 1800)" || die "cannot start $1"
    as_root '
        set -e
        if command -v apt-get; then
            apt-get update -qq
            DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends sudo
        else
            pacman -Syu --noconfirm --needed sudo
        fi
        useradd --create-home --shell /bin/bash player
        echo "root:test" | chpasswd
        echo "player ALL=(ALL) NOPASSWD: ALL" >/etc/sudoers.d/player
        echo "Defaults logfile=/var/log/sudo-commands.log, loglinelen=0" >>/etc/sudoers.d/player
        chmod 440 /etc/sudoers.d/player
    ' >"$evidence/prepare.txt" 2>&1 || die "cannot prepare $1; see $evidence/prepare.txt"
    interfaces >"$evidence/network.txt"
    docker network disconnect bridge "$container" || die "cannot remove the network"
    docker cp "$archive" "$container:/tmp/archive.tar.gz" >/dev/null || die "cannot copy the archive"
    docker exec --user player "$container" bash -c '
        mkdir -p "$HOME/My Games" "$HOME/Downloads"
        tar -xzf /tmp/archive.tar.gz -C "$HOME/My Games"
        echo "{\"SeasonId\": 22}" >"$HOME/Downloads/my expedition.json"
        echo "{\"SeasonId\": 99}" >"$HOME/My Games/nms-expeditions-online/my expedition.json"
    ' || die "cannot unpack the archive"
}

interfaces() { as_root 'ls /sys/class/net' | paste -sd' '; }

# The first line of the evidence is from before the network was removed.
has_no_network() {
    interfaces >>"$evidence/network.txt"
    [ "$(sed -n 1p "$evidence/network.txt")" != lo ] && [ "$(sed -n 2p "$evidence/network.txt")" = lo ]
}

# The same search finds sudo, so it can find a program.
has_no_python() {
    as_root 'find / -xdev \( -name "python[0-9]*" -o -name sudo \) \( -type f -o -type l \) -perm -u+x' >"$evidence/python.txt"
    as_root 'command -v python3 python' >>"$evidence/python.txt"
    grep -qx '/usr/bin/sudo' "$evidence/python.txt" && ! grep -q python "$evidence/python.txt"
}

files() { as_root "cd '$app' && find . -printf '%p %u %m %s\n' | sort && find . -type f -exec sha256sum {} + | sort"; }
changed_no_file() {
    files >"$evidence/files-after.txt"
    [ -s "$evidence/files-before.txt" ] && diff "$evidence/files-before.txt" "$evidence/files-after.txt"
}

root_ran_only_the_program() {
    as_root 'cat /var/log/sudo-commands.log' >"$evidence/sudo.txt"
    [ "$(grep -c 'COMMAND=' "$evidence/sudo.txt")" -eq 1 ] \
        && grep -qE 'COMMAND=.*/nms-expeditions-online/nms-expeditions-online$' "$evidence/sudo.txt"
}

# printed <evidence name> <first words>: the command that run.sh names
printed() { sed -n "s/^  \($2 .*\)\$/\1/p" "$evidence/$1.txt"; }
names_a_command() { exits "$1" 1 && has "$1" "$2" && [ -n "$(printed "$1" "$3")" ]; }

drive_with_sudo() {
    files >"$evidence/files-before.txt"
    start first "$app" ./run.sh
    check "AC-24 ./run.sh starts the program" first.txt showed_season first 99
    check "AC-24 root runs the program and nothing else" sudo.txt root_ran_only_the_program
    start other-folder /usr "'$app/run.sh'"
    check "AC-24 it starts from another folder" other-folder.txt showed_season other-folder 99
    start argument "$downloads" "'$app/run.sh' 'my expedition.json'"
    check "AC-24 a relative path is a file in the folder of the player" argument.txt showed_season argument 22
    start missing "$downloads" "'$app/run.sh' missing.json"
    check "AC-24 a path without a file gives a reason" missing.txt has missing 'missing\.json.*does not exist'
    start root "$downloads" "sudo '$app/run.sh' 'my expedition.json'"
    check "AC-24 root can start run.sh too" root.txt showed_season root 22
    check "AC-24 the starts changed no file of the archive" files-after.txt changed_no_file
}

refuses_the_processor() { exits processor 1 && has processor 'needs an x86-64 processor.*aarch64' && has processor 'releases/tag/1\.1\.3'; }

# Some tools extract without the permissions, and some disks refuse every program.
drive_without_permission() {
    docker exec --user player "$container" chmod a-x "$app/nms-expeditions-online" "$app/run.sh"
    start no-permission /usr "bash '$app/run.sh'"
    check "AC-24 without the permission to start, run.sh names chmod" no-permission.txt \
        names_a_command no-permission 'lost its permission' 'chmod +x'
    start permission-followed "$app" "$(printed no-permission 'chmod +x') && ./run.sh"
    check "AC-24 the named chmod works" permission-followed.txt showed_season permission-followed 99

    # A uname that says ARM stands for the other computer.
    as_root 'mkdir /tmp/arm && printf "#!/bin/sh\necho aarch64\n" >/tmp/arm/uname && chmod +x /tmp/arm/uname'
    start processor /usr "PATH=/tmp/arm:\$PATH '$app/run.sh'"
    check "AC-24 on another processor, run.sh names 1.1.3" processor.txt refuses_the_processor

    docker exec --user player "$container" cp -r "$app" "/media/disk/my tool"
    start no-exec-disk /usr "bash '/media/disk/my tool/run.sh'"
    check "AC-24 on a disk that refuses programs, run.sh names the move" no-exec-disk.txt \
        names_a_command no-exec-disk 'does not allow programs' mv
    start moved /usr "$(printed no-exec-disk mv) && ~/'my tool/run.sh'"
    check "AC-24 the named move works" moved.txt showed_season moved 99
}

drive_without_sudo() {
    as_root 'mv /usr/bin/sudo /usr/bin/no-sudo' || die "cannot hide sudo"
    start no-sudo "$downloads" "'$app/run.sh' 'my expedition.json'"
    check "AC-24 without sudo, run.sh names the next step" no-sudo.txt \
        names_a_command no-sudo 'sudo is not installed' 'su root'
    typed=$'test\n'
    start no-sudo-followed "$downloads" "$(printed no-sudo 'su root')"
    check "AC-24 the named command works" no-sudo-followed.txt showed_season no-sudo-followed 22
}

main() {
    [ "$#" -eq 2 ] || die "usage: scripts/verify-archive-go.sh <archive> <image>"
    archive="$1"
    [ -f "$archive" ] || die "$archive does not exist"
    evidence="${EVIDENCE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/verify-archive-go.XXXXXX")}"
    mkdir -p "$evidence" || die "cannot create $evidence"
    : >"$evidence/results.tsv" || die "cannot write to $evidence"

    prepare "$2"
    check "AC-24 the system has no network" network.txt has_no_network
    check "AC-24 the system has no Python" python.txt has_no_python
    drive_with_sudo
    drive_without_permission
    drive_without_sudo

    echo "$2: $((passed + failed)) checks, $passed passed, $failed failed"
    echo "evidence: $evidence"
    [ "$failed" -eq 0 ]
}

main "$@"
