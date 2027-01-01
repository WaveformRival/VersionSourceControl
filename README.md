# AVCS · ArchViz Version Control System

**Self-hosted version control for Unreal Engine teams working with large binary assets.**

[Get started](docs/getting-started.md) · [Build from source](#build-from-source) · [Contribute](CONTRIBUTING.md) · [Release notes](CHANGELOG.md) · [Русский](README.ru.md)

When two artists edit the same Unreal map, merging their work can mean rebuilding part of the scene by hand. AVCS lets an artist check out the map in Unreal Editor, see who holds each lock, and submit related assets together. The studio runs the server and keeps the project history on its own storage.

![AVCS Desktop Changes tab with seven staircase and material files selected and a lighting asset left out](docs/images/changes.png)

*AVCS Desktop with sample data. Seven files go into the staircase update. The lighting study stays local.*

## A day in the editor

1. **Get the latest files.** Open the working copy in AVCS Desktop and review the Incoming tab before syncing.
2. **Check out an asset.** In Unreal Editor, choose **Revision Control → Check Out**. Teammates can see who holds the lock before starting overlapping work.
3. **Submit a change.** Choose **Submit Content** in the editor or select files in Desktop and click **Send**. Keep the locks if you plan to continue editing.
4. **Review history.** Look up a file to see who changed it, when, and which other files went into the same commit.

<details>
<summary>See how the team tracks locks in AVCS Desktop</summary>

![Locks tab showing asset paths, owners, workstations, branches and comments](docs/images/locks.png)

*Sample workspace. Mia can release her own locks and see that Alex is working on the terrace.*

</details>

## How the pieces fit together

The desktop client and the editor plugin share one local agent. It watches the working copy and splits files into chunks so the server can reuse data it already has across revisions.

| Component | Responsibility | Platform |
| --- | --- | --- |
| [Server](cmd/avcs-server) | Stores revisions and chunks, manages access and file locks | Linux x64 or Windows Server 2019+ x64 |
| [Agent](internal/agent) | Tracks local changes and transfers files | Windows 10/11 x64 |
| [Desktop](desktop) | Manages working copies, commits, history and administration | Windows 10/11 x64 |
| [Editor plugin](ueplugin/AVCSSourceControl) | Connects Unreal Editor's Revision Control menu to the agent | Unreal Engine on Windows |

**Development status** · AVCS is in pre-release testing. The team has built the plugin for UE 5.5–5.7. UE 5.8 verification, multi-machine acceptance tests and the 48-hour soak test are still pending. Use a copy of your project for evaluation.

## Build from source

For a first build on Windows, install Git, Go 1.27.x and Task v3. Run these commands in PowerShell.

```powershell
git clone https://github.com/WaveformRival/VersionSourceControl.git
cd VersionSourceControl
task build:server
.\dist\avcs-server.exe version
task build:agent
```

The server task builds Windows and Linux x64 binaries in `dist/`. A development build reports `avcs-server 0.0.0-dev`. The agent runs in the background and has no console window.

See the [setup guide](docs/getting-started.md) for the desktop client, editor plugin and a two-user test. The [contributor guide](CONTRIBUTING.md) covers tests and pull requests.

## Documentation

- [Getting started](docs/getting-started.md) · Build the client and try a checkout with a teammate.
- [User guide](docs/user/user-guide.md) and [server administration](docs/user/admin-guide.md) · Detailed instructions in Russian.
- [Architecture](docs/plan/01-architecture.md), [engineering decisions](docs/plan/DECISIONS.md) and [test results](docs/plan/PROGRESS.md) · Engineering notes in Russian.

## Licensing

Copyright © AVCS. The [Unreal Editor plugin](ueplugin/AVCSSourceControl/LICENSE.txt) uses the MIT license. The rest of the AVCS code uses [GNU GPL version 3 only](LICENSE.txt) (`GPL-3.0-only`). Third-party components retain their own licenses. The client installer includes `ThirdPartyNotices.txt`.
