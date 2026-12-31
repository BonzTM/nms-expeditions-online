# 0002. Port to Go and release 2.0.0

- **Status:** in progress
- **Owner:** BonzTM
- **Criteria approved by, on:** the owner delegated the criteria on 2026-12-31. The decision to port is [decision 0001](../decisions/0001-port-to-go.md)
- **Depends on:** the release of 1.1.3, [spec 0001](0001-release-1-1-3.md). "0001" below means that spec

## Problem

The Linux player needs Python 3.11 or newer, the `venv` module and a download of packages before the first start. `cryptography` is the only runtime package. Its advisories forced release 1.1.2. The owner maintains Go projects, and this is a Python one.

## Outcome

A player downloads one file for Windows, or one archive for Linux, and starts it. Nothing else is installed. Menu, prompts, file names and behavior are those of 1.1.3.

## Acceptance criteria

AC-1 to AC-19 and AC-21 to AC-23 of 0001 apply to the Go program without a change. AC-24 and AC-25 replace AC-20. The numbers continue, so each number has one meaning.

| ID | Given | When | Then |
|---|---|---|---|
| AC-24 | Debian 12, Debian 13, Ubuntu 24.04 and Arch, x86-64, with no network and no `python3` | the player extracts the archive and runs `./run.sh` from another directory | the menu appears. A relative expedition path as the first argument is read from the directory of the player. Without `sudo`, a message gives the next step |
| AC-25 | the two published files | they are inspected | the Linux file is x86-64 and has no program interpreter. The Windows file is x86-64 and imports only DLLs of Windows |
| AC-26 | the published exe | a player starts it by double-click, or a process without administrator rights bypasses the manifest | Windows asks for elevation. The bypass ends with exit code 1, and hosts file and certificate store are unchanged |
| AC-27 | a request and a response with names in mixed case, a repeated name and an unsorted order | they pass the proxy without interception | both sides receive the header lines byte for byte. Two exceptions: an answer without a length gets a `Content-Length`, and an answer with length and chunked loses the length |
| AC-28 | a request with two lengths, length and chunked together, another transfer coding, a folded line, a bare CR or LF, a NUL, a second or foreign `Host`, or a head over 64 KiB | it arrives | the client gets 400, or 413 for the size. The connection closes, and the upstream sees no connection. A valid request on a new connection still works |
| AC-29 | an answer to `/Steam` with large integers, `1.10`, `1e2` and escaped names | it is patched | the six season fields have the values of the expedition, and every other byte of the decoded body is unchanged. `/season` returns the text of the file without the BOM and the white space between tokens |
| AC-30 | a block that 1.1.3 installed, and a CA that a killed 1.1.3 left | the Go program uninstalls or starts | block and CA are gone, and every other line and certificate is still there. The reverse also works: 1.1.3 cleans up after the Go program. The CA part is for Windows only |
| AC-31 | a Linux system without a CA bundle | the player selects Run | the start stops before it changes anything, and the message names the package `ca-certificates` |
| AC-32 | the tag `2.0.0-rc.1` | the release runs | Before anything is public, the driver passes on the built files. GitHub shows a prerelease. `releases/latest` still gives 1.1.x. `gh attestation verify` accepts both files. `-version` prints the version of the tag. A second build of the tag gives equal SHA-256 sums |
| AC-33 | a published release candidate | the owner plays one session on Windows and one through Proton | the expedition starts, discovery connects, and another player is visible. Only then does `2.0.0` exist |
| AC-34 | the release 2.0.0 | someone reads the repository and the releases page | the Python program, its tests, `pyproject.toml`, `requirements.txt`, `uv.lock` and `build.py` are gone. The README names neither pip nor Python. The last 1.1.x release keeps its files, and the release notes give the way back |

### Proof

