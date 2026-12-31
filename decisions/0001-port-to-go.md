# 0001. Port to Go

- **Status:** proposed
- **Date:** 2026-12-31
- **Owner:** BonzTM

## Context

NMS Expeditions Online changes the hosts file, puts a temporary root CA in the Windows store and runs a local TLS proxy. It is about 1,000 lines of Python with one runtime package, `cryptography`. Windows players get a PyInstaller exe. Linux players get the source, and `run.sh` installs the package.

The owner decided to port. These are the reasons:

- **Linux needs too much.** The player needs Python 3.11 or newer, `venv` and a network. Go gives one static file. A test binary started in containers of Debian 12 (slim), Debian 13, Ubuntu 24.04 and Arch without Python and network.
- **A third-party package decides when we release.** Advisories of `cryptography` forced 1.1.2. Go has TLS, X.509, CRL and JSON in its standard library.
- **One owner maintains it,** and already maintains Go projects with a handbook, a gate and release templates.

These are **not** reasons:

- **The defects in the hosts file and the lifecycle.** They are errors of logic. Python can fix them, and 1.1.3 does. A port can bring them back, and new ones with them.
- **Antivirus detection.** We have only anecdotes that PyInstaller files are flagged more often than Go files. We measured nothing. An unsigned exe that changes the hosts file and the root store can be flagged in any language.
- **Speed or size.** Nobody has complained. The exe of 1.1.2 has 13 MB. Go sketches had 8 to 12 MB.

**Open risk:** nobody has recorded the traffic of the game. We do not know whether the game or its server depends on the case or order of headers, or on the exact JSON text.

## Decision

We port the program to Go as one static binary for each of linux/amd64 and windows/amd64, and release it as 2.0.0 after a prerelease that the owner tested with the game.

- The standard library comes first. `golang.org/x/sys` is the only runtime module, and only Windows code imports it. Another one needs a new record.
- No cgo.
- The proxy keeps raw header lines in a small forwarder of our own. `net/http` changes case and order, so it cannot meet AC-11 of [spec 0001](../specs/0001-release-1-1-3.md). `net/http` still frames the bodies.
- The runtime driver of 1.1.3 decides whether the port behaves the same. It stays independent of the program.
- The design and the slices are in [spec 0002](../specs/0002-go-port.md).

## Consequences

- **Good:** The player installs nothing. Linux and Windows files come from one build and can be reproduced.
- **Good:** One runtime module instead of one package with its own native code. No virtual environment, no PyInstaller, no lock of Python versions.
- **Good:** The Windows API is available without a child process, for the store, the rights of the hosts file and the port.
- **Bad:** Advisories do not end. On 2026-12-31, OSV listed 59 from 2026 for the Go standard library, and 29 of them touch `crypto/tls`, `crypto/x509` or `net/http`. Not all reach this program. But the library is inside our file, so a fix that does reach it needs a release of ours. A system Python gets such fixes from the distribution.
- **Bad:** We own security-sensitive HTTP code. A mistake there is request smuggling or a broken game. Limits, one connection for each request and a fuzz test reduce the risk. They do not remove it.
- **Bad:** The port costs about 14 pull requests and gives the Windows player nothing new. It can break what works.
- **Bad:** Linux on arm64 and `pip install` stop working. A reader needs Go instead of Python to check the source, and can no longer read what the Linux archive runs. Attestation and equal build sums replace a part of that.
- **Bad:** For some weeks the repository has two programs and two gates.
- **Unchanged:** privacy, the four redirected hosts, and the trust that an administrator tool demands.
- **Review when:** the game fails only with the Go version, the project gets a maintainer who does not know Go, or a second runtime module becomes necessary.

## Alternatives

- **Stay in Python and use `http.server` and `http.client`.** This is the cheapest option, and 1.1.3 needs something like it anyway. A sketch passed the same 14 checks and kept header case and order. It lost because the Linux setup and the `cryptography` releases stay.
- **Stay in Python and ship a frozen Linux file.** The player needs no Python then. A test file had 18 MB. PyInstaller does not include the C library, so the build system sets the oldest Linux that works. The file contains Python, OpenSSL and `cryptography`, and each of them can force a release. It fixes the setup and makes the update problem larger.
- **Go with `net/http` and `ReverseProxy`.** Less code of our own, and tested by many users. It sorts and renames headers. We cannot show that this is harmless, so it lost. A traffic capture can reopen this choice.

## Migration

1.1.3 ships first and is the base. Python stays the released program until 2.0.0. The hosts block and the CA name do not change, so a player can go back to 1.1.x without an uninstall. The last 1.1.x release keeps its files, and the branch `release/1.1` can fix it.

## Proof and review

The decision is implemented when AC-24 to AC-34 of spec 0002 are met and `go list -m all` names only this module and `golang.org/x/sys`. The status becomes `accepted` in the pull request of the first slice.
