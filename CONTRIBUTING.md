# Contributing to AVCS

A reproducible bug report is especially useful when two working copies disagree about a file. Use a disposable project and describe what each user did in order.

## Report a problem

[Open an issue](https://github.com/WaveformRival/VersionSourceControl/issues/new) with the AVCS commit or build, operating system, and Unreal Engine version if relevant. Include the expected result, the actual result and the smallest sequence of steps that reproduces it.

For a lock or sync problem, include the branch, which user held the lock, and whether either client was offline. Replace real studio paths and names with examples. Keep credentials, private assets, diagnostic archives and sensitive security details out of public issues.

## Find the relevant code

| Area | Start here |
| --- | --- |
| Storage, permissions and server API | [internal/server](internal/server) |
| File watching, sync and working copies | [internal/agent](internal/agent) |
| Chunking, compression and path rules | [pkg/core](pkg/core) |
| Desktop UI and English strings | [React frontend](desktop/frontend/src) · [translations](desktop/frontend/src/i18n) |
| Unreal Editor integration | [C++ module](ueplugin/AVCSSourceControl/Source/AVCSSourceControl) |

## Prepare a change

1. Fork the repository, clone your fork and create a branch from `main`.
2. Follow the [build guide](docs/getting-started.md) for the component you are changing. Use a separate test workspace.
3. Add a regression test for a bug fix. When changing a UI string, update both `en.json` and `ru.json`.
4. Run the relevant checks below. Review `git diff` after formatting so unrelated edits stay out of the patch.
5. Open a pull request against `main`. Explain the user-visible change, how you tested it, and which checks you skipped. Include a screenshot for visual changes.

## Checks

Run from the repository root. The full lint check needs golangci-lint v2 and the frontend dependencies. Build Desktop once before running the full suite on a fresh checkout.

```powershell
go test ./pkg/core/...   # Focused tests for shared Go packages
task fmt                 # Formats Go and frontend sources in place
task lint                # Go, ESLint and TypeScript
task test                # Go tests in both modules
task desktop:test        # TypeScript and Vitest
task test:integration    # Windows integration tests
```

For editor changes, build with `task plugin:build UE=5.7` using the installed engine version. Try check-out, submit, sync and history in a test project. Report the versions you actually exercised. The [acceptance checklist](docs/user/acceptance-script.md) is in Russian.

## License boundaries

Keep code under `ueplugin/AVCSSourceControl/` compatible with its [MIT license](ueplugin/AVCSSourceControl/LICENSE.txt). The rest of AVCS is [GPL-3.0-only](LICENSE.txt). Keep engine source, local databases, private keys and build output out of pull requests.
