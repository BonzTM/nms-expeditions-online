# AGENTS.md

A local TLS proxy that lets a No Man's Sky player play an old expedition online. It runs as root or administrator on the computers of people who are not technical.

## Commands

```bash
make verify           # the gate. Run it before you say that a change is complete
make verify-runtime   # drives the shipped program in a container without a network
make go-verify-runtime   # the same for the Go program, which becomes 2.0.0
```

## Invariants

- Tests never touch the real hosts file or the real trust store. Do not run the program on a developer computer to try something. Use `make verify-runtime`.
- Tests send no traffic to the game servers or any `nomanssky.com` host. Use the fake DNS and TLS servers.
- Only the four hosts in the hosts block are redirected, decrypted and covered by the root certificate. The listener stays on loopback.
- Certificates of the real servers are always validated.
- The [program contract](specs/0001-release-1-1-3.md#program-contract) is stable: menu numbers, confirmation words, `Proxy is running!`, exit codes, marker lines and entries. The runtime driver and a later port depend on it.
- The program has no environment variable or hidden option that changes a path, host, port or check. It runs as root, so an override is a way to get root rights. Tests replace these values inside the test.
- No query string, header or body of the game traffic is printed or stored. The login request contains private data.
- The hosts file belongs to the user. Change only the lines between the markers. If the markers are damaged, change nothing.
- Documents for players use short sentences and plain words. Each claim must be true for the released version.

## Proof

- Before you plan or change behavior, read `platform/process/change-spec.md` and `platform/process/agent-verification.md` of the [coding handbook](https://github.com/BonzTM/coding-handbook) from its `main` branch. A local checkout can be on another branch, so read the published text: `git -C ~/git/coding-handbook fetch -q origin && git -C ~/git/coding-handbook show origin/main:platform/process/change-spec.md`. Without a checkout, use `https://raw.githubusercontent.com/BonzTM/coding-handbook/main/<path>`.
- Each page ends with a reading key. Maintainers put both keys and the handbook commit into the proof section of the pull request. No CI check enforces this, because outside contributors do not read the handbook.
- A green gate proves the code, not the program. For a change of behavior, also run `make verify-runtime`. Then drive the change itself.
- A change to the hosts file, the certificates, the proxy or the release workflow gets a review by someone who did not write it.
- List what you did not verify. A test with the real game is almost always in that list.
