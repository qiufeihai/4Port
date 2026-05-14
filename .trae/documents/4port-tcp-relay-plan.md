# 4Port 自建 TCP 分享系统实施计划

## Summary

目标：设计并实现一套自建的任意 TCP 分享系统，满足以下约束：

- 中转服务器只需固定开放极少量端口，第一版收敛为 `1 个 TCP 端口`
- 访问端操作简单，第一版收敛为 `下载轻量客户端后连接本地端口`
- 不依赖双向 SSH，不暴露中转 SSH 密码，不把重连逻辑交给用户
- 面向 `我自己/少量熟人` 的轻量场景，优先稳定、简单、安全边界清晰

第一版产品定义：

- 发布端：安装常驻 `agent`
- 访问端：运行轻量 `client`
- 中转端：单进程 `relay server`
- 分享对象：`任意 TCP` 服务
- 数据路径：`全部经中转`
- 鉴权模型：`短期访问令牌`
- 分享粒度：`少量固定服务`

建议的第一版总方案：

- 使用自定义二进制协议，而不是 SSH 隧道
- 发布端和访问端都主动连接中转服务器，维持长连接
- 所有流量通过一个 TCP 监听端口进入中转
- 控制面和数据面复用同一物理连接，通过帧协议多路复用
- 访问方通过短期 token 获取某个分享服务的访问权限

## Current State Analysis

基于当前工作区探索得到的事实：

- 当前仓库路径 `/Users/qiufeihai/workspace/4Port` 基本为空，尚无可复用实现、模块结构或技术栈约束
- 仓库内暂无现成的 `README`、`go.mod`、`package.json`、`Cargo.toml` 等入口文件
- 当前问题属于从 0 到 1 的架构与实施规划，而不是在既有代码上增量修改
- 用户已经调研过 `tunelo / rathole / frp / ngrok` 一类方案，说明目标不是单纯选型，而是做一套更贴合自己需求的实现

已确认的产品与实现决策：

- 第一版支持：`任意 TCP`
- 发布端形态：`常驻 Agent`
- 访问端形态：`轻量客户端`
- 数据流：`全部经中转`
- 中转入口：`1 个 TCP 端口`
- 使用范围：`自己/少量熟人`
- 鉴权方式：`短期访问令牌`
- 分享规模：`少量固定服务`

由这些决策推出的结论：

- “访问端完全免客户端” 不适合任意 TCP 的第一版，因为那会迫使中转端为每个分享服务额外暴露公网端口
- “优先直连/打洞” 不适合第一版，因为会显著增加 NAT 探测、会话编排和失败回退复杂度
- “双向 SSH” 不适合目标场景，因为会把 SSH 账户、密码、重连、隧道状态管理等不必要复杂性暴露给使用者

## Proposed Changes

### 1. 仓库初始化与模块划分

建议采用单仓库、三可执行程序布局：

- `cmd/relayd`
  - 中转服务器入口
- `cmd/agentd`
  - 发布端常驻进程入口
- `cmd/fourportcli`
  - 访问端轻量客户端入口
- `internal/protocol`
  - 帧协议、消息类型、编解码
- `internal/session`
  - 会话生命周期、流多路复用、超时与清理
- `internal/auth`
  - token 签发与校验
- `internal/relay`
  - 中转路由、连接注册、会话转发
- `internal/agent`
  - agent 注册、保活、服务暴露、本地拨号
- `internal/client`
  - client 鉴权、建立访问会话、本地监听
- `configs`
  - 中转端与 agent 配置示例
- `docs`
  - 协议说明、部署说明、使用说明

为什么这样拆：

- 第一版只有三个运行角色，避免抽象过度
- 控制面、协议层、会话层单独抽出，便于后续增加 UDP、HTTP、Web 控制台时复用
- `cmd + internal` 边界清晰，适合从 0 到 1 迭代

### 2. 核心连接模型

采用“单端口、双长连、逻辑多路复用”模型：

- `agent -> relay`
  - 启动后主动建立长连接
  - 完成注册、鉴权、保活
  - 声明自己暴露的服务列表
- `client -> relay`
  - 启动后主动建立长连接
  - 携带访问 token 请求连接某个分享服务
  - 在本地开监听端口，把本地 TCP 流转成协议流
- `relay`
  - 维护 agent 连接表、服务注册表、client 会话表
  - 根据 token 和 service id 将 client 流桥接到对应 agent

为什么不用“每个访问开一个新的公网监听端口”：

- 会违背“中转无需频繁开放端口”的目标
- 会增加端口分配、端口冲突、ACL 和运维复杂度

### 3. 协议设计

建议定义统一帧头：

- `version`
- `msg_type`
- `flags`
- `conn_id`
- `stream_id`
- `payload_len`

第一版消息类型建议至少包括：

- `HELLO`
  - 版本协商、角色声明（relay / agent / client）
- `AUTH`
  - 身份鉴权
- `REGISTER_AGENT`
  - agent 注册
