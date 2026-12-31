# NMS Expeditions Online

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](https://www.gnu.org/licenses/agpl-3.0)
[![CI](https://github.com/BonzTM/nms-expeditions-online/actions/workflows/ci.yml/badge.svg)](https://github.com/BonzTM/nms-expeditions-online/actions/workflows/ci.yml)
[![Latest Release](https://img.shields.io/github/v/release/BonzTM/nms-expeditions-online)](https://github.com/BonzTM/nms-expeditions-online/releases/latest)

Play an old No Man's Sky expedition while you stay online: with other players, the Anomaly and your friends.

You download the file of an old expedition. This tool then runs a small proxy on your computer. A proxy is a program that sits between the game and its servers. It gives your expedition to the game and passes everything else on. It does not change the game files.

> [!NOTE]
> This README is for version 1.1.3, the version for all players. Do you want to help us test the next one? Read the notes of [2.0.0-rc.1](https://github.com/BonzTM/nms-expeditions-online/releases/tag/2.0.0-rc.1). It has not been played with the game yet.

## Table of Contents

- [Before You Start](#before-you-start)
- [Step 1: Download an Expedition](#step-1-download-an-expedition)
- [Step 2: Start the Tool](#step-2-start-the-tool): [Windows](#windows), [Linux](#linux), [Steam Deck](#steam-deck)
- [Step 3: Install the Redirects](#step-3-install-the-redirects)
- [Step 4: Run the Proxy and Play](#step-4-run-the-proxy-and-play)
- [Pause Between Sessions](#pause-between-sessions)
- [Switch to Another Expedition](#switch-to-another-expedition)
- [Uninstall](#uninstall)
- [Troubleshooting](#troubleshooting)
- [Security](#security)
- [How It Works](#how-it-works)
- [Running from Source](#running-from-source)
- [Disclaimer](#disclaimer)
- [Credits](#credits)

## Before You Start

Read this list first.

- **This version was tested with stand-ins for the game servers, not with the game itself.** Please [tell us](https://github.com/BonzTM/nms-expeditions-online/issues) if something does not work.
- **You need the Steam version of the game.** The GOG, Microsoft Store and Game Pass versions are not supported. The tool changes only the Steam login answer.
- **Back up your saves.** Close the game. Then copy the whole `NMS` folder to a safe place:
  - Windows: `%APPDATA%\HelloGames\NMS`. Paste this into the address bar of File Explorer.
  - Linux and Steam Deck: `steamapps/compatdata/275850/pfx/drive_c/users/steamuser/AppData/Roaming/HelloGames/NMS` inside your Steam library folder.
- **Do not uninstall in the middle of an expedition.** Without the tool, the game gets the current season from the real servers. Your expedition can then end, and you can lose its progress. Finish the expedition and claim your rewards first.
- **The game stays offline while the tool is stopped.** The redirects stay on your computer after you stop the proxy. The game cannot reach the Hello Games servers until you run the proxy again or [uninstall](#uninstall).
- **Windows and your antivirus can warn you.** The `.exe` is not signed. The tool also changes the hosts file and adds a certificate, and security software watches for both. [Security](#security) explains what the tool does and how to check your download.
- **On Windows, the tool adds a temporary root certificate.** It removes the certificate when the proxy stops. The certificate works only for the four game servers, and it expires after 48 hours.
- **Your account is your own risk.** Use of this tool can conflict with the [No Man's Sky End User License Agreement](https://www.nomanssky.com/end-user-licence-agreement/). Nobody can promise that your account is safe.

## Step 1: Download an Expedition

> [!IMPORTANT]
> The download site describes a different method, for offline play. Ignore its steps about **offline mode** and the **cache folder**. With this tool, you stay online and put the file next to the tool.

1. Open [cwmonkey's NMS Expeditions](https://cwmonkey.github.io/nms-expeditions/).
2. Select an expedition.
3. Read each patch in the list before you keep it. Some patches replace multiplayer or community milestones, because these do not work offline. Turn off such a patch if you want to play the original multiplayer milestone.
4. Keep the patch "Set expedition end date to 2061". The tool gives the end date in your file to the game.
5. Select **DOWNLOAD**.

The file has a name such as `SEASON_DATA_CACHE_S22.JSON`. You do not have to rename it. Any name that ends in `.json` works, in capital or small letters.

> [!NOTE]
> Community milestones depend on the Hello Games servers. We do not know if an old community milestone still counts your progress. The patch is the safe choice for these.

## Step 2: Start the Tool

### Windows

1. Create a new folder, for example `NMS Expeditions` in your Documents.
2. Download `NMSExpeditionsOnline.exe` from the [latest release](https://github.com/BonzTM/nms-expeditions-online/releases/latest) into this folder.
3. Move your expedition file into the same folder.
4. Double-click `NMSExpeditionsOnline.exe`.
5. If Windows shows "Windows protected your PC", select **More info** and then **Run anyway**. To check the file first, see [Check your download](#check-your-download).
6. Select **Yes** when Windows asks for administrator rights.

Continue with [Step 3](#step-3-install-the-redirects).

### Linux

You need Python 3.11 or newer. To see your version, run `python3 --version`.

1. On Debian and Ubuntu, install the `venv` module:

   ```bash
   sudo apt install python3-venv
   ```

2. Download `nms-expeditions-online-linux.tar.gz` from the [latest release](https://github.com/BonzTM/nms-expeditions-online/releases/latest).
3. Open a terminal in the download folder.
4. Extract the archive:

   ```bash
   tar xzf nms-expeditions-online-linux.tar.gz
   ```

5. Move your expedition file into the new `nms-expeditions-online` folder, next to `run.sh`.
6. Start the tool:

   ```bash
   cd nms-expeditions-online
   ./run.sh
   ```

7. Type your password when `sudo` asks for it.

The first start needs an internet connection. `run.sh` downloads the Python package `cryptography` and the packages that it needs into the private folder `.venv` next to it. It does this as your normal user. It does not change the Python packages of your system. Do not start `run.sh` itself with `sudo`.

Continue with [Step 3](#step-3-install-the-redirects).

### Steam Deck

> [!NOTE]
> We have not tested version 1.1.3 on a Steam Deck. The steps for Desktop Mode and the password come from [Valve's desktop FAQ](https://help.steampowered.com/en/faqs/view/671A-4453-E8D2-323C). Please [tell us](https://github.com/BonzTM/nms-expeditions-online/issues) if a step does not work.

A keyboard helps. Without one, press **STEAM + X** for the on-screen keyboard. It works only while Steam is running.

1. Press the **STEAM** button. Select **Power**, then **Switch to Desktop**.
2. Download your expedition file ([Step 1](#step-1-download-an-expedition)) and `nms-expeditions-online-linux.tar.gz` from the [latest release](https://github.com/BonzTM/nms-expeditions-online/releases/latest). The next steps expect both in the **Downloads** folder.
3. Open **Konsole**, the terminal, from the application menu.
4. Set a password, unless you already have one. The Deck has no password when it is new, and the tool needs one for `sudo`. Remember it. The terminal shows nothing while you type.

   ```bash
   passwd
   ```

5. Extract the archive and move your expedition file into the new folder. Change the file name if yours is different.

   ```bash
   cd ~/Downloads
   tar xzf nms-expeditions-online-linux.tar.gz
   mv SEASON_DATA_CACHE_S22.JSON nms-expeditions-online/
   ```

6. Start the tool, and type your new password when `sudo` asks for it:

   ```bash
   cd nms-expeditions-online
   ./run.sh
   ```

7. Do Step 3 and Step 4 below. Start the game from Steam **in Desktop Mode**, and leave Konsole open while you play. We have not tested the tool in Gaming Mode.

## Step 3: Install the Redirects

You do this once. The redirects send the traffic for four game servers to the proxy on your computer.

1. Type `1` and press Enter.
2. Read the four entries that the tool shows.
3. Type `y` and press Enter.
4. Press Enter to return to the menu.

## Step 4: Run the Proxy and Play

1. Close the game if it is open. It reads the expedition when it starts.
2. Type `2` and press Enter.
3. Wait for `Proxy is running!`.
4. Read the lines above it. If the self-test reports a problem, see [Troubleshooting](#troubleshooting).
5. Start No Man's Sky from Steam.
6. Look at the tool window. It shows a line for each request of the game, for example `POST https://merged-nms-auth.nomanssky.com/Steam`.
7. Start the expedition in the game.

Leave the tool window open while you play.

## Pause Between Sessions

You can stop at any time and continue on another day. Do not uninstall for a pause.

1. Save and close the game.
2. Press Enter in the tool window. This stops the proxy.
3. Press Enter again to return to the menu. Type `4` to exit.

To continue:

1. Start the tool.
2. Type `2` and wait for `Proxy is running!`. The redirects are still installed.
3. Start the game.

> [!WARNING]
> While the tool is stopped, the game cannot reach the Hello Games servers. This is also true for your other saves.

## Switch to Another Expedition

> [!WARNING]
> Finish or abandon your current expedition first. You can lose its progress when the game sees another expedition.

1. Close the game.
2. Stop the proxy and exit the tool.
3. Remove the old expedition file from the tool folder, and put the new one there. If you keep several files, the tool asks once which one to use.
4. Start the tool and type `2`.
5. Start the game.

The download site says that you cannot play the same expedition twice in a row without extra work. Its section "Replaying/Restarting Expeditions" explains this.

## Uninstall

> [!WARNING]
> Do not uninstall in the middle of an expedition. Your expedition can end, and you can lose its progress.

1. Finish the expedition and claim your rewards.
2. Close the game.
3. Stop the proxy, if it is running.
4. Type `3` and press Enter.
5. Type `uninstall` and press Enter.
6. Check that the tool does not report an error.
7. Exit with `4`, and delete the tool folder.

The tool removes only its own lines from the hosts file. The game then uses the real servers again.

## Troubleshooting

### The tool cannot find my expedition file

- Put the file into the same folder as the `.exe` (Windows) or `run.sh` (Linux).
- Check that the name ends in `.json`. Windows can hide the ending of a file name.
- On Linux, you can also give the path of the file: `./run.sh /path/to/expedition.json`

### The tool refuses my expedition file

The tool shows the reason. The file must contain JSON and a whole number with the name `SeasonId`. A web page that was saved by mistake also gives this message. Download the file again from [cwmonkey's NMS Expeditions](https://cwmonkey.github.io/nms-expeditions/).

### Port 443 is in use

Another program uses the network port that the proxy needs. A web server is a common reason, for example IIS, Apache or nginx. Some VPN programs use it too.

1. On Windows, close No Man's Sky if it is open, and run the proxy again. An old connection of the game can keep the port busy.
2. Find the program.
   - Windows, in a terminal as administrator: `netstat -abno -p TCP`. Look for `:443` with the state `LISTENING`.
   - Linux: `sudo ss -ltnp 'sport = :443'`
3. Close the program.
4. Run the proxy again.

### The tool cannot find the addresses of the game servers

The tool asks the DNS servers 8.8.8.8 (Google) and then 1.1.1.1 (Cloudflare) directly. The start stops when neither one answers.

- Check your internet connection.
- Check if a firewall, a VPN or your network blocks DNS requests to these servers (UDP port 53).

### The self-test says that the certificate is not trusted (Windows)

Windows did not accept the temporary certificate.

- Stop the proxy, and run it again.
- Look for a message of your antivirus about `certutil`.

### The self-test says that a redirect does not work

The computer does not use the entries in the hosts file.

1. Stop the proxy.
2. Restart the computer.
3. Run the proxy again.
4. If the message comes back, check if a VPN or a "secure DNS" program is active. Turn it off for a test.

### The self-test warns about the real servers

The proxy works, but at least one Hello Games server gave no good answer. The proxy still has your expedition file. But without the login server (`merged-nms-auth`), the game cannot log in and may not show the expedition. Check your internet connection, and try again later.

### The tool reports a damaged block in the hosts file

The tool marks its lines with `# NMS-EXPEDITIONS-ONLINE-START` and `# NMS-EXPEDITIONS-ONLINE-END`. If a marker is missing, repeated or in the wrong place, the tool changes nothing and names the problem.

1. Open the hosts file in a text editor with administrator rights.
   - Windows: `C:\Windows\System32\drivers\etc\hosts`
   - Linux: `/etc/hosts`
2. Delete both kinds of marker lines, and these four lines:

   ```text
   127.0.0.1 merged-nms-auth.nomanssky.com
   127.0.0.1 merged-nms-static.nomanssky.com
   127.0.0.1 merged-nms-discovery.nomanssky.com
   127.0.0.1 merged-nms-contentreport.nomanssky.com
   ```

3. Keep all other lines. Save the file.
4. To use the tool again, do [Step 3](#step-3-install-the-redirects).

### The tool cannot write the hosts file

Another program can protect or lock the file. Antivirus programs do this. Read the message of the tool, allow the change in your antivirus, and try again.

### Linux: names in `/etc/hosts` stopped working after 1.1.1 or 1.1.2

These versions left the file readable only for root. Normal programs then ignore it. Use one of these repairs:

- Run version 1.1.3 or newer, and select install, run or uninstall.
- Or repair the file yourself:

  ```bash
  sudo chmod 644 /etc/hosts
  ```

### `run.sh` stops with a message about Python or `venv`

- The message names the next step for your system. Do that step, and run `./run.sh` again.
- Python 3.10 and older versions do not work. Use a newer version of your Linux distribution, or install a newer Python from its package manager.

### The game shows no active expedition

1. Check that the tool window shows `Proxy is running!`.
2. Restart the game. It must start after the proxy.
3. Look for lines with `/Steam` in the tool window. If there are none, the game does not reach the proxy. Run the proxy again and read the self-test.
4. If the tool warns that it could not change the login answer, [report a bug](https://github.com/BonzTM/nms-expeditions-online/issues/new?template=bug_report.yml).

### The game does not connect to the discovery services

- Check that the proxy is running. A stopped proxy keeps the game offline.
- Look for warnings and errors in the tool window. An error for the real servers can also be a problem at Hello Games.

### I do not see other players

Multiplayer uses Steam's connections between players. These do not go through the proxy.

- Check that Steam is online.
- Check that multiplayer is enabled in the network settings of the game.
- Visit the Anomaly.

## Security

This tool does things that harmful programs also do. This section says exactly what it does, so that you can decide.

### What the proxy sees and changes

- The proxy decrypts the traffic between the game and **four servers**, on your own computer. This includes the login request of the game.
- It changes **two answers**: the season data in the Steam login answer (`/Steam`), and the expedition (`/season`).
- It passes all other requests and answers on. It uses an encrypted connection to the real servers, and it checks their certificates.
- It stores none of this traffic.
- It prints the method, server and path of each request in its window. It leaves out the part after `?`, because that part can hold private data.
- It accepts connections only from your own computer (`127.0.0.1`).
- It asks 8.8.8.8 (Google) and then 1.1.1.1 (Cloudflare) for the addresses of the four servers. The hosts file of your computer cannot give these addresses while the redirects are installed.

### What it changes on your computer

| Change | Where | When it goes away |
|---|---|---|
| Four redirects between two marker lines | `C:\Windows\System32\drivers\etc\hosts` or `/etc/hosts` | when you [uninstall](#uninstall) |
| Temporary root certificate, Windows only | the Root store of the machine, for all users | when the proxy stops |
| Python environment, Linux only | `.venv` in the tool folder | when you delete the folder |

The tool uses administrator or root rights for the hosts file, for port 443 and for the certificate store. On Windows, it also clears the DNS cache after a change to the hosts file.

### The root certificate (Windows)

A normal root certificate can stand for every website. This one is limited:

- It is new at each start and expires after 48 hours.
- It contains a rule that allows only the four game servers. A certificate from it for any other name is not valid.
- The tool does not keep the key of the root certificate after the start. The key is necessary to create more certificates.
- The tool removes the certificate when you press Enter, press Ctrl+C or close the window.

A crash, a power failure, or a Windows shutdown or sign-out while the proxy runs can leave the certificate on the computer. The next run of the proxy (`2`) and the uninstall (`3`) remove it. To remove it yourself, use one of these ways:

- Open a terminal as administrator and run:

  ```bat
  certutil -delstore Root "NMS Expedition Proxy CA"
  ```

- Or open `certlm.msc`. Go to **Trusted Root Certification Authorities**, then **Certificates**, and delete `NMS Expedition Proxy CA`. Do not use `certmgr.msc`. It manages the certificates of your user, not of the machine.

On Linux, the tool does not add a certificate to your system.

### Check your download

GitHub can confirm that a file was built from this repository. This works for version 1.1.3 and newer.

1. Install the [GitHub CLI](https://cli.github.com/).
2. Sign in with `gh auth login`. You need a GitHub account.
3. Open a terminal in your download folder and run the line for your file:

   ```bash
   gh attestation verify NMSExpeditionsOnline.exe --repo BonzTM/nms-expeditions-online
   gh attestation verify nms-expeditions-online-linux.tar.gz --repo BonzTM/nms-expeditions-online
   ```

The check shows where the file comes from. It does not show that the program is free of errors. If you do not want to run the `.exe`, you can [run the source code](#running-from-source).

To report a security problem, read [SECURITY.md](SECURITY.md).

## How It Works

```mermaid
sequenceDiagram
    participant G as No Man's Sky
    participant P as Proxy on your computer
    participant S as Hello Games servers
    participant O as Other players

    Note over G,P: The hosts file sends four server names to 127.0.0.1
    G->>P: Login (/Steam)
    P->>S: Same request
    S-->>P: Login answer
    P-->>G: Answer with the season data of your expedition

    G->>P: Expedition (/season)
    P->>S: Same request
    alt The server answers
        S-->>P: Current expedition
    else Error or no answer
        Note over P: Continue without the server
    end
    P-->>G: Your expedition from the local file

    G->>P: All other requests to the four servers
    P->>S: Same request
    S-->>P: Answer
    P-->>G: Same answer

    G->>O: Multiplayer over Steam, not through the proxy
```

The redirects are these four entries in the hosts file:

```text
127.0.0.1 merged-nms-auth.nomanssky.com
127.0.0.1 merged-nms-static.nomanssky.com
127.0.0.1 merged-nms-discovery.nomanssky.com
127.0.0.1 merged-nms-contentreport.nomanssky.com
```

On Windows, the system must be able to ask if a certificate was withdrawn. The proxy answers this question with an empty list on `127.0.0.1`, port 18625.

## Running from Source

You need Git and Python 3.11 or newer. Put your expedition file into the repository folder.

### Windows

1. Open a terminal **as administrator**.
2. Run:

   ```bat
   git clone https://github.com/BonzTM/nms-expeditions-online.git
   cd nms-expeditions-online
   py -m venv .venv
   .venv\Scripts\python -m pip install -r requirements.txt
   .venv\Scripts\python -m nms_expeditions_online
   ```

To build the `.exe`, run this in the same folder:

```bat
.venv\Scripts\python -m pip install pyinstaller
.venv\Scripts\python build.py
```

The result is `dist\NMSExpeditionsOnline.exe`.

### Linux

On Debian and Ubuntu, install `python3-venv` first. Then run:

```bash
git clone https://github.com/BonzTM/nms-expeditions-online.git
cd nms-expeditions-online
python3 -m venv .venv
.venv/bin/python -m pip install -r requirements.txt
sudo .venv/bin/python -m nms_expeditions_online
```

`./run.sh` does the last three steps for you.

To change the code, read [CONTRIBUTING.md](CONTRIBUTING.md).

## Disclaimer

This project is **not affiliated with, endorsed by, or associated with Hello Games**. No Man's Sky is a trademark of Hello Games Limited.

The tool does not change game files, game memory or game code. It works only on the network traffic that [Security](#security) describes. Use it at your own risk. The authors give no guarantee for your account or your saves.

## Credits

- [cwmonkey's NMS Expeditions](https://cwmonkey.github.io/nms-expeditions/): expedition data and patches
- Hello Games: No Man's Sky

## License

[AGPL-3.0](LICENSE)