| Criteria | Proof |
|---|---|
| AC-1 to AC-19, AC-21 | the driver of 1.1.3 with only the program path changed. If the driver itself needs a change, that change is a separate pull request that also passes on 1.1.3. The number of checks for these criteria equals the run on 1.1.3, and none is skipped. It must fail on six Go builds with one planted defect each: hosts mode, header order, CA removal, `/season` status, busy port, upstream certificate |
| AC-24 | containers without network for all four systems. The check first proves that `python3` is absent |
| AC-25, AC-26 | a PE and ELF check of the **published** files. It fails on a build without the `.syso`. A start with `RunAsInvoker` and a standard token on Windows |
| AC-27 to AC-29 | driver checks that compare raw bytes at a fake upstream, a fuzz test of the head parser, and table tests. AC-27 must fail on a `net/http` proxy |
| AC-30 | both real programs in sequence, on Linux and Windows. A killed process, not a prepared file |
| AC-31 | `debian:12-slim`, which has no bundle. Control: the same image with the package |
| AC-32, AC-34 | the release run, the public URLs, and a search with a control term |
| AC-33 | a note of the owner with date, system and version. No automatic check can replace it |

## Non-goals

- New features, a new menu, a GUI, code signing, an automatic update.
- arm64, 32-bit or macOS files. The Python archive could run on arm64 Linux. The Go archive cannot.
- `go install` as a documented way to install.
- A traffic capture. AC-33 shows that the game works, not which header matters.

## Must not change

- The "Program contract" and "Must not change" of 0001. The CA name `NMS Expedition Proxy CA`, which AC-30 needs.
- The names `NMSExpeditionsOnline.exe`, `nms-expeditions-online-linux.tar.gz` and `./run.sh`.
- Python stays the released program until 2.0.0. A 1.1.x fix can be released during the port.

## Design

Go 1.27.5. "Shown" means an experiment on Linux on 2026-12-31. The sketches are not in the repository.

**1. HTTP: a small forwarder that keeps raw header lines.** `http.Server` canonicalizes names, and `http.Transport` writes them sorted. Shown: `user-agent, X-Zed, x-lower_Name` reached the upstream as `User-Agent, Content-Length, Accept, X-Lower_name, X-Zed`. That fails AC-11. The forwarder peeks at the head in a `bufio.Reader`, checks it and keeps its lines. `http.ReadRequest` and `http.ReadResponse` then read the same bytes and frame the body. So the standard library still decodes chunks, HEAD, 204 and 304. Shown: the 14 checks of the spike matrix pass, its 3 raw dumps show unchanged lines, 21 malformed requests are refused, and 13.6 million fuzz runs found no head where kept and consumed bytes differ. The sketch has 328 lines. The `net/http` spike has 139.

| Risk | Control |
|---|---|
| request smuggling | AC-28. One upstream connection for each request, never reused. Chunked bodies are decoded and written again, without extensions and trailers |
| memory, slow clients | head 64 KiB, body 10 MiB, 32 connections, a deadline for each read and write, at most 8 informational answers |
| answer with length and chunked | chunked wins and the length is removed, as RFC 9112 section 6.3 says |
| own code for a protocol | only the head is ours. The fuzz test stays in the gate with its seeds |

**2. DNS: a hand-written query.** Shown: `net.Resolver` with `PreferGo` and its own `Dial` returned 127.0.0.1 from the hosts file and never dialed. A final dot did not help. `x/net/dns/dnsmessage` works, but it adds a module for one question type. A connected UDP socket checks the source. The parser compares ID and question, and the program keeps reading after a wrong reply. Do not copy the parser of the spike: it accepted a wrong question, and it stops at the first wrong reply. All four names are asked in parallel, 5 seconds for each server, so the worst case is 10 seconds. `dnsmessage` can be the oracle in a test only if the owner accepts it in `go.mod`. The default is fixed test messages and a fuzz test.

**3. Certificates: `crypto/x509`.** It fills serial number, SKI and AKI. `CreateRevocationList` makes the empty CRL. Shown: Python 3.14 in strict mode accepts the chain for the four hosts, and `openssl verify -x509_strict` rejects `example.com`. Permitted DNS names alone still allow a certificate for an IP address. The CA therefore also excludes `0.0.0.0/0` and `::/0`. The CA key is a local variable of the function that signs.

**Windows store: the API in `golang.org/x/sys/windows`,** not `certutil`. 0001 excludes this for Python only. It needs no temporary file and no child process. `CertAddEncodedCertificateToStore` is not in x/sys, but `CertCreateCertificateContext` with `CertAddCertificateContextToStore` does the same. The program removes its own CA by SHA-1 thumbprint, and older ones by exact subject and issuer. Shown in Wine with a memory store: of two CAs with one name, only the chosen one was deleted. If the removal fails, the console shows `certutil -delstore Root <thumbprint>`.

