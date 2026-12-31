#!/usr/bin/env python3
"""Build the Windows .exe. CI and the release call this file through `make build`."""

import os
import platform

import PyInstaller.__main__

# The paths below are relative to this file, not to the folder of the caller.
os.chdir(os.path.dirname(os.path.abspath(__file__)))

args = [
    "nms_expeditions_online/__main__.py",
    "--clean",
    "--onefile",
    "--console",
    "--collect-submodules",
    "cryptography",
    "--name",
    "NMSExpeditionsOnline",
]

# Request admin on Windows
if platform.system() == "Windows":
    args.append("--uac-admin")

PyInstaller.__main__.run(args)
