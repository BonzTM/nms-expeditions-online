# Contributing to NMS Expeditions Online

Thank you for your help. Bug reports from players are as useful as code.

## Report a Bug or Suggest a Feature

- Use the [issue forms](https://github.com/BonzTM/nms-expeditions-online/issues/new/choose).
- Remove private data from logs before you post them.
- For a security problem, follow [SECURITY.md](SECURITY.md). Do not open a public issue.

## Set Up

You need Git, `make`, [uv](https://docs.astral.sh/uv/) 0.14 and [Go](https://go.dev/dl/) 1.27.5. The runtime check also needs Docker.

The repository has two programs until 2.0.0: Python in `nms_expeditions_online`, which is the released one, and its port to Go in `cmd` and `internal`. A change of behavior must keep both correct.

```bash
git clone https://github.com/BonzTM/nms-expeditions-online.git
cd nms-expeditions-online
make sync
```

## Check Your Change

> [!WARNING]
> The program changes `/etc/hosts` and, on Windows, the certificate store. Do not start it to test your change on a computer where this is a problem. Tests must never touch the real files or the real game servers.

```bash
make verify           # the gate: all static checks and tests
make verify-runtime   # drives the real program in a container without a network, on Linux
make go-verify-runtime   # the same for the Go program
```

Run `make verify` for each change. Run `make verify-runtime` too when you change what the program does.

## Send a Pull Request

1. Create a branch from `main`. Use a prefix such as `feature/`, `fix/`, `chore/` or `docs/`.
2. Keep to one feature or fix.
3. Add a test that fails without your change.
4. Update the README and the `[Unreleased]` section of [CHANGELOG.md](CHANGELOG.md) when a player can notice the change.
5. Use a [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) title, for example `fix: keep the hosts file readable`.
6. Open the pull request against `main` and complete the form.

You do not need the game to contribute. Say in the pull request what you did not test.

## Code

- Follow the style of the code around your change. Use type hints.
- Do not add a dependency without a reason in the pull request. This program runs as root.
- [AGENTS.md](AGENTS.md) lists rules that the code does not show.

## Make a Release (Maintainer)

The first number of the tag selects the program: `1.x.y` is Python. `2.x.y` is Go, and `2.x.y-rc.z` is a prerelease of it.

1. For `1.x.y`, set the version in `pyproject.toml` and run `make lock`. The Go program takes its version from the tag.
2. Move the `[Unreleased]` entries of `CHANGELOG.md` to the new version, keep the empty heading, and update the links at the end.
3. Copy `docs/release-notes/TEMPLATE.md` to `docs/release-notes/<version>.md` and complete it.
4. Merge to `main` after CI is green.
5. Run `scripts/check-release.sh <version>`. Then push a tag that is equal to the version, for example `1.1.3`. The workflow tests, builds and publishes the release.

### When a Job Fails

A tag starts the checks of both programs, so until 2.0.0 a red job of one program also stops a release of the other one. Nothing is public yet at this point.

1. Read the log. If the reason is outside the project, for example a download, select **Re-run failed jobs** in GitHub. The release then continues.
2. If a program is wrong, fix it on `main`, or revert the change that broke it. Then use the next version number. Do not move a tag.
3. If a fix of 1.1.x cannot wait for a repair of the Go program, create a branch from the tag of the last 1.1.x release. Fix, test and tag it there. A tag uses the workflow of its own commit, and up to 1.1.3 this workflow knows only the Python program. After 2.0.0, copy `scripts/publish-release.sh` and the job `publish` of `release.yml` to this branch first. Without it, the 1.1.x release would become the latest one.

## License

Your contributions are licensed under the [AGPL-3.0 License](LICENSE).