- `DECLARE_SERVICE`
  - 发布服务定义，例如 `service_id / local_addr / protocol=tcp`
- `OPEN_STREAM`
  - client 请求打开到某服务的新逻辑流
- `STREAM_DATA`
  - 数据帧
- `STREAM_CLOSE`
  - 主动关闭
- `PING`
  - 保活
- `PONG`
  - 保活响应
- `ERROR`
  - 结构化错误码与错误消息

协议选择理由：

- 自定义帧协议比直接复用 SSH 更简单可控
- 第一版只做 TCP，不需要引入 HTTP2/QUIC/WebSocket 等更重封装
- 在一个物理长连接上复用多个逻辑流，可以减少频繁建连成本，也方便统一重连与恢复

### 4. 服务发布模型

每个 agent 本地维护固定服务清单，配置示例应包含：

- `agent_id`
- `agent_secret` 或本地私钥路径
- `relay_addr`
- `services[]`
  - `service_id`
  - `name`
  - `local_host`
  - `local_port`
  - `enabled`

第一版只支持“固定服务配置”，不做 Web 动态管理台，不做服务自动发现。

这样取舍的原因：

- 用户已经明确第一版是“少量固定服务”
- 固定配置最容易保证重启恢复、状态一致和问题定位

### 5. 访问模型

访问方使用 `fourportcli` 的推荐交互：

- 拿到分享方给出的：
  - `relay 地址`
  - `短期 token`
  - `目标 service_id`
- 运行命令：
  - 例如 `fourportcli connect --token ... --local-port 15432`
- `fourportcli` 在本地监听 `127.0.0.1:15432`
- 用户自己的应用只连接本地端口，不直接理解中转协议

这能满足“操作简单”的原因：

- 访问方只需要一个二进制和一条命令
- 对数据库、SSH、游戏、私有 TCP 协议都统一为“连本地端口”
- 不需要访问方知道 agent 机器信息，也不需要 SSH 账户

### 6. 鉴权与授权

第一版推荐“双层鉴权”：

- Agent 身份鉴权
  - 使用长期凭证
  - 可选 `agent_secret` 或公私钥签名
- Client 访问授权
  - 使用短期 token

短期 token 建议包含：

- `service_id`
- `issuer`
- `subject`
- `expire_at`
- `max_connections`
- `optional client note`

第一版建议由 relay 本地签发和校验 token：

- 好处
  - 不需要额外账号系统
  - 更容易控制过期和撤销策略
- 代价
  - 第一版没有完整多用户模型

建议 token 默认能力：

- 短有效期，例如分钟级到小时级
- 只允许访问单个 service
- 限制最大并发数
- 支持手动吊销（内存或本地存储级别即可）

### 7. 重连与稳定性设计

这是替代 SSH 的关键价值点，第一版必须内建：

- Agent 自动重连
  - 指数退避
  - 带随机抖动
  - 避免集体雪崩重连
- Client 自动恢复
  - 如果中转连接断开，立即关闭对应本地监听会话并输出明确错误
  - 不做“流级无感恢复”，因为普通 TCP 字节流无法安全续传
- Relay 会话清理
  - 检测失活连接
  - 连接断开后清理对应服务注册和逻辑流

明确不做：

- 断线后继续恢复同一个 TCP 字节流
- 跨 relay 节点迁移会话
- 多活集群

原因：

- 这些能力复杂度高，并且对第一版“自己/少量熟人”场景不必要

### 8. 安全边界

第一版建议最少做到：

- relay 对外只开放一个 TCP 入口
- 所有角色都做鉴权，不允许匿名 agent 或匿名 client
- token 默认短时有效
- token 只绑定单服务
- agent 端只允许转发到显式声明的本地目标地址，不允许任意目标探测
- relay 不记录明文敏感凭证到日志
- 限制单 token 并发与速率，避免被滥用

建议第二优先级补充：

- TLS 传输加密
- agent 公私钥认证替代共享 secret
- 基础审计日志

如果只能在第一版做一个安全增强，优先顺序建议：

- 先做 `TLS`
- 再做 `token 细粒度限制`
- 最后再考虑复杂账号系统

### 9. 中转内部状态模型

Relay 需要维护以下内存结构：

- `agents_by_id`
- `services_by_id`
- `services_by_agent`
- `tokens_cache / revoke_set`
- `streams_by_id`

关键状态转换：

- agent 上线
  - 鉴权成功
  - 注册到 `agents_by_id`
  - 声明服务并写入 `services_by_id`
- client 请求连接
  - 校验 token
  - 校验目标 service 是否在线
  - 分配 `stream_id`
  - 通知 agent 连接本地服务
- 任一端关闭
  - relay 转发关闭事件
  - 释放 `stream_id`
  - 清理会话状态

### 10. 错误处理与用户可见反馈

第一版需要明确可观测的错误码，而不是只打印字符串。建议至少定义：

