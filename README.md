<p align="center">
  <img src="assets/brand/pail-icon.svg" width="80" height="80" alt="">
</p>

<h1 align="center">Pail</h1>

<p align="center">
  A desktop client for Amazon S3, Cloudflare R2, MinIO and other S3-compatible storage.<br>
  Windows, macOS and Linux. Free and open source.
</p>

<p align="center">
  <a href="https://pail.download">Website</a> ·
  <a href="https://github.com/DejavuMoe/Pail/releases/latest">Download</a> ·
  <a href="https://pail.download/docs/">Documentation</a> ·
  <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <a href="https://awesomemygo.dev/apps/pail"><img src="https://awesomemygo.dev/badge.svg" width="200" height="28" alt="Listed on Awesome MyGo"></a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/main-dark-en.webp">
  <img src="docs/images/main-light-en.webp" alt="The Pail main window: bucket list, object table and inspector">
</picture>

## Features

- **Accounts.** Access keys, AWS profiles (including `aws login` and SSO sessions), the default credential chain, AssumeRole or anonymous access. A custom endpoint, region and path-style addressing for other services, with a connection test. For a key that may not list buckets, name the buckets yourself, each with the folder the key may use. One proxy (HTTP, HTTPS or SOCKS5) for all accounts, or a proxy of an account's own. Requester pays buckets. Share the settings of an account as a `pail://` setup link; the recipient adds their own keys.
- **Browsing.** A sortable, multi-select object table that pages by itself, with breadcrumbs, filter, flat view and inspector. Copy keys, URIs and presigned URLs. Folder sizes on request.
- **Transfers.** Upload and download files, folders, versions and whole buckets, or drag files into the window. Separate queues with progress, speed, pause, resume, cancel and retry; unfinished transfers come back paused after a restart. Upload and download speed limits. Copy and move between accounts. Five policies for files that already exist. Large files go up in parts with checksums; downloads replace the target only after they are verified.
- **Object properties.** Headers, metadata, tags, ACL, storage class and server-side encryption (SSE-S3, SSE-KMS, SSE-C) for one object or a selection.
- **Archives.** Restore objects from S3 Glacier Flexible Retrieval or Deep Archive for a number of days.
- **Versions.** List versions and delete markers, download or restore older versions, undelete keys, and permanently delete only the versions you select.
- **Buckets.** Create, empty, delete, and copy or move the contents. Edit 14 bucket settings as a form or JSON. List and abort incomplete multipart uploads. Give a bucket an alias.
- **Sync jobs.** Upload, download or mirror a folder. Compare by size and time, size, or checksum; exclude files by pattern; review the plan first.
- **Upload rules.** Match a bucket and key pattern to set headers, storage class and encryption, or to compress with GZIP, ZIP or AES-256 ZIP.
- **Links.** Presigned GET and PUT URLs with an expiry, for one version or many objects. An optional CDN domain per account. CloudFront invalidations, and enabling or disabling distributions, for AWS accounts.
- **Interface.** Command palette (`Ctrl+K`, `⌘K` on macOS), keyboard shortcuts, English and Simplified Chinese, light and dark themes.

## Install

