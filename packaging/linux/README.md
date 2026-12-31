# NMS Expeditions Online for Linux and Steam Deck

Play an old No Man's Sky expedition while you stay online. This tool runs a small proxy on your computer. The proxy gives your expedition file to the game and passes everything else on.

This is version 2, for x86-64 processors. It needs no Python, and it downloads nothing.

The [full README](https://github.com/BonzTM/nms-expeditions-online/blob/1.1.3/README.md) is written for version 1.1.3. It has all details, for example the way to download an expedition and the help for problems. The menu is the same. Where the two texts differ, this file is right for version 2.

## Before You Start

- **Is the version a test version?** Its name then contains `-rc`. Nobody had played the game with it before its release. Read its [release notes](https://github.com/BonzTM/nms-expeditions-online/releases) first.
- **Back up your saves.** Close the game. Copy the folder `steamapps/compatdata/275850/pfx/drive_c/users/steamuser/AppData/Roaming/HelloGames/NMS` inside your Steam library folder to a safe place.
- **You need the Steam version of the game.**
- **Do not uninstall in the middle of an expedition.** Your expedition can end, and you can lose its progress.
- **The game stays offline while the tool is stopped.** It cannot reach the Hello Games servers until you run the proxy again or uninstall.
- **Your account is your own risk.** Use of this tool can conflict with the [No Man's Sky End User License Agreement](https://www.nomanssky.com/end-user-licence-agreement/).

## Start

1. Put your expedition file into this folder, next to `run.sh`. Its name must end in `.json`, in capital or small letters.
2. Close the game.
3. Open a terminal in this folder, and run:

   ```bash
   ./run.sh
   ```

4. Type your password when `sudo` asks for it. The terminal shows nothing while you type. A new Steam Deck has no password. Set one first with `passwd`.
5. The first time only: type `1` (install), then `y`. Press Enter to return to the menu.
6. Type `2` (run), and wait for `Proxy is running!`. Read the lines above it. They name a problem if there is one.
7. Start No Man's Sky from Steam, and leave the terminal open while you play.

You can also give the path of a file: `./run.sh /path/to/expedition.json`

`./run.sh -h` shows the usage, and `./run.sh -version` shows the version.

## Stop

1. Save and close the game.
2. Press Enter in the terminal. This stops the proxy.
3. Press Enter again, and type `4` to exit.

To play again on another day, start the tool and type `2`.

## Uninstall

1. Finish the expedition and claim your rewards. Close the game.
2. Stop the proxy. Type `3`, and then type `uninstall`.
3. Exit with `4`, and delete this folder.

## Go Back to 1.1.3

Stop this version and exit it. Then start 1.1.3 from its own folder, and type `2`. You do not have to uninstall first.

## If It Does Not Start

- **"The program lost its permission to start", or "This disk or folder does not allow programs to start":** run the command that the message names.
- **`./run.sh`: "Permission denied":** run `bash run.sh`. It names the next step.
- **"This program needs an x86-64 processor":** your computer has another one, for example ARM. Use version 1.1.3.
- **The tool asks for the package `ca-certificates`:** install it with the package manager of your system. The tool needs it to check the real game servers.

For all other problems, read [Troubleshooting](https://github.com/BonzTM/nms-expeditions-online/blob/1.1.3/README.md#troubleshooting), or [open an issue](https://github.com/BonzTM/nms-expeditions-online/issues).

## Security

- **What runs as root:** `sudo` starts the file `nms-expeditions-online`. It needs root rights for the hosts file and for port 443. `run.sh` is a short script that you can read.
- **What it changes:** it writes six lines into `/etc/hosts`. Four of them send the four game servers to your own computer. The uninstall removes them. The tool installs nothing else, and it adds no certificate to your system.
- **What it sees:** the proxy decrypts the traffic between the game and these four servers on your own computer. This includes the login. It changes only the login answer and the expedition, and it stores nothing of this traffic.
- **Who can connect:** only programs on your own computer.
- **Is the download genuine?** Install the [GitHub CLI](https://cli.github.com/), sign in with `gh auth login`, and run this in your download folder:

  ```bash
  gh attestation verify nms-expeditions-online-linux.tar.gz --repo BonzTM/nms-expeditions-online
  ```

The [Security section](https://github.com/BonzTM/nms-expeditions-online/blob/1.1.3/README.md#security) of the full README explains this in more detail. Its parts about `.venv` are not true for version 2.

The tool is free software under the AGPL-3.0, see `LICENSE`. `THIRD-PARTY-LICENSES.txt` has the licenses of the code inside the program. This project is not affiliated with Hello Games.
