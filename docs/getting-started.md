# Try AVCS with two working copies

This walkthrough assumes Windows workstations, a separate test server and a disposable copy of an Unreal project. If your studio already runs AVCS, ask the administrator for the server URL, certificate fingerprint, login and repository name. Skip to [Connect the clients](#connect-the-clients) if the client is installed.

## Build the components you need

Start with the [source checkout](../README.md#build-from-source). Run Task commands from the repository root in PowerShell. The [Taskfile](../Taskfile.yml) sets `CGO_ENABLED=0`. Use the same `VER` value across server and client builds. The default is `0.0.0-dev`.

| Target | Additional requirements | Command | Output |
| --- | --- | --- | --- |
| Server binaries | Go 1.27.x and Task v3 | `task build:server` | `dist/avcs-server.exe` and `dist/avcs-server-linux-amd64` |
| Windows agent | Same as server | `task build:agent` | `dist/avcs-agent.exe` |
| Desktop | Node.js LTS 24+, npm and Wails CLI v3.1.0 as pinned in [desktop/go.mod](../desktop/go.mod) | `task desktop:build` | `desktop/bin/` |
| Editor plugin | Visual Studio 2022 with Game development with C++ and the matching Launcher engine | `task plugin:build UE=5.7` | `dist/ueplugin/UE_5.7/AVCSSourceControl/` |

To package the Windows client, install Inno Setup 6 and place the signed Microsoft Evergreen WebView2 bootstrapper at `installer/client/redist/MicrosoftEdgeWebview2Setup.exe`. For a test machine with only UE 5.7 installed, use a numeric test version for both builds. The installer task builds the client components and puts the installer in `dist/installer/`.

```powershell
task build:server VER=0.1.0
task installer VER=0.1.0 PLUGINS="5.7"
```

The default installer task targets all four engine versions from 5.5 through 5.8. The 5.8 build still needs verification.

## Prepare a test server

1. Put the Windows server executable and a copy of [the example configuration](../deploy/avcs-server.example.toml) in a new directory. Name the configuration `avcs-server.toml`.
2. Set `public_url` to the hostname clients will use, choose a fresh `data_dir` and configure `backup.dest`. Set any additional certificate names in `extra_sans` before initialization. The sample minimum client version is `1.0.0`. On this isolated test server, set `min_client_version = "0.1.0"` to match the example build. The version check requires three numbers, so the default `0.0.0-dev` is unsuitable for this test.
3. From that directory, initialize the new instance. Save the one-time administrator password privately and record the certificate fingerprint.

```powershell
.\avcs-server.exe init --admin-login admin --config .\avcs-server.toml
.\avcs-server.exe run --config .\avcs-server.toml
```

Leave the server running while testing. See the [administrator guide in Russian](user/admin-guide.md) for Windows service installation, Linux deployment and backups.

## Connect the clients

1. Install the client on each workstation and start AVCS Desktop. Both Desktop and the Unreal plugin need the local agent.
2. Enter the server URL. Compare the certificate fingerprint with the administrator's copy before trusting it. Sign in and replace the temporary password.
3. As administrator, create a test repository, add two users and grant them write access. Use separate accounts for the two working copies.
4. As the first user, select the repository and `main`, choose **Connect an existing project folder** and point it at your disposable copy. Review the file list and send the initial import.
5. As the second user, choose **Download the project into a new folder**. Select an empty directory and wait for the download to finish.
6. With Unreal Editor closed, open **Unreal** in Desktop and install the plugin for the matching engine version on each workstation. Reopen the project and choose **Revision Control → Connect to Revision Control → AVCS → Accept Settings**.

## Check that locking works

| Action | Expected result |
| --- | --- |
| User A checks out a lockable material in Unreal Editor. | Desktop shows the asset and its owner under **Locks**. |
| User B tries to check out the same asset. | User A retains the lock. User B cannot acquire it at the same time. |
| User A saves and submits the material with **Keep files checked out** cleared. | The new revision appears in history and the lock clears. |
| User B gets the update and checks out the material. | User B sees the new version and can now acquire the lock. |

If the result differs, include the failing step and component versions in a [bug report](../CONTRIBUTING.md#report-a-problem).