Download the file for your system from the [latest release](https://github.com/DejavuMoe/Pail/releases/latest). The files of the latest release are also on [pail.download](https://pail.download/download/).

| System | Download |
| --- | --- |
| Windows | `Pail-v<version>-windows-<arch>-setup.exe`, an installer, or the `.zip` archive |
| macOS | `Pail-v<version>-darwin-<arch>.dmg`, a disk image, or the `.zip` archive |
| Linux | `Pail-v<version>-linux-<arch>.tar.gz` with `install.sh`, or the `.deb` or `.rpm` package |
| Linux, command line only | `Pail-v<version>-linux-<arch>-cli.tar.gz` |

`<arch>` is `amd64` for x64 and Intel processors, and `arm64` for Arm processors and Apple silicon. macOS 11 or later is needed. There are no 32-bit builds.

Every download holds one program with two entry points, `pail-desktop` and `pail`. On macOS the desktop app is `Pail.app`, and `pail` is inside it at `Pail.app/Contents/MacOS/pail`. The Linux command-line-only archive holds `pail` alone. The [install guide](docs/guide/install.md) covers each download, the `pail` command and uninstalling.

### Check the download

Compare the SHA-256 hash of your download with its line in `SHA256SUMS` from the same release:

```sh
sha256sum Pail-v0.9.3-linux-amd64.tar.gz           # Linux
shasum -a 256 Pail-v0.9.3-darwin-arm64.dmg         # macOS
Get-FileHash Pail-v0.9.3-windows-amd64-setup.exe   # Windows PowerShell
```

### Windows

Run the installer; it needs no administrator rights. It installs Pail for your user, adds it to the Start menu and to **Settings › Apps**, and puts the `pail` command on your `PATH`. The programs are not signed: if SmartScreen says "Windows protected your PC", choose **More info**, then **Run anyway**.

### macOS

Open the disk image and drag `Pail.app` to Applications. The app is not signed or notarized, so macOS refuses to open a downloaded copy until you clear its quarantine flag once:

```sh
xattr -dr com.apple.quarantine /Applications/Pail.app
```

**Settings › Appearance › pail command** in Pail adds `pail` to `/usr/local/bin`.

### Linux

The desktop app needs GTK 4.14 or later (Ubuntu 24.04+, Debian 13+, Fedora 40+, or Arch Linux).

Unpack the archive and run `./install.sh` in the unpacked folder. It copies Pail to `~/.local/share/pail`, links `pail-desktop` and `pail` into `~/.local/bin`, adds Pail to your applications, and makes Pail open `pail://` setup links.

The `.deb` and `.rpm` packages install Pail for every user in `/opt/pail` instead, and your package manager removes it. A copy installed from a package does not update itself.

### Updates

In **Settings › Updates**, **Check now** looks for a new version, and Pail can also check daily or weekly. Downloading and restarting wait for your click. An update replaces the desktop app and `pail` together; `pail update` does the same from a terminal. Pail installs only files signed with the Pail release key.

## Quick start

1. Start `pail-desktop`. Open the account menu at the top of the sidebar and add an account. For a self-hosted or third-party service, enter:
   - the endpoint, such as `https://s3.example.com`, and the region, such as `us-east-1`;
   - the access key ID and secret access key;
   - **Path-style addressing**: on for MinIO and most self-hosted gateways, off for AWS;
   - optionally a **CDN URL**, such as `https://cdn.example.com`.

   Choose **Test connection**, then save. The secret key is stored in the system keychain.
2. Pick a bucket in the sidebar. Drag files into the window to upload them; select objects and choose **Download** to save them.

`pail-desktop` also accepts these flags:

| Flag | Effect |
| --- | --- |
| `--config-dir` | Use another configuration directory. |
| `--theme` | `system`, `light` or `dark`. |
| `--size` | Initial window size, such as `1280x800`. |
| `--tool` | Open a tool at start: `sync`, `cloudfront`, `rules`, `mime`, `multipart` or `settings`. |
| `--version` | Print the version and exit. |

## Command line

`pail` uses the accounts, saved sync jobs and settings of the desktop app. Add an account with `pail account add`, which asks for the secret access key without echo, or in the desktop app.

```sh
pail account add backup --endpoint https://s3.example.com --region us-east-1 --path-style --access-key-id AKIAEXAMPLE
pail accounts
pail ls s3://my-bucket/photos/ -r
pail cp ./dist s3://my-bucket/site/ -r --conflict newer
pail sync ./photos s3://my-bucket/photos/ --dry-run
pail presign s3://my-bucket/report.pdf --expires 1h
pail cat s3://my-bucket/notes.txt
```

Every command, its flags, JSON output and exit codes are in the [command-line reference](docs/cli.md).

## Data and privacy

- **Configuration** is the `Pail` folder in your user configuration directory (`%AppData%\Pail`, `~/Library/Application Support/Pail` or `~/.config/Pail`), or the directory you pass with `--config-dir`. It holds settings, accounts, sync jobs, upload rules, the transfers left unfinished at the last quit and the names of stored secrets.
- **Secrets** (secret access keys, session tokens, proxy passwords) go to the system keychain under the name `Pail`. Without a keychain, use the encrypted vault in **Settings › Security**.
- **Logs** are off by default. When on, `logs/pail.log` leaves out URL query strings, Authorization headers, signatures and known secrets. Passwords typed by hand are recognised only by their label, so read a log before you share it.
- **Network:** Pail connects only to the endpoints of your accounts, through the proxy from **Settings › Network**, an account's own proxy, or `HTTP_PROXY` and `HTTPS_PROXY`. It has no telemetry. It checks for updates only when you click **Check now**, run `pail update`, or choose a daily or weekly check; the check reads a small file from GitHub or pail.download.

## Supported platforms and services

- Desktop app: Windows, Linux and macOS (Apple silicon and Intel).
- Services: Amazon S3, Cloudflare R2, Wasabi, MinIO, VersityGW and other services that offer the S3 API.

Known limitations are listed in the [changelog](CHANGELOG.md).

## Build from source

You need Go 1.27.5. No C compiler is required.

```sh
go build -o build/ ./cmd/pail-desktop ./cmd/pail
```

Tests and release packaging are described in [CONTRIBUTING.md](CONTRIBUTING.md).

## License

Pail is released under the [MIT License](LICENSE). It bundles [Lucide](https://lucide.dev) icons (ISC License) and the Inter font (SIL Open Font License 1.1).

Amazon S3 is a trademark of Amazon.com, Inc. Pail is not affiliated with, endorsed by or sponsored by AWS.
