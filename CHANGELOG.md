# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.0.0-rc.1] - 2026-12-31

A test version. Nobody has played the game with it yet. The program is written again in Go. The menu, the entries in the hosts file and the file names do not change, so you can go to this version and back to 1.1.3 without an uninstall.

### Added

- `run.sh` works for root, and names the next command when `sudo` is missing, when the program has no permission to start, or when the disk does not allow programs to start. It names the reason on another processor than x86-64
- The self-test says if the real servers do not answer or if their certificate is not valid
- Each release has the licenses of the code inside the program in `THIRD-PARTY-LICENSES.txt`

### Changed

- The Linux archive contains one complete program. It needs no Python and no `venv` module, and the first start downloads nothing
- On Windows, the tool uses the certificate store directly and no longer starts `certutil`
- An expedition file that contains `SeasonId`, `Hash`, `StartTimeUTC` or `EndTimeUTC` more than once is refused

### Removed

- Linux on processors other than x86-64, for example ARM. Stay on 1.1.3 there
- `pip install` and `python -m nms_expeditions_online`
- Windows 8.1. Windows 10 or newer is necessary

## [1.1.3] - 2026-12-31

### Added

- The expedition file can have any name that ends in `.json`, in capital or small letters. This includes `SEASON_DATA_CACHE_S22.JSON`, the current name on the download site. 1.1.2 did not find this file on Linux
- The path of the expedition file can be the first argument of the program
- The self-test checks that the proxy returns your expedition. A problem with the real servers is a separate warning
- After a stop and on exit, the tool says that the redirects remain and that the game stays offline until the next run or uninstall
- Each release file has a provenance attestation. `gh attestation verify` checks it

### Changed

- With several expedition files, the tool asks once per session, not each time it shows the menu
- `run.sh` installs the Python package into a private `.venv` folder. It works on Debian and Ubuntu, where the old way failed. A missing `venv` module or an old Python gives the exact next step
- The start stops with a clear message when no DNS server answers. It asks 8.8.8.8 and then 1.1.1.1. The old fixed server addresses no longer worked and are gone
- A file that is not JSON, or has no whole number `SeasonId`, is refused with the reason
- The README has new steps for Windows, Linux and Steam Deck. The warnings come before the steps

### Removed

- Support for Python 3.10. Version 3.11 or newer is necessary to run from source or with `run.sh`
- The `pip install .` instructions for Linux. Use `./run.sh`

### Fixed

- Install and uninstall keep the permissions, the owner and all other lines of the hosts file. On Linux, 1.1.1 and 1.1.2 made `/etc/hosts` readable only for root. Install, run and uninstall repair this
- Uninstall no longer deletes your own hosts entries when a marker line is damaged. The tool changes nothing and names the problem
- Uninstall checks the result, and reports an error if a redirect remains
- A locked, read-only or missing hosts file gives a message, not a crash
- The proxy answers `/season` with your expedition also when the real server is down, slow or returns an error. The login still needs the real server
- The proxy handles compressed login answers, requests that arrive together, and answers without a length
- A failed start leaves nothing behind, and the next start works without a restart of the tool

### Security

- The temporary root certificate is valid only for the four game servers, and its key is not kept after the start
- The root certificate is removed when you press Enter or Ctrl+C, close the window or end the program with a signal. If the removal fails, the tool shows the command that removes it. An uninstall and the next run of the proxy remove a certificate that a crash or a Windows shutdown left
- The tool window no longer shows the part of an address after `?`, which can hold private data
- The proxy ignores DNS answers that do not match its question
- Environment variables of OpenSSL, for example `SSL_CERT_FILE`, no longer change what the program trusts

## [1.1.2] - 2026-12-30

### Security

- Require `cryptography` 49 or newer. Earlier versions have three high-severity advisories: GHSA-r6ph-v2qm-q3c2, GHSA-537c-gmf6-5ccf and GHSA-jwv3-5hgf-82ww

### Added

- Tests that generate the certificates and complete a TLS handshake with them
- Weekly dependency updates through Dependabot

