# WebEgg 架构

## 1. 总览

WebEgg 是单机架构，不依赖云端中转与浏览器扩展。Wails 桌面进程同时承载 UI、配置、会话存储、本机 Chrome/Edge 宿主管控、原生 CDP 引擎和进程内 MCP 工具执行器。

```text
┌──────────────────────────── WebEgg 桌面进程 ────────────────────────────┐
│                                                                        │
│  React UI  ◄──── Wails bindings / Events ────  App / Go services       │
│      │                                           │                     │
│      │ 1. 用户发送任务                           │ 2. CDP Input.insertText │
│      ▼                                           ▼                     │
│  ChatStore  ◄──── Go Bridge & Runner ◄── 原生 CDP (127.0.0.1:<port>)   │
│                        │                         ▲                     │
│                        │ 4. 进程内 MCP           │ 3. __webeggEmit     │
│                        ▼                         │                     │
│               项目沙箱 / 文件 / Git / Shell / 后台进程                  │
└────────────────────────────────────────────────────────────────────────┘
                                                   │
                                                   ▼
                                   本机 Chrome/Edge (--app Gemini)
```

本机真 Chrome/Edge（独立 Profile）仅负责运行 Gemini 网页对话与维持免风控登录态；聊天、协议、工具解析与执行全部在 Go 后端完成。

## 2. 核心模块

| 模块 | 职责 |
|---|---|
| `app.go` / `main.go` | Wails 生命周期、绑定方法、宿主控制与审批 |
| `internal/auth` | `we_` 令牌生成、SHA-256 哈希和常量时间校验 |
| `internal/config` | 项目授权、执行模式、调用熔断和状态目录 |
| `internal/chat` | 会话、消息、工具时间线、归档恢复、使用统计 |
| `internal/host` | 本机 Chrome/Edge 探测、`--app` 启动、热重连与 Win32 窗口置前 |
| `internal/cdp` | 原生 WebSocket CDP 客户端、Target 发现、登录态识别与焦点仿真 |
| `internal/bridge` | Go 协议编排、`webegg` 代码块解析循环、自动续行与嵌入式薄 `bridge.js` |
| `internal/server` | loopback HTTP 与进程内/外部 MCP 服务 |
| `internal/tools` | 项目沙箱、文件、搜索、Git、Shell、后台进程 |
| `internal/approval` | 参数哈希绑定、5 分钟有效、一次性本地审批 |
| `frontend/` | Wails React UI、聊天渲染、宿主状态与主题 |

## 3. 会话与桥接

### 3.1 本地会话

- 每个项目有独立会话列表。
- 新建会话自动生成初始化命令。
- 会话消息按 `user → tool… → assistant` 排序。
- 删除为软删除；归档记录可复制为一个新会话。
- 应用重启时 `RecoverInterrupted` 会把残留的排队/运行中状态标记为中断。

### 3.2 原生 CDP 与桥接循环

- `internal/host` 以 `--app=https://gemini.google.com/app` 与独立 `--user-data-dir=%LOCALAPPDATA%\WebEgg\gemini-cdp-profile` 启动本机 Chrome/Edge（严禁 `--enable-automation`），并将 `pid`/`port` 写入 `host-state.json` 以支持热重连。
- `internal/cdp` 轮询 `/json/list`：停留在 `accounts.google.com` 时置为 `needs_login` 等待用户登录；切回 `gemini.google.com` 后自动附着并变为 `ready`。
- 会话建立后启用 `Page.enable`、`Runtime.enable`、`Emulation.setFocusEmulationEnabled`、`Runtime.addBinding(__webeggEmit)` 与 `Page.addScriptToEvaluateOnNewDocument`，并立即热注入嵌入式薄脚本 `internal/bridge/assets/bridge.js`。
- Go `HostController` 通过 `Input.insertText` 写入完整协议与任务，监听 `__webeggEmit` 推送的 `delta`/`done`/`error`，在 Go 侧解析 ```` ```webegg ```` 代码块并直连进程内 MCP 执行工具。

### 3.3 事件

| 事件 | 结果 |
|---|---|
| `ack` | 助手消息进入运行状态 |
| `assistant.delta` | 更新本地助手正文并推送 `chat:updated` |
| `tool.started` | 插入运行中的工具卡片 |
| `tool.finished` | 写入工具结果并准备下一轮回灌 |
| `assistant.done` | 完成助手消息和初始化状态 |
| `error` | 标记助手错误并释放命令 |

## 4. 薄注入脚本边界

- `internal/bridge/assets/bridge.js` 不包含任何工具定义、协议模板或 MCP 逻辑。
- 只负责定位并清空 Gemini 输入框、点击发送按钮、监听 `MutationObserver` 流式文本并在停止按钮消失且静默 600ms 后回报完整文本。
- 保持幂等性，热注入或页面刷新重注入不会重复触发回调。

## 5. 工具执行与安全

- 文件路径必须是项目相对路径。
- 解析规范真实路径并校验项目根包含性。
- 阻止 `..`、绝对路径、盘符、UNC、NT 设备路径、符号链接逃逸和敏感路径。
- 文件覆盖/补丁/删除必须携带最新 SHA-256。
- 修改前创建隔离备份。
- Shell 使用最小环境变量白名单和输出/超时限制。
- 后台进程拥有独立日志和进程树停止能力。
- 需批准模式下，敏感工具等待本地一次性审批；模型无法自行批准。

## 6. 状态目录

配置、会话、备份和进程日志位于系统用户配置目录：

```text
WebEgg/
├── config.json       # 项目、执行模式、令牌哈希、调用上限
├── chats.json        # 会话、消息和工具历史
├── backups/          # 文件修改/删除备份
└── processes/        # 后台进程日志
```

连接令牌明文只显示一次，配置中仅保存 SHA-256 哈希。

## 7. 已知边界

- Shell 和后台进程不是操作系统沙箱，拥有桌面用户同等权限。
- Gemini 页面 DOM 可能随上游改版变化；适配器需随页面结构更新。
- 浏览器完全关闭时无法执行网页 AI 任务；桌面端会保持任务排队并显示明确状态。
- 后台进程是 WebEgg 进程的子进程；应用正常关闭时会停止，异常崩溃可能需要手动清理残留进程。
