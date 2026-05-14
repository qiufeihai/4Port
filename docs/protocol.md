# 协议概览

当前实现使用单 TCP 长连接承载控制面和数据面，帧头格式如下：

- `1 byte`：消息类型
- `4 bytes`：流 ID
- `4 bytes`：负载长度
- `N bytes`：负载内容

消息约定：

- `HELLO`：角色与版本协商
- `AUTH`：agent 共享密钥或 client token 鉴权
- `REGISTER_AGENT`：agent 注册自身 ID
- `DECLARE_SERVICE`：agent 声明允许暴露的本地 TCP 服务
- `OPEN_STREAM`：client 为一个本地连接申请远端流
- `STREAM_DATA`：透传 TCP 数据
- `STREAM_CLOSE`：关闭逻辑流
- `PING/PONG`：保活
- `ERROR`：结构化错误返回
