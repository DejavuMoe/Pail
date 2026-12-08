# 安装

Pail 在 Windows 上提供安装程序，在 macOS 上提供磁盘映像，在 Linux 上提供压缩包和软件包，里面都有桌面应用和命令行工具 pail。本页介绍如何选择和校验下载的文件、在各系统上安装和卸载 Pail、更新，以及从源码构建。

## 选择下载

从 [最新版本](https://github.com/DejavuMoe/Pail/releases/latest) 下载对应系统的文件。最新版本的文件在 [pail.download](https://pail.download/download/) 上也有。

| 系统 | 下载 | 说明 |
| --- | --- | --- |
| Windows | `Pail-v<version>-windows-<arch>-setup.exe` | 安装程序 |
| Windows | `Pail-v<version>-windows-<arch>.zip` | 压缩包，免安装 |
| macOS | `Pail-v<version>-darwin-<arch>.dmg` | 磁盘映像 |
| macOS | `Pail-v<version>-darwin-<arch>.zip` | 压缩包 |
| Linux | `Pail-v<version>-linux-<arch>.tar.gz` | 带 `install.sh` 的压缩包，为当前用户安装 |
| Linux | `Pail-v<version>-linux-<arch>.deb` | Debian 和 Ubuntu 的软件包 |
| Linux | `Pail-v<version>-linux-<arch>.rpm` | Fedora、RHEL 和 openSUSE 的软件包 |
| Linux | `Pail-v<version>-linux-<arch>-cli.tar.gz` | 只有命令行工具 |

`<arch>` 是 `amd64`（x64 和 Intel 处理器）或 `arm64`（Arm 处理器和 Apple 芯片）。需要 macOS 11 或更高版本。不提供 32 位版本。

### 压缩包里有什么

每个压缩包解压后是一个名为 `Pail` 的文件夹。以 Linux 为例：

```text
Pail/
  pail-desktop    桌面应用
  pail            命令行工具
  install.sh      为当前用户安装 Pail
  pail.desktop    启动器条目
  pail.png        图标
  .mygo-files     文件清单，更新时使用
  LICENSE
```

Windows 的压缩包里是 `pail-desktop.exe`、`pail.exe`、`.mygo-files` 和许可证。macOS 的压缩包和磁盘映像里是 `Pail.app`，命令行工具是 `Pail.app/Contents/MacOS/pail`。

`pail` 会以命令行模式启动旁边的桌面程序，所以这两个文件要放在一起。`-cli.tar.gz` 里的命令行工具是一个独立的程序。

## 校验下载

每个版本都有一个 `SHA256SUMS` 文件，每个文件占一行。计算下载文件的 SHA-256，与对应的那一行比较：

```sh
sha256sum Pail-v0.9.0-linux-amd64.tar.gz           # Linux
shasum -a 256 Pail-v0.9.0-darwin-arm64.dmg         # macOS
Get-FileHash Pail-v0.9.0-windows-amd64-setup.exe   # Windows PowerShell
```

在 Linux 上，把 `SHA256SUMS` 和下载的文件放在同一个文件夹里，`sha256sum` 可以直接比较，一致时输出 `OK`：

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

`Get-FileHash` 输出的是大写字母，比较时不区分大小写。

## Windows

运行安装程序。程序没有签名：如果 SmartScreen 提示“Windows 已保护你的电脑”，点击 **更多信息**，再点击 **仍要运行**。

安装程序不需要管理员权限。它把 Pail 安装到当前用户的 `%LOCALAPPDATA%\Programs\Pail`，加入开始菜单和 **设置 › 应用**，把 `pail` 命令加入 `PATH`，并让 `pail://` 配置链接由 Pail 打开。运行更新版本的安装程序会替换已安装的副本。

不想安装时，把 `.zip` 压缩包解压到一个你有写入权限的文件夹里，例如用户文件夹下的某个文件夹，Pail 才能自动更新。`pail-desktop.exe` 和 `pail.exe` 要放在一起。

## macOS

打开磁盘映像，把 `Pail.app` 拖到“应用程序”。应用没有签名和公证，清除一次隔离标记之前，macOS 会拒绝打开下载的副本：

```sh
xattr -dr com.apple.quarantine /Applications/Pail.app
```

`.zip` 压缩包里是同一个 `Pail.app`。

## Linux

桌面应用需要 GTK 4.14 或更高版本（Ubuntu 24.04+、Debian 13+、Fedora 40+ 或 Arch Linux）。系统托盘图标通过 D-Bus StatusNotifierItem 开箱即用，无需额外安装托盘库。

### 压缩包

解压后在 `Pail` 文件夹里运行 `install.sh`：

```sh
./install.sh
```

它把 Pail 复制到 `~/.local/share/pail`，在 `~/.local/bin` 里创建 `pail-desktop` 和 `pail` 的链接，把 Pail 加入应用列表，并让 `pail://` 配置链接由 Pail 打开。用更新的压缩包再运行一次，会替换已安装的副本。也可以不安装，直接在解压的文件夹里启动 `./pail-desktop`。这样安装的副本可以自动更新。

### 软件包

软件包把 Pail 安装到 `/opt/pail`，所有用户都能使用，`pail` 和 `pail-desktop` 命令在 `/usr/bin` 里，应用列表里也有 Pail：

```sh
sudo apt install ./Pail-v0.9.0-linux-amd64.deb     # Debian、Ubuntu
sudo dnf install ./Pail-v0.9.0-linux-amd64.rpm     # Fedora、RHEL
sudo zypper install ./Pail-v0.9.0-linux-amd64.rpm  # openSUSE
```

软件包没有签名，`zypper` 安装前会询问。从软件包安装的副本不会自动更新，需要安装新版本的软件包。

### 仅命令行

在服务器或容器里，可以用 `Pail-v<version>-linux-<arch>-cli.tar.gz`。里面的 `pail` 是一个静态链接的程序，不依赖任何库，在 Alpine Linux 上也能运行。解压后把 `pail` 放进 `PATH` 里的某个文件夹：

```sh
tar -xzf Pail-v0.9.0-linux-amd64-cli.tar.gz pail
sudo install -m 755 pail /usr/local/bin/pail
```

这个 `pail` 不会自动更新。`pail update --check` 会告诉你有没有新版本，有的话用新压缩包里的程序替换它。

## 在终端里使用 pail

在 Windows 上，安装程序会把 `pail` 加入 `PATH`，安装后新开一个终端即可使用。用 `.zip` 压缩包时，把 `pail.exe` 所在的文件夹加入 `PATH`，或者用完整路径运行。

在 macOS 上，打开 Pail 的 **设置 › 外观**，点击 **pail 命令** 旁边的 **安装**。它把 `/usr/local/bin/pail` 链接到应用里的命令行工具，macOS 可能会要求输入密码。也可以自己创建链接：

```sh
sudo mkdir -p /usr/local/bin
sudo ln -sf /Applications/Pail.app/Contents/MacOS/pail /usr/local/bin/pail
```

在 Linux 上，软件包把 `pail` 放在 `/usr/bin`，`install.sh` 把它放进 `~/.local/bin`；如果这个文件夹不在 `PATH` 里，脚本会提示要添加什么。

链接和 `PATH` 指向已安装的副本，更新后仍然有效。

## 卸载

| 安装方式 | 卸载方法 |
| --- | --- |
| Windows 安装程序 | **设置 › 应用 › 已安装的应用 › Pail › 卸载**。它也会把 `pail` 从 `PATH` 里去掉。 |
| Windows 压缩包 | 删除文件夹；如果往 `PATH` 里加过它，把那一项也删掉。 |
| macOS | 把 `Pail.app` 移到废纸篓；安装过命令的话，再运行 `sudo rm /usr/local/bin/pail`。 |
| Linux `install.sh` | 删除 `~/.local/share/pail`、`~/.local/bin/pail`、`~/.local/bin/pail-desktop` 和 `~/.local/share/applications/pail.desktop`。 |
| Linux 软件包 | `sudo apt remove pail`、`sudo dnf remove pail` 或 `sudo zypper remove pail`。 |

卸载 Pail 不会删除配置文件夹里的账户、设置和同步任务，也不会删除系统钥匙串里的密钥。它们在哪里、怎么删除，见 [数据与安全](privacy.zh-CN.md)。

## 桌面应用的参数

`pail-desktop` 支持这些参数：

| 参数 | 作用 |
| --- | --- |
| `--config-dir` | 使用其他配置目录。 |
| `--theme` | `system`、`light` 或 `dark`。默认使用设置里保存的主题。 |
| `--size` | 初始窗口大小，例如 `1280x800`。默认 `1440x900`。 |
| `--tool` | 启动时打开工具：`sync`、`cloudfront`、`rules`、`mime`、`multipart` 或 `settings`。 |
| `--version` | 输出版本号后退出。 |

例如，用一个单独的空配置试用 Pail：

```sh
pail-desktop --config-dir ~/pail-test --size 1280x800 --tool settings
```

`pail` 也接受 `--config-dir`，见 [命令行参考](../cli.zh-CN.md#global-flags)。

Pail 用显卡绘制窗口。如果窗口显示不正常，或者想让 Pail 少占一些内存，可以在 **设置 › 外观** 里打开 **软件渲染**，下次启动 Pail 时生效。

## 更新到新版本

打开 **设置 › 更新**，点击 **立即检查**。有新版本时，**下载并安装** 会下载它，**重启** 后开始使用。有传输在运行或排队时 Pail 不会重启。已暂停的传输会被保存，重启后仍是暂停状态。更新会同时替换桌面应用和命令行工具 `pail`；在终端里运行 `pail update` 效果相同。在 Windows 上，用安装程序安装的副本也这样更新，**设置 › 应用** 里会显示新的版本号。

**检查更新** 默认是 **手动**。选 **每天** 或 **每周** 时，Pail 在当天或当周第一次启动时检查，有新版本只提示，点击之前不会下载。

**下载来源** 可选 GitHub 或 pail.download，连不上其中一个时改用另一个。Pail 只安装用 Pail 发布密钥签名的文件。有适用于当前版本的增量更新时，只下载增量更新，不下载完整版本。

以下情况 Pail 不能自动更新：从 Linux 软件包安装、所在文件夹没有写入权限、以 AppImage 运行，或在 macOS 上不在 `Pail.app` 里运行。这时先读 [更新日志](../../CHANGELOG.zh-CN.md)，再安装新的软件包，或者下载新的压缩包替换旧的文件。

账户、设置和同步任务保存在配置文件夹里，不在程序旁边，所以会保留，见 [数据与安全](privacy.zh-CN.md)。上次退出时未完成的传输会以暂停状态恢复。

## 从源码构建

需要 Go 1.27.4，不需要 C 编译器。

```sh
go build -o build/ ./cmd/pail-desktop ./cmd/pail
```

这样构建出来的桌面应用和命令行工具是两个独立的程序。

从源码构建的版本不会自动更新。测试和发布打包见 [CONTRIBUTING.md](https://github.com/DejavuMoe/Pail/blob/master/CONTRIBUTING.md)（英文）。
