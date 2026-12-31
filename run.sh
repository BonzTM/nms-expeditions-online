#!/usr/bin/env bash
# Starts NMS Expeditions Online on Linux.
#
# Run it as your own user. It keeps the Python packages in .venv beside this file.
# Only the program itself runs as root, for the hosts file and port 443.
set -euo pipefail

app_dir="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
venv="$app_dir/.venv"
requirements="$app_dir/requirements.txt"
installed="$venv/installed-requirements.txt"

fail() {
    printf 'ERROR: %s\n' "$1" >&2
    shift
    if [ "$#" -gt 0 ]; then printf '  %s\n' "$@" >&2; fi
    exit 1
}

refuse_root() {
    if [ "$EUID" -eq 0 ]; then
        fail "Do not run this script as root or with sudo." \
            "Run it as your own user: ./run.sh" \
            "It asks for sudo when the program starts."
    fi
}

is_supported() { "$1" -c 'import sys; sys.exit(sys.version_info < (3, 11))' 2>/dev/null; }

# Prints the first interpreter that is new enough. An older distribution can have a
# second one beside its python3.
find_python() {
    local name
    for name in python3 python3.15 python3.14 python3.13 python3.12 python3.11; do
        if command -v "$name" >/dev/null && is_supported "$name"; then
            printf '%s\n' "$name"
            return
        fi
    done
    return 1
}

# python_install_command <missing|old>: the command for the package manager of this system.
python_install_command() {
    if command -v apt-get >/dev/null; then
        if [ "$1" = old ]; then
            echo "sudo apt update && sudo apt install python3.11 python3.11-venv"
        else
            echo "sudo apt update && sudo apt install python3 python3-venv"
        fi
    elif command -v pacman >/dev/null; then
        echo "sudo pacman -Syu python"
    elif command -v dnf >/dev/null; then
        if [ "$1" = old ]; then echo "sudo dnf install python3.12"; else echo "sudo dnf install python3"; fi
    elif command -v zypper >/dev/null; then
        if [ "$1" = old ]; then echo "sudo zypper install python311"; else echo "sudo zypper install python3"; fi
    else
        echo "Install Python 3.11 or newer with the package manager of your system."
    fi
}

# venv_install_command <interpreter>
venv_install_command() {
    if ! command -v apt-get >/dev/null; then
        python_install_command missing
    elif [ "$1" = python3 ]; then
        echo "sudo apt update && sudo apt install python3-venv"
    else
        echo "sudo apt update && sudo apt install $1-venv"
    fi
}

require_python() {
    if python="$(find_python)"; then return; fi
    if command -v python3 >/dev/null; then
        fail "Python 3.11 or newer is required. This system has $(python3 --version 2>&1)." \
            "Run this command, and then start ./run.sh again:" "$(python_install_command old)"
    fi
    fail "Python 3 is not installed." \
        "Run this command, and then start ./run.sh again:" "$(python_install_command missing)"
}

# The last test finds an environment that a Python update of the system broke.
is_installed() {
    [ -f "$installed" ] && [ "$(<"$requirements")" = "$(<"$installed")" ] \
        && "$venv/bin/python" -c 'import cryptography' 2>/dev/null
}

# The copy of the requirements comes last, so an interrupted installation starts again.
install_packages() {
    if ! "$python" -c 'import ensurepip, venv' 2>/dev/null; then
        fail "The venv module of Python is not installed." \
            "Run this command, and then start ./run.sh again:" "$(venv_install_command "$python")"
    fi
    echo "Installing the required packages into $venv ..."
    "$python" -m venv --clear "$venv" || fail "Python could not create $venv."
    "$venv/bin/python" -m pip install --quiet --disable-pip-version-check --no-input \
        --only-binary :all: --require-hashes -r "$requirements" \
        || fail "The packages could not be installed. Check the internet connection, and start ./run.sh again."
    cp "$requirements" "$installed"
}

# The program starts in its own folder, so a relative path gets the folder of the caller.
absolute_arguments() {
    local argument
    arguments=()
    for argument in "$@"; do
        case "$argument" in
            /* | -*) arguments+=("$argument") ;;
            *) arguments+=("$PWD/$argument") ;;
        esac
    done
}

main() {
    refuse_root
    require_python
    is_installed || install_packages
    command -v sudo >/dev/null || fail "sudo is not installed. The program needs it for the hosts file and port 443."
    absolute_arguments "$@"
    cd "$app_dir"
    echo "The program needs root rights for the hosts file and port 443. sudo can ask for your password."
    # -B: root writes no cache files into this folder, so you can delete it as yourself.
    exec sudo "$venv/bin/python" -B -m nms_expeditions_online "${arguments[@]}"
}

main "$@"
