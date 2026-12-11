# Install

Pail comes as an installer for Windows, a disk image for macOS, and an archive and packages for Linux. Each holds the desktop app and the pail command-line tool. This page covers choosing and checking a download, installing and removing Pail on each system, updates, and building from source.

## Choose a download

Download the file for your system from the [latest release](https://github.com/DejavuMoe/Pail/releases/latest). The files of the latest release are also on [pail.download](https://pail.download/download/).

| System | Download | What it is |
| --- | --- | --- |
| Windows | `Pail-v<version>-windows-<arch>-setup.exe` | Installer |
| Windows | `Pail-v<version>-windows-<arch>.zip` | Archive, no installer |
| macOS | `Pail-v<version>-darwin-<arch>.dmg` | Disk image |
| macOS | `Pail-v<version>-darwin-<arch>.zip` | Archive |
| Linux | `Pail-v<version>-linux-<arch>.tar.gz` | Archive with `install.sh`, for your user |
| Linux | `Pail-v<version>-linux-<arch>.deb` | Package for Debian and Ubuntu |
| Linux | `Pail-v<version>-linux-<arch>.rpm` | Package for Fedora, RHEL and openSUSE |
| Linux | `Pail-v<version>-linux-<arch>-cli.tar.gz` | The command-line tool alone |

`<arch>` is `amd64` for x64 and Intel processors, and `arm64` for Arm processors and Apple silicon. macOS 13 or later is needed. There are no 32-bit builds.

### What the archive holds

Each archive unpacks into a folder named `Pail`. On Linux:

```text
Pail/
  pail-desktop    desktop app
  pail            command-line tool
  install.sh      installs Pail for your user
  pail.desktop    launcher entry
  pail.png        icon
  .mygo-files     list of the files, used by updates
  LICENSE
```

The Windows archives hold `pail-desktop.exe`, `pail.exe`, `.mygo-files` and the license. The macOS archives and disk images hold `Pail.app`; the command-line tool is `Pail.app/Contents/MacOS/pail`.

`pail` starts the desktop program next to it in command-line mode, so keep the two files together. The command-line tool in `-cli.tar.gz` is a program of its own.

## Check the download

Each release has a `SHA256SUMS` file with one line per file. Compute the SHA-256 hash of your download and compare it with its line:

```sh
sha256sum Pail-v0.9.3-linux-amd64.tar.gz           # Linux
shasum -a 256 Pail-v0.9.3-darwin-arm64.dmg         # macOS
Get-FileHash Pail-v0.9.3-windows-amd64-setup.exe   # Windows PowerShell
```

On Linux, with `SHA256SUMS` in the same folder as the download, `sha256sum` can do the comparison and print `OK`:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

`Get-FileHash` prints the hash in capital letters; the comparison does not depend on case.

## Windows

Run the installer. The programs are not signed: if SmartScreen says "Windows protected your PC", choose **More info**, then **Run anyway**.

The installer needs no administrator rights. It installs Pail for your user in `%LOCALAPPDATA%\Programs\Pail`, adds Pail to the Start menu and to **Settings › Apps**, puts the `pail` command on your `PATH`, and makes Pail open `pail://` setup links. Running a newer installer replaces the installed copy.

To use Pail without installing it, unpack the `.zip` archive into a folder you can write to, such as one under your user folder, so that Pail can update itself. Keep `pail-desktop.exe` and `pail.exe` together.

## macOS

Open the disk image and drag `Pail.app` to Applications. The app is not signed or notarized, so macOS refuses to open a downloaded copy until you clear its quarantine flag once:

```sh
xattr -dr com.apple.quarantine /Applications/Pail.app
```

The `.zip` archive holds the same `Pail.app`.

## Linux

The desktop app needs GTK 4.14 or later (Ubuntu 24.04+, Debian 13+, Fedora 40+, or Arch Linux). The system tray icon works out of the box over D-Bus StatusNotifierItem without extra tray libraries.

### Archive

Unpack the archive and run `install.sh` in the `Pail` folder:

```sh
./install.sh
```

It copies Pail to `~/.local/share/pail`, links `pail-desktop` and `pail` into `~/.local/bin`, adds Pail to your applications, and makes Pail open `pail://` setup links. Running it again from a newer archive replaces the installed copy. You can also start `./pail-desktop` from the unpacked folder without installing. A copy installed this way updates itself.

### Packages

The packages install Pail for every user in `/opt/pail`, with the commands `pail` and `pail-desktop` in `/usr/bin` and an entry in your applications:

```sh
sudo apt install ./Pail-v0.9.3-linux-amd64.deb     # Debian, Ubuntu
sudo dnf install ./Pail-v0.9.3-linux-amd64.rpm     # Fedora, RHEL
sudo zypper install ./Pail-v0.9.3-linux-amd64.rpm  # openSUSE
```

The packages are not signed; `zypper` asks before it installs one. A copy installed from a package does not update itself: install the package of the newer version.

### Command line only

For a server or a container, `Pail-v<version>-linux-<arch>-cli.tar.gz` holds `pail` as one static program that needs no libraries, so it also runs on Alpine Linux. Unpack it and put `pail` in a folder on your `PATH`:

```sh
tar -xzf Pail-v0.9.3-linux-amd64-cli.tar.gz pail
sudo install -m 755 pail /usr/local/bin/pail
```

This `pail` does not update itself. `pail update --check` says when a newer version is out; replace the program with the one from the newer archive.

## Use pail from a terminal

On Windows the installer puts `pail` on your `PATH`; open a new terminal after installing. With the `.zip` archive, add the folder that holds `pail.exe` to your `PATH`, or run it by its full path.

On macOS, open **Settings › Appearance** in Pail and click **Install** next to **pail command**. It links `/usr/local/bin/pail` to the tool inside the app, and macOS may ask for your password. You can make the link yourself:

```sh
sudo mkdir -p /usr/local/bin
sudo ln -sf /Applications/Pail.app/Contents/MacOS/pail /usr/local/bin/pail
```

On Linux, the packages put `pail` in `/usr/bin`, and `install.sh` puts it in `~/.local/bin`; if that folder is not on your `PATH`, the script says what to add.

The link and the `PATH` entry point to the installed copy, so they keep working after an update.

## Uninstall

| Installed with | Remove it with |
| --- | --- |
| Windows installer | **Settings › Apps › Installed apps › Pail › Uninstall**. It also takes `pail` off your `PATH`. |
| Windows archive | Delete the folder, and its entry in your `PATH` if you added one. |
| macOS | Move `Pail.app` to the Trash, and run `sudo rm /usr/local/bin/pail` if you installed the command. |
| Linux `install.sh` | Delete `~/.local/share/pail`, `~/.local/bin/pail`, `~/.local/bin/pail-desktop` and `~/.local/share/applications/pail.desktop`. |
| Linux package | `sudo apt remove pail`, `sudo dnf remove pail` or `sudo zypper remove pail`. |

Removing Pail leaves your accounts, settings and sync jobs in the configuration folder, and your secrets in the system keychain. [Data and security](privacy.md) says where they are and how to delete them.

## Desktop app flags

`pail-desktop` accepts these flags:

| Flag | Effect |
| --- | --- |
| `--config-dir` | Use another configuration directory. |
| `--theme` | `system`, `light` or `dark`. Default: the theme saved in Settings. |
| `--size` | Initial window size, such as `1280x800`. Default: `1440x900`. |
| `--tool` | Open a tool at start: `sync`, `cloudfront`, `rules`, `mime`, `multipart` or `settings`. |
| `--version` | Print the version and exit. |

For example, to try Pail with a separate, empty configuration:

```sh
pail-desktop --config-dir ~/pail-test --size 1280x800 --tool settings
```

`pail` takes `--config-dir` as well; see the [command-line reference](../cli.md#global-flags).

Pail draws its window with the graphics card. If the window draws wrongly, or you want Pail to use less memory, turn on **Software rendering** in **Settings › Appearance**; it takes effect the next time Pail starts.

## Update to a new version

Open **Settings › Updates** and click **Check now**. When a new version is available, **Download and install** downloads it, and **Restart** starts it. Pail does not restart while a transfer is running or queued. Paused transfers are saved and come back paused. An update replaces both the desktop app and the `pail` command-line tool; `pail update` does the same from a terminal. On Windows, a copy installed with the installer updates the same way, and **Settings › Apps** shows the new version.

**Check for updates** is **Manually** by default. **Daily** or **Weekly** checks the first time Pail starts on a new day or week, and only tells you when a new version is available; nothing is downloaded until you click.

**Download from** chooses GitHub or pail.download; if one cannot be reached, Pail uses the other. Pail installs only files signed with the Pail release key. When there is a delta update for your version, Pail downloads it instead of the whole release.

Pail cannot update itself when it was installed from a Linux package, runs from a folder it cannot write to or as an AppImage, or on macOS outside `Pail.app`. Then read the [changelog](../../CHANGELOG.md), and install the new package or download the new archive and replace the old files.

Accounts, settings and sync jobs live in the configuration folder, not next to the programs, so they stay; see [Data and security](privacy.md). Transfers that were unfinished when Pail quit come back paused.

## Build from source

You need Go 1.27.5. No C compiler is required.

```sh
go build -o build/ ./cmd/pail-desktop ./cmd/pail
```

This builds the desktop app and the command-line tool as two programs of their own.

A build from source does not update itself. Tests and release packaging are described in [CONTRIBUTING.md](https://github.com/DejavuMoe/Pail/blob/master/CONTRIBUTING.md).
