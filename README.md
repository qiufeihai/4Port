# 4Port TCP Relay

`4Port` 是一个面向自建场景的轻量 TCP 中转工具。

它主要包含 4 个部分：

- `relayd`：部署在公网机器，负责中转和网页控制台
- `agentd`：部署在服务所在机器，主动连接 relay，暴露本地服务
- `fourportcli`：访问端客户端，把远端服务映射到本地端口
- `控制台网页`：登录、下载客户端、生成绑定码和访问串

## 适合什么场景

当前版本适合：

- 自己部署一台 relay
- 暴露少量固定 TCP 服务
- 通过网页控制台引导用户下载和连接
- 使用短期 token 控制访问

当前版本不做：

- 打洞
- UDP
- 多节点高可用
- 完整账号体系

## 推荐使用方式

推荐把整个流程收敛到网页控制台：

1. 启动 `relayd`
2. 打开控制台网页
3. 下载客户端
4. 生成绑定码或访问串
5. 客户端粘贴字符串后直接使用

普通用户默认优先使用 `Desktop` 客户端；旧的 `Web GUI` 版本只作为兼容备用。

## 快速开始

### 1. 启动 relay

本地开发示例：

```bash
go run ./cmd/relayd serve \
  --listen :9000 \
  --http-listen :8080 \
  --agent-secret dev-agent-secret \
  --token-secret dev-token-secret
```

打开控制台：

```text
http://127.0.0.1:8080/
```

如果网页里要显示公网地址，可以这样启动：

```bash
go run ./cmd/relayd serve \
  --listen :9000 \
  --http-listen :8080 \
  --relay-public-addr relay.example.com:9000 \
  --agent-secret dev-agent-secret \
  --token-secret dev-token-secret
```

### 2. 启动一个本地服务

这里用本地 HTTP 服务举例：

```bash
python3 -m http.server 18080 --bind 127.0.0.1
```

### 3. 生成绑定码

在网页控制台中：

1. 输入任意非空用户名和密码登录
2. 点击“生成新的绑定码”
3. 复制页面给出的完整绑定串

绑定串里已经带上了 relay 地址，客户端不需要再手填中转地址。

### 4. 启动 Agent

默认方式：

```bash
go run ./cmd/agentd
```

如果要显式指定 GUI 模式：

```bash
go run ./cmd/agentd gui --listen 127.0.0.1:18090 --config configs/agent.gui.json
```

如果要继续使用纯配置文件模式：

```bash
go run ./cmd/agentd run --config configs/agent.example.json
```

然后在 Agent 界面里：

1. 粘贴绑定串
2. 保存设备名称
3. 添加本地服务
4. 点击“启动”

### 5. 生成访问串

当 Agent 在线且服务已注册后，在网页控制台中：

1. 找到“在线服务”
2. 点击“生成访问串”
3. 复制页面返回的完整访问串

### 6. 启动访问端

默认方式：

```bash
go run ./cmd/fourportcli
```

如果要显式指定 GUI 模式：

```bash
go run ./cmd/fourportcli gui --listen 127.0.0.1:18091 --config configs/client.gui.json
```

然后在访问端界面里：

1. 粘贴访问串
2. 本地端口可留空
3. 点击“启动映射”
4. 使用界面显示的 `127.0.0.1:端口`

### 7. 验证访问

```bash
curl http://127.0.0.1:18081/
```

## CLI 方式

如果你想保留纯命令行访问流程，可以先生成 token：

```bash
go run ./cmd/relayd token \
  --token-secret dev-token-secret \
  --service-id demo-http \
  --ttl 1h \
  --max-connections 1
```

然后在访问端建立本地映射：

```bash
go run ./cmd/fourportcli connect \
  --relay 127.0.0.1:9000 \
  --token <token> \
  --local-port 18081
```

## 构建

### 单文件构建

```bash
./scripts/build-release.sh
```

默认会构建：

- `linux/amd64`
- `linux/arm64`

输出目录：

```text
release/<goos>-<goarch>/
```

每个目录里包含：

- `4port-agent`
- `4port-access`
- `4port-relay`
- `README.txt`

如果要额外构建其他平台：

```bash
./scripts/build-release.sh linux/amd64 darwin/arm64 windows/amd64
```

### Desktop 构建

```bash
./scripts/build-desktop.sh
```

会在当前平台输出：

- `4port-agent-desktop`
- `4port-access-desktop`

### macOS `.app` / `.dmg`

```bash
./scripts/build-macos-installers.sh
```

会额外生成：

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

## 发布

如果要生成 GitHub Release 用的基础归档：

```bash
./scripts/package-release.sh linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64
```

会生成：

- `dist/4port-release-*.tar.gz`
- `dist/SHA256SUMS.txt`

如果要生成 macOS Desktop / `.dmg` 发布资产：

```bash
./scripts/package-macos-installers.sh
```

会生成：

- `dist/4port-desktop-darwin-<goarch>.tar.gz`
- `dist/4port-agent-desktop-darwin-<goarch>.dmg`
- `dist/4port-access-desktop-darwin-<goarch>.dmg`

仓库内的 [release.yml](file:///Users/qiufeihai/workspace/4Port/.github/workflows/release.yml) 会在推送 `v*` tag 时自动：

- 执行 `go test ./...`
- 构建基础单文件归档
- 在 macOS runner 上构建 Desktop / `.dmg`
- 上传到 GitHub Release

更详细的发布说明见 [release.md](file:///Users/qiufeihai/workspace/4Port/docs/release.md)。

## 生产部署

Linux 生产机推荐直接使用一键部署脚本：

```bash
./scripts/deploy-relay.sh \
  --agent-secret your-agent-secret \
  --token-secret your-token-secret \
  --relay-public-addr relay.example.com:9000
```

这个脚本会自动：

- 下载当前 Linux 平台的 relay 归档
- 下载默认客户端归档
- 如果有 macOS Desktop 归档，也会一起下载
- 解压到服务器本地 `release/` 目录
- 启动 `4port-relay`

默认仓库就是 `qiufeihai/4Port`；如果你后面在自己的 fork 里发布，再额外传 `--repo owner/repo` 即可。
默认会部署 GitHub 的 latest release；如果你要固定版本，再加上 `--tag v0.1.0`。

这样控制台一上线，就可以直接提供客户端下载；如果 `release/darwin-*` 里有 `.dmg`，控制台也会优先展示 `.dmg`。

## 配置说明

Agent 主要配置项：

- `agent_id`：Agent 唯一标识
- `agent_secret`：Agent 与 relay 共享的长期密钥
- `relay_addr`：relay 地址
- `heartbeat_seconds`：心跳周期
- `services`：要暴露的本地服务列表

服务配置项：

- `service_id`：服务唯一标识
- `name`：显示名称
- `local_host`：本地地址
- `local_port`：本地端口
- `enabled`：是否启用

## 设计原则

- 所有角色都主动连接 relay，减少公网暴露面
- 控制台负责下发 relay 地址，减少手填
- Agent 用绑定串接入
- 访问端用访问串接入
- relay 用 token 把访问流量路由到目标 Agent
- Agent 只允许访问显式声明的本地服务
