# Security Policy

The [Security section of the README](README.md#security) explains what this tool sees and changes on a computer.

## Supported Versions

Only the [newest release](https://github.com/BonzTM/nms-expeditions-online/releases/latest) gets security fixes. Update before you report a problem.

## Report a Vulnerability

**Do not open a public issue for a security problem.**

1. Open a [private vulnerability report](https://github.com/BonzTM/nms-expeditions-online/security/advisories/new) on GitHub. You need a GitHub account.
2. Name the version of the tool and your operating system.
3. Describe the problem, its effect, and the steps that show it.
4. Remove private data from logs, for example names, tokens and IP addresses.

Please wait with a public description until a fix is released. One person maintains this project in their free time, so there is no guaranteed response time.

## In Scope

- The key of the root certificate is kept after the start, or is written to disk
- The root certificate is valid for a name other than the four game servers, or for more than 48 hours
- The root certificate stays in the Windows Root store after a normal stop, or after the next run of the proxy or uninstall that follows a crash
- The proxy accepts connections from another computer
- The proxy connects to a game server without a valid certificate
- The proxy intercepts traffic for a host other than the four game servers
- Private data from the game traffic is stored, or appears in the tool window
- Install or uninstall changes other lines, the permissions or the owner of the hosts file
- A normal user or program can use the tool to get administrator or root rights
- A release file does not match its attestation

## Not in Scope

These are documented parts of the design:

- The tool adds a temporary root certificate on Windows
- The tool changes the hosts file, and the redirects stay until the uninstall
- The tool needs administrator or root rights
- The proxy decrypts the traffic of the game on the user's own computer
- The `.exe` is not signed, and SmartScreen or an antivirus program warns about it

For problems in No Man's Sky or on its servers, contact Hello Games.
