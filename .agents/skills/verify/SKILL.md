---
name: verify
description: Prove a change to NMS Expeditions Online by starting the shipped program and using it as a player does, against fake game servers. Use before a commit that changes behavior, when asked to verify this project, or to reproduce a bug from a player's side. Unit tests alone are not this proof.
---

# Verify NMS Expeditions Online

`make verify` proves the code. This skill proves the program.

## Safety rules

- Never run the program on this computer to test it. It changes `/etc/hosts` and uses port 443. The Linux driver does this in containers.
- Never send a request to a `nomanssky.com` host. The drivers have fake DNS and game servers on the real addresses.
- Run `scripts/runtime/windows.py`, `upgrade_windows.py` and `isolation_windows.py` only on a computer that is thrown away, such as a CI runner. It changes the hosts file and the trust store.

## 1. Run the driver

It needs Docker. It takes less than one minute.

```bash
make package-linux
EVIDENCE_DIR="$(mktemp -d)" scripts/verify-runtime.sh dist/nms-expeditions-online-linux.tar.gz
```

Each line is `PASS`, `FAIL` or `SKIP`, the check, its evidence file and the reason. Exit 1 means that a check failed. Exit 2 means that nothing was proven.

- Some checks only: `--only 'AC-1[01] '`. The expression selects by name.
- Another program, for example a port to Go: `scripts/verify-runtime.sh bin/nms-expeditions-online -- sudo ./nms-expeditions-online`.
- The archive on a clean distribution: `scripts/verify-archive.sh dist/nms-expeditions-online-linux.tar.gz debian:13-slim`.
- The exe: the job `runtime-windows` of CI runs it. Read the artifact `evidence-windows`.

The Go program, which becomes 2.0.0, has the same driver and these checks of its own:

- `make go-verify-runtime` builds its archive in `dist/go` and runs the driver.
- The archive on a clean distribution, without Python and without a network: `scripts/verify-archive-go.sh dist/go/nms-expeditions-online-linux.tar.gz debian:13-slim`.
- A system without a list of certificate authorities, AC-31: `scripts/verify-no-bundle.sh dist/go/nms-expeditions-online-linux.tar.gz`.
- 1.1.3 and the Go program clean up after each other: `scripts/fetch-1.1.3.sh dist/1.1.3 nms-expeditions-online-linux.tar.gz`, then `scripts/verify-upgrade.sh dist/1.1.3/nms-expeditions-online-linux.tar.gz dist/go/nms-expeditions-online-linux.tar.gz`.
- The exe: the jobs `go-runtime-windows` and `go-upgrade-windows` of CI. Read the artifacts `evidence-go-windows` and `evidence-go-upgrade-windows`.

## 2. Drive the change itself

The driver does not know your change. Start an instance with `--keep`. It prints the commands for a request and a shell. Find the row of your change:

| Feature | How a player reaches it | What proves it | Checks |
|---|---|---|---|
| Install, uninstall | menu `1` and `y`, menu `3` and `uninstall` | the bytes, mode and owner of `/etc/hosts`, and `getent ahostsv4` as the user `player` | `checks_hosts.py`, AC-1 to AC-5 |
| Expedition file | a JSON file beside the program, or the first argument | the `SeasonId` in the answer of `/season` | `checks_hosts.py`, AC-6, AC-7 |
| DNS | menu `2` | the queries at the fake servers, and the address that gets the connection | `checks_wire.py`, AC-8 |
| Season and login | the game asks `/season` and `/Steam` | the body at the client | `checks_wire.py`, AC-9, AC-10 |
| All other traffic | the game asks any other path | the raw request at the fake game server | `checks_wire.py`, AC-11 to AC-14 |
| Start and stop | menu `2`, then Enter, Ctrl+C, a signal or a closed window | the listeners, the files that are left, the trust store on Windows | `checks_life.py`, `windows.py`, AC-15 to AC-19 |
| `run.sh` | `./run.sh` after the download | the log of sudo and the owner of each file | `scripts/verify-archive.sh`, AC-20 |
| `run.sh` of the Go program | the same | the menu without Python and network, and the expedition of a relative path | `scripts/verify-archive-go.sh`, AC-24 |
| Change between 1.1.3 and the Go program | start the other program after a crash | the hosts file and the trust store | `upgrade.py`, `upgrade_windows.py`, AC-30 |

- Read a result through a second path. The console of the program is not a proof.
- Drive one wrong input.
- A check that something is absent needs a control that finds it when it is there.

## 3. Compare with the base

For a bug fix, show the failure first. Build the archive in a second worktree on the base commit, and give it to the driver of this branch. When you add a check, break the program in a scratch copy and see the check fail.

A failure on the console text can mean that the program contract in `specs/0001-release-1-1-3.md` changed. Do not loosen the check. Report it.

## Report

Give a table with the claim, the check, the result on the base, the result on the change and the evidence file. End with "Not verified:" and the reasons. Write "none" if there are none.