**4. Windows**

- **Close and Ctrl+C:** `os/signal` is enough for these two. The Go runtime reports the close event as `SIGTERM` and holds the handler. It reports Ctrl+Break as Ctrl+C, but Ctrl+Break ends the program, as in 1.1.3. So the program calls `SetConsoleCtrlHandler` with a handler for Ctrl+Break only. Windows then allows 5 seconds. So the CA goes first, before the connections drain. The handbook template restores the default after the first signal. We do not, because a second Ctrl+C would leave the CA. Signals are caught before the CA is installed.
- **Manifest:** `goversioninfo`, pinned in `tools/go.mod`, writes the `.syso` from a checked-in XML file. `make gen-check` compares it. Shown: equal bytes in two runs. `llvm-cvtres` gave different bytes.
- **Elevation:** the manifest does it. The program only checks `Token.IsElevated` and exits with 1. The `ShellExecute` restart of 1.1.x goes away.
- **Port:** Go sets no `SO_REUSEADDR` on Windows. But the bind table of Microsoft says that a specific address succeeds after another program holds the wildcard address, also with `SO_EXCLUSIVEADDRUSE`. The start therefore first binds `0.0.0.0:443` exclusively without `listen`, closes it, and then binds `127.0.0.1:443` exclusively. An exclusive port can stay blocked while an old connection is open. So the stop closes all connections, and AC-17 tests a second start at once.
- **Hosts file:** the program writes into the existing file, so owner, DACL, streams and attributes stay. A rename would give the file the rights of the folder. The program would then have to copy them, and it needs a privilege to give a file to SYSTEM. `ReplaceFileW` keeps the DACL, but its documentation lists errors after which the hosts file is missing. A write that fails is undone. A file that another program holds or maps is tried again for 1.55 seconds. The price is that the change is not atomic. The write starts at the first different byte, and a new block always goes to the end. So a stop in the middle can leave a part of the block or repeated lines, and it can split a line that is longer than the removed block. If the lines after a removed block fill more than one page of the disk cache, a power loss can also lose some of them, because Windows chooses the order of the pages.
- **Trust:** since Go 1.27, `SSL_CERT_FILE` replaces the Windows store. `//go:debug x509sslcertoverrideplatform=0` keeps the store.

**5. JSON: `encoding/json/jsontext`,** stable in Go 1.27, where `json.RawMessage` is an alias of its `Value`. The decoder gives offsets, and the patch replaces only the value bytes. Shown for AC-29. Python writes `\u00e9` and `1.1`. Go keeps `é` and `1.10`. AC-33 covers this difference.

**6. Layout:** module `github.com/BonzTM/nms-expeditions-online`. Tags stay as they are, without a `v`: `2.0.0`. Go ignores such tags, so the module path needs no `/v2`. Nobody imports this module, and `go install` is a non-goal.

| Package | Owns |
|---|---|
| `cmd/nms-expeditions-online` | wiring, signals, elevation, exit code, manifest |
| `internal/core` | expedition, season patch, text of the hosts block. No I/O |
| `internal/hosts`, `internal/dns` | hosts file on disk, DNS query |
| `internal/identity`, `internal/truststore` | CA, certificate and CRL, Windows store |
| `internal/proxy` | message head, forwarding, interception, listeners |
| `internal/session` | order of start and stop, self-test |
| `internal/console` | menu, prompts, one reader of the standard input |

Packages know only `core`. `session` and `console` define the interfaces that they need, and `cmd` wires them. `depguard` and a probe enforce it. The only runtime module is `golang.org/x/sys`, for Windows files. The Linux file has none.

**7. Release:** one Linux job builds both files with `CGO_ENABLED=0 -trimpath -ldflags "-X main.version=<tag>"`. The jobs test these files, and the same bytes are attested and published. Shown: equal sums from two directories. The archive holds the binary, `run.sh`, README, `LICENSE` and the license texts of Go and x/sys. The texts are also a release file, for the exe. `run.sh` does not change the directory. It starts the binary beside it, with `sudo` when the user is not root. The handbook suggests GoReleaser for several platforms. We keep the workflow of 0001, because it already checks tag, files and order.