- `ERR_AUTH_FAILED`
- `ERR_TOKEN_EXPIRED`
- `ERR_TOKEN_REVOKED`
- `ERR_SERVICE_NOT_FOUND`
- `ERR_AGENT_OFFLINE`
- `ERR_LOCAL_DIAL_FAILED`
- `ERR_STREAM_LIMIT_EXCEEDED`
- `ERR_PROTOCOL_MISMATCH`

用户可见反馈原则：

- client 端明确告诉用户“token 无效/目标离线/本地监听失败/中转不可达”
- agent 端明确告诉用户“配置无效/本地服务连接失败/中转鉴权失败”
- relay 端日志要能按 `agent_id / service_id / stream_id` 定位问题

### 11. 第一版不做的内容

为了控制复杂度，以下内容明确排除在第一版外：

- 4Port 打洞
- UDP 转发
- 浏览器免客户端访问任意 TCP
- Web 管理台
- 完整用户/组织/权限系统
- 多 relay 集群与高可用
- 持久化复杂审计与计费
- QoS、限速策略面板

## Assumptions & Decisions

### 技术栈决策

建议第一版使用 Go：

- 适合实现常驻 agent、长连接、多路复用、TCP 转发
- 单二进制分发简单，符合“访问端操作简单”
- 在 macOS/Linux 上部署方便
- 比 Node.js 更适合高并发长连接和网络 IO

如果后续用户要求保留 GUI，可在第二阶段再做：

- 核心 relay/agent/client 仍用 Go
- GUI 只做外层管理壳，不进入第一版核心链路

### 通信协议决策

- 第一版使用自定义 TCP 帧协议
- 先不引入 QUIC
- 先不依赖 SSH
- 先不使用 WebSocket

原因：

- 目标是任意 TCP，不是浏览器优先
- 目标是单端口与轻量实现
- 自定义协议更容易做精简的连接注册、流桥接与保活控制

### 鉴权决策

- agent：长期凭证
- client：短期 token
- relay：本地签发与校验 token

### 状态持久化决策

第一版建议最小持久化：

- agent 静态配置文件
- relay 签名密钥/主密钥本地文件
- 可选 token 吊销列表本地文件

其余运行时会话使用内存即可。

### 部署决策

第一版默认单 relay 单节点：

- 一个公网机器
- 一个开放 TCP 端口
- 若启用 TLS，则同端口做 TLS 握手

## Verification Steps

实施时必须按以下验证路径推进：

### 阶段 1：协议与最小链路打通

- 初始化仓库与三角色入口
- 实现 relay 接收 agent/client 基础连接
- 实现 `HELLO / AUTH / PING / PONG`
- 验证：
  - agent 可稳定注册
  - client 可通过 token 完成鉴权
  - 心跳超时后 relay 能清理连接

### 阶段 2：单流 TCP 转发

- 实现 `DECLARE_SERVICE / OPEN_STREAM / STREAM_DATA / STREAM_CLOSE`
- 先只支持一个物理连接上的单逻辑流
- 验证：
  - 可把 client 本地端口流量转发到 agent 侧本地服务
  - 目标离线时返回明确错误码

### 阶段 3：多路复用与并发

- 扩展为一个连接承载多个 `stream_id`
- 完善 relay 路由表与资源清理
- 验证：
  - 多个 client 连接同一 service
  - 多个 service 并存
  - 并发关闭不会泄漏 goroutine 或会话状态

### 阶段 4：稳定性与安全补强

- 加入指数退避重连
- 加入 token 过期、并发限制、吊销
- 加入 TLS
- 验证：
  - relay 重启后 agent 自动恢复
  - 过期 token 无法接入
  - 非法 client/agent 无法建立会话

### 阶段 5：文档与可用性收尾

- 编写 `README`
- 编写 agent/relay 配置示例
- 编写“发布一个本地 MySQL/SSH/任意 TCP 服务”的使用示例
- 验证：
  - 新用户只根据文档即可完成一次分享与访问

## Recommended Execution Order

真正开始实现时，建议按下面顺序落地：

1. 初始化 Go 单仓库与目录结构
2. 定义协议消息与编解码
3. 实现 relay 最小注册与路由
4. 实现 agent 注册、服务声明、本地拨号
5. 实现 fourportcli 本地监听与远端连接
6. 跑通单服务单连接
7. 扩展到多路复用
8. 补齐自动重连、错误码、日志
9. 接入 TLS 与 token 限制
10. 完成文档与示例配置

## Acceptance Criteria

满足以下条件即可认定第一版可用：

- 中转服务器只开放 `1 个 TCP 端口`
- Agent 可自动注册并自动重连
- 用户可配置少量固定本地服务并稳定暴露
- 访问方只需轻量客户端和 token 即可访问目标服务
- 任意 TCP 协议能够通过本地端口映射正常通信
- 无需 SSH 账户、无需暴露 SSH 密码
- 目标离线、token 失效、连接断开时均有明确错误反馈
