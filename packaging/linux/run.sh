#!/usr/bin/env bash
# Starts NMS Expeditions Online with root rights, for the hosts file and port 443.
#
# Usage: ./run.sh [expedition file]
#
# The folder does not change, so a relative path means a file in the folder of the player.
# The script of 1.1.x refused root, because pip would have installed packages as root. This
# program is one file that installs nothing, so root can start this script too.
set -euo pipefail

folder="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
program="$folder/nms-expeditions-online"

fail() {
    printf 'ERROR: %s\n' "$1" >&2
    shift
    printf '%s\n' "$@" >&2
    exit 1
}

# The script can still run as `bash run.sh` when the system refuses to start a file here.
require_program() {
    if [ -x "$program" ]; then return; fi
    if [ ! -e "$program" ]; then
        fail "The file nms-expeditions-online is missing beside run.sh." "Extract the whole archive again."
    fi
    if [ -z "$(find "$program" -perm /111)" ]; then
        fail "The program lost its permission to start. Run this command, and then start ./run.sh again:" \
            "$(printf '  chmod +x %q %q' "$program" "$folder/run.sh")"
    fi
    fail "This disk or folder does not allow programs to start." \
        "Move the folder to your home folder with this command. Then start ./run.sh there:" \
        "$(printf '  mv %q ~/' "$folder")"
}

# print_su_command <arguments...>: the command that starts this script again as root.
print_su_command() {
    local command
    command="$(printf ' %q' "$folder/run.sh" "$@")"
    printf '  su root -c %q\n' "${command# }"
}

# With another processor, sudo would only show a syntax error.
require_processor() {
    local processor
    processor="$(uname -m)"
    if [ "$processor" = x86_64 ]; then return; fi
    fail "This program needs an x86-64 processor. This computer has $processor." \
        "Use version 1.1.3: https://github.com/BonzTM/nms-expeditions-online/releases/tag/1.1.3"
}

require_processor
require_program
if [ "$EUID" -eq 0 ]; then exec "$program" "$@"; fi
if ! command -v sudo >/dev/null; then
    fail "sudo is not installed. The program needs root rights for the hosts file and port 443." \
        "Run this command. It asks for the password of root:" "$(print_su_command "$@")"
fi
echo "The program needs root rights for the hosts file and port 443. sudo can ask for your password."
exec sudo "$program" "$@"
