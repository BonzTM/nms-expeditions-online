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

# print_su_command <arguments...>: the command that starts this script again as root.
print_su_command() {
    local command
    command="$(printf ' %q' "$folder/run.sh" "$@")"
    printf '  su root -c %q\n' "${command# }"
}

if [ "$EUID" -eq 0 ]; then exec "$program" "$@"; fi
if ! command -v sudo >/dev/null; then
    {
        echo "ERROR: sudo is not installed. The program needs root rights for the hosts file and port 443."
        echo "Run this command. It asks for the password of root:"
        print_su_command "$@"
    } >&2
    exit 1
fi
echo "The program needs root rights for the hosts file and port 443. sudo can ask for your password."
exec sudo "$program" "$@"
