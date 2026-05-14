# 发布说明

这份文档只回答 3 个问题：

1. 怎么构建
2. 怎么发布到 GitHub Release
3. 怎么把产物部署到服务器

## 产物类型

仓库里现在有两类产物：

- 基础单文件：`4port-agent`、`4port-access`、`4port-relay`
- 桌面版：`4port-agent-desktop`、`4port-access-desktop`，以及 macOS 的 `.app` / `.dmg`

控制台下载页会直接扫描服务器本地的 `release/<goos>-<goarch>/` 目录，因此只要把正确的产物解压到这个目录，网页就能直接提供下载。

## 1. 本地构建

### 构建基础单文件

```bash
./scripts/build-release.sh
```

默认目标：

- `linux/amd64`
- `linux/arm64`

输出目录：

```text
release/<goos>-<goarch>/
```

每个目录包含：

- `4port-agent`
- `4port-access`
- `4port-relay`
- `README.txt`

如果要显式指定平台：

```bash
./scripts/build-release.sh linux/amd64 darwin/arm64 windows/amd64
```

### 构建 Desktop

```bash
./scripts/build-desktop.sh
```

会在当前平台输出：

- `4port-agent-desktop`
- `4port-access-desktop`

### 构建 macOS `.app` / `.dmg`

```bash
./scripts/build-macos-installers.sh
```

会额外输出：

- `4port-agent-desktop.app`
- `4port-access-desktop.app`
- `4port-agent-desktop.dmg`
- `4port-access-desktop.dmg`

如果需要签名：

```bash
export APPLE_CODESIGN_IDENTITY="Developer ID Application: Your Name (TEAMID)"
./scripts/build-macos-installers.sh
```

不设置也能构建，只是跳过签名。

## 2. 打包发布资产

### 打包基础 GitHub Release 资产

```bash
./scripts/package-release.sh linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64
```

输出：

- `dist/4port-release-linux-amd64.tar.gz`
- `dist/4port-release-linux-arm64.tar.gz`
- `dist/4port-release-darwin-amd64.tar.gz`
- `dist/4port-release-darwin-arm64.tar.gz`
- `dist/4port-release-windows-amd64.tar.gz`
- `dist/SHA256SUMS.txt`

这些归档都保留 `release/<goos>-<goarch>/` 目录结构，适合服务器直接解压。

### 打包 macOS Desktop Release 资产

```bash
./scripts/package-macos-installers.sh
```

这条脚本必须在 macOS 上执行。

输出：

- `dist/4port-desktop-darwin-<goarch>.tar.gz`
- `dist/4port-agent-desktop-darwin-<goarch>.dmg`
- `dist/4port-access-desktop-darwin-<goarch>.dmg`

说明：

- `4port-desktop-darwin-*.tar.gz` 用于服务器部署
- 两个 `.dmg` 用于 GitHub Release 直接下载

## 3. GitHub Actions

仓库使用 [release.yml](file:///Users/qiufeihai/workspace/4Port/.github/workflows/release.yml)。

触发方式：

- 推送 `v*` tag
- 手动 `workflow_dispatch`

工作流会做这些事情：

- 执行 `go test ./...`
- 在 Linux runner 上构建基础归档
- 在 macOS runner 上构建 `darwin-amd64` 和 `darwin-arm64` 的 Desktop / `.dmg`
- 当触发源是 tag 时，把所有产物上传到 GitHub Release

## 4. 一键部署 relay

Linux 生产机推荐直接使用：

```bash
./scripts/deploy-relay.sh \
  --agent-secret your-agent-secret \
  --token-secret your-token-secret \
  --relay-public-addr relay.example.com:9000
```

这个脚本会自动：

- 下载当前 Linux 平台对应的 `4port-release-linux-<arch>.tar.gz`
- 下载默认客户端归档：`darwin/amd64`、`darwin/arm64`、`windows/amd64`
- 如果存在 `4port-desktop-darwin-*.tar.gz`，也会一起下载
- 解压到 `/opt/4port/release/`
- 启动 `4port-relay`

默认仓库就是 `qiufeihai/4Port`；如果你在自己的 fork 里发布，再显式传 `--repo owner/repo`。
默认会部署 GitHub 的 latest release；如果你要固定版本，再显式传 `--tag v0.1.0`。

部署完成后：

- 控制台会直接从本机 `release/` 目录提供下载
- macOS 目录里如果有 `.dmg`，页面会优先展示 `.dmg`

## 5. 常见选择

如果你只是想：

- 本地跑起来：看 `README.md` 的“快速开始”
- 构建 relay 服务端：运行 `./scripts/build-release.sh`
- 发 GitHub Release：推送 `v*` tag
- 给 macOS 用户提供安装包：使用 `./scripts/package-macos-installers.sh`
- 在服务器一键上线：使用 `./scripts/deploy-relay.sh`

## 当前边界

当前链路已经够用来做测试分发和生产部署，但还不包含：

- `.pkg`、`.msi`
- notarization
- 自动更新
