# Install Digital Airspace Connector

Open [GitHub Releases](https://github.com/openutm/utm-adapter/releases) and expand **Assets** for the version your lab is using. Download one package for your platform and its matching `.sha256` file. GitHub's automatically generated source archives require a developer toolchain.

| Device | Package | Run it |
| --- | --- | --- |
| Mac with Apple Silicon or Intel | `utm-adapter-macos-universal.zip` | Extract the archive and open `utm-adapter.app`. The app is ad-hoc signed, so macOS or managed-device policy may require approval under **System Settings → Privacy & Security**. |
| Windows x64 | `utm-adapter-windows-amd64-installer.exe` or `utm-adapter-windows-amd64.zip` | Run the per-user installer, or extract and launch the portable executable. Both use Microsoft Edge WebView2 Runtime. The installer includes a bootstrapper. |
| Linux x64 | `utm-adapter-linux-amd64.AppImage` or `utm-adapter-linux-amd64.tar.gz` | Mark the AppImage executable and run it, or extract the archive and launch `utm-adapter`. Packages target Ubuntu 24.04 and need a desktop session, tray host and Secret Service provider. The archive needs GTK4 and WebKitGTK 6. |
| Android, Herelink controller or other platforms | No desktop package | Use a supported companion computer if your controller can forward telemetry. |

On Ubuntu 24.04, install the archive's runtime libraries with `sudo apt-get install libgtk-4-1 libwebkitgtk-6.0-4`. See the [compatibility matrix](../COMPATIBILITY.md) for package and hardware validation.

## Verify the download

Run the command in the folder containing both files. Use the filename you actually downloaded.

```sh
# macOS
shasum -a 256 -c utm-adapter-macos-universal.zip.sha256
# Linux
sha256sum -c utm-adapter-linux-amd64.AppImage.sha256
```

```powershell
$package = 'utm-adapter-windows-amd64-installer.exe'
$expected = ((Get-Content -Raw "${package}.sha256") -split '\s+')[0]
if ((Get-FileHash $package -Algorithm SHA256).Hash -ne $expected) {
    throw 'Download checksum mismatch'
}
```

## Get a preview build

If a release has no package for your platform, sign in to GitHub and open the [Desktop binaries workflow](https://github.com/openutm/utm-adapter/actions/workflows/desktop.yml). Select a run for the exact tag or commit you need. Under **Artifacts**, look for `utm-adapter-macos-universal`, `utm-adapter-windows-amd64` or `utm-adapter-linux-amd64`. Extract the outer GitHub artifact ZIP before verifying the package inside. Artifacts expire after 30 days. A maintainer can start an adapter-only preview build if your platform artifact is missing or expired.

Before a trial, confirm the app opens on the actual pilot computer, the ground station can supply a compatible MAVLink feed, and the connector can reach Flight Blender with the credentials provided by your administrator.