**Version 2.0.0, not 1.2.0.** The menu does not change, but `pip install .`, `python -m` and Linux on other processors stop working. A user who depends on them must notice it from the number.

## Open questions

| Question | Default without an answer |
|---|---|
| Does the driver leave with Python, if it is written in Python? | No. It is a test tool. The rewrite would remove the independent proof |
| Does the driver trust its fake server through `SSL_CERT_FILE`? | On Linux this works. On Windows it puts its test CA in the store of the disposable runner. That is a driver change under the rule above |
| Who tests the release candidate, and for how long? | the owner, AC-33, and 14 days without a blocking report |
| How long does 1.1.x get security fixes? | 90 days after 2.0.0, from the branch `release/1.1` |
| What if the game fails only with Go? | 2.0.0 waits. A capture then becomes necessary |
| Can the hosts file be replaced when it is a mount? | A rename fails with "busy". The program does what 1.1.3 does in the driver |

## Slices

Each slice is one pull request of at most about 400 written lines with its tests. Copied templates and generated files do not count. Until slice 12, no release contains Go, so `main` stays releasable as 1.1.x. Each slice keeps the Python gate and the driver on Python green. The check of each criterion is red first.

| # | Slice and owned paths | After | Proof |
|---|---|---|---|
| 1 | Scaffold: `go.mod`, `tools/`, `Makefile`, `project.mk`, linter, CI on Linux and Windows, `cmd/` with `-version`, manifest. The Python targets of the Makefile move to `project.mk` | 1.1.3 | `make verify`. AC-25 and the manifest check on built files, red without the `.syso` |
| 2 | `internal/core`: expedition and season patch | 1 | AC-7 and AC-29, table tests |
| 3 | `internal/core/hostsblock`: text of the hosts block, no I/O | 1 | the text rules of AC-1, AC-3 and AC-4. Fuzz: install and uninstall give the same bytes |
| 4 | `internal/hosts`: read, replace, mode, owner, symlink, DACL, DNS flush | 3 | AC-1, AC-2 and AC-5 on temporary files. The DACL on a Windows runner |
| 5 | `internal/dns` | 1 | AC-8 with a fake server that sends wrong replies first. Fuzz |
| 6 | `internal/identity` | 1 | AC-15 with Python strict mode and OpenSSL. DNS name and IP address refused |
| 7 | `internal/truststore` | 1 | add, find, remove and stale CA on a Windows runner. Control: another certificate stays |
| 8 | `internal/proxy`: message head and framing | 1 | AC-28, the framing cases of AC-11, fuzz |
| 9 | `internal/proxy`: forwarding, interception, listeners | 2, 8 | AC-9 to AC-14 and AC-27 against a fake TLS server |
| 10 | `internal/session`: start, stop, self-test, CRL server | 4 to 7, 9 | AC-16 to AC-18 and AC-31. A failure at each start step leaves nothing |
| 11 | `internal/console` and wiring. The Go program is complete | 10 | AC-6, AC-19, the whole driver on Linux, five of the six planted defects. The driver on Linux cannot see the CA removal |
| 12 | Windows proof and packages: `run.sh`, archive, licenses, release for `2.*` tags. `1.*` tags still build Python | 11 | AC-21, AC-24, AC-26 and AC-30. The driver on the exe, with console close. The planted defect of the CA removal |
| 13 | Release notes and a README section for the candidate, then the tag `2.0.0-rc.1`. The rest of the README still describes 1.1.x, because players download it | 12 | AC-32, then AC-33 |
| 14 | Branch `release/1.1`, removal of Python, all documents for 2.0.0, then the tag `2.0.0` | AC-33 | AC-23 and AC-34. The driver on the files of the release before it becomes public |

**In parallel:** slices 2, 3, 5, 6, 7 and 8 share no file and need only slice 1, which creates all package folders, linter rules and probes. Slice 4 can run beside 9. The rest is in sequence. One owner reviews, so about three at a time is useful. Slices 4, 7, 8, 10 and 12 are high risk and need a reviewer who did not write them.

**Rollback:** before slice 14, revert the slice. After it, the player uses the last 1.1.x release. AC-30 makes this safe without an uninstall. A 1.1.x fix comes from `release/1.1`.