### Changed

- The Windows build, `run.sh` and the README install `cryptography` from `requirements.txt`, so all of them use the same version range

## [1.1.1] - 2026-03-15

### Added

- Security transparency section in the README for Windows users (unsigned exe, CA certificate, hosts file, administrator rights, antivirus)
- Disclaimer and table of contents in the README
- Architecture diagrams
- Test suite with 30 tests covering DNS resolution, hosts file management, proxy HTTP parsing, and response modification
- CI workflow (GitHub Actions) running pytest and ruff on Python 3.10/3.11/3.12
- `CONTRIBUTING.md` with development setup and PR guidelines
- `SECURITY.md` with vulnerability reporting process and security scope
- `CODE_OF_CONDUCT.md` (Contributor Covenant v2.1)
- GitHub issue templates (bug report, feature request) and pull request template
- Ruff linting and pytest configuration in `pyproject.toml`
- Dev dependencies (`pytest`, `ruff`) as optional `[dev]` extras
- README badges (license, CI status, latest release)

### Security

- Proxy now binds to `127.0.0.1` instead of `0.0.0.0` — no longer reachable from other machines on the network
- Added connection limits (max 32 concurrent) and body size caps (64 KB headers, 10 MB body) to prevent resource exhaustion
- Windows system commands (`certutil`, `ipconfig`) now use absolute paths to System32, preventing DLL/exe search-order hijacking
- Hosts file writes are now atomic (temp file + rename) to prevent corruption from interrupted writes or concurrent edits
- `run.sh` no longer runs `pip` as root or passes `-E` to sudo, preventing environment-based package source hijacking

### Changed

- Certificate validity set to 48 hours for the CA, the server certificate and the CRL. In 1.1.0, the CA was valid for 24 hours and the server certificate for 365 days
- Pinned `cryptography` dependency to `>=42,<45` (was unpinned)
- Added type hints to all functions missing return annotations
- Fixed lint issues (semicolons, line length, ambiguous variable names, unused imports, unsorted imports)
- Linux release tarball now includes `pyproject.toml` and `run.sh`
- Added `authors`, `urls`, and `classifiers` to `pyproject.toml`
- Expanded `.gitignore` with OS files, IDE directories, and virtual environments

## [1.1.0] - 2026-03-15

### Added

- Windows CA certificate installation into Trusted Root store via `certutil` for SChannel compatibility
- Self-test/verification on startup to confirm DNS redirects and TLS handshake

### Changed

- License changed from MIT to AGPL-3.0

## [1.0.0] - 2026-03-14

### Added

- Local HTTPS reverse proxy for intercepting NMS expedition/season data
- Hosts file management (install/uninstall) with sentinel markers
- Direct DNS resolution bypassing the system resolver (avoids hosts file loop)
- Ephemeral CA and server certificate generation (in-memory keys)
- Linux/Steam Deck support: works with Proton/Wine without CA installation
- Interactive text-based menu (install, run, uninstall, exit)
- Multiple expedition JSON file selection
- Full multiplayer support (Steam P2P networking is unaffected)
- GitHub Actions release workflow (Windows `.exe` via PyInstaller, Linux tarball)
- `run.sh` convenience script for Linux with dependency auto-install

[Unreleased]: https://github.com/BonzTM/nms-expeditions-online/compare/2.0.0-rc.1...HEAD
[2.0.0-rc.1]: https://github.com/BonzTM/nms-expeditions-online/compare/1.1.3...2.0.0-rc.1
[1.1.3]: https://github.com/BonzTM/nms-expeditions-online/compare/1.1.2...1.1.3
[1.1.2]: https://github.com/BonzTM/nms-expeditions-online/compare/1.1.1...1.1.2
[1.1.1]: https://github.com/BonzTM/nms-expeditions-online/compare/1.1.0...1.1.1
[1.1.0]: https://github.com/BonzTM/nms-expeditions-online/compare/1.0.0...1.1.0
[1.0.0]: https://github.com/BonzTM/nms-expeditions-online/releases/tag/1.0.0
