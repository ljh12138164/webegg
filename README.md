# WebEgg
<p align="center"><img src="docs/images/icon.png" width="96" height="96" alt="WebEgg icon" /></p>

[![CI](https://github.com/ooyyh/webegg/actions/workflows/ci.yml/badge.svg)](https://github.com/ooyyh/webegg/actions/workflows/ci.yml)
[![Release](https://github.com/ooyyh/webegg/actions/workflows/release.yml/badge.svg)](https://github.com/ooyyh/webegg/actions/workflows/release.yml)
[![Latest Release](https://img.shields.io/github/v/release/ooyyh/webegg)](https://github.com/ooyyh/webegg/releases)
[![Stars](https://img.shields.io/github/stars/ooyyh/webegg?style=flat)](https://github.com/ooyyh/webegg/stargazers)
[![Last Commit](https://img.shields.io/github/last-commit/ooyyh/webegg)](https://github.com/ooyyh/webegg/commits/main)
<a href="https://linux.do"><img src="https://img.shields.io/badge/LINUX%20DO-%E7%A4%BE%E5%8C%BA-FFB003?style=flat-square" alt="LINUX DO 社区" /></a>
WebEgg 是一个 **Wails + Go + React + 原生 CDP** 的本地 AI 控制面。它通过拉起本机正版 Chrome/Edge（`--app` 独立应用模式 + 独立 Profile），由 Go 后端直接通过原生 Chrome DevTools Protocol (CDP) 驱动 Gemini 网页端，在本地执行真实的文件、目录、搜索、Git、Shell 和后台进程工具，并把对话与工具结果全部渲染在桌面端。

当前版本：`0.9.8`

> 零浏览器扩展、无需第三方 API Key。本机正版 Chrome/Edge 通过独立 Profile 持久保留 Google 登录态，避开自动化风控。

![WebEgg 本地对话工作区](docs/images/chat.png)

## 工作方式

```text
Wails 本地聊天
      │ 任务入队
      ▼
Go Bridge ──► 原生 CDP (127.0.0.1:<port>) ──► 本机 Chrome/Edge (--app Gemini)
      ▲                                                  │
      │ 流式回复 / 工具块                                 │ __webeggEmit
      └──────── 进程内 MCP 工具执行 ◄────────────────────┘
             文件 / 目录 / Git / Shell / 进程
```

## 核心特性

- **本地 AI 聊天工作区**：每个项目独立会话，支持多会话、归档、复活和本地历史。
- **自动浏览器控制**：新建会话后自动创建 Gemini 网页对话并注入工具优先协议。
- **26 项真实编程工具**：文件、目录、搜索、Git、Shell、后台进程和项目脚本。
- **全自动 / 需批准**：读取自动，写入、删除、Shell 和进程可按策略请求本地批准。
- **结构化工具结果**：Markdown、代码块、文件内容、目录表格、终端输出和 Git diff。
- **真实数据可视化**：最近 7 天消息/工具调用趋势与工具能力分布。
- **可靠重连**：扩展 alarms 保活、标签页唤醒、内容脚本自动重注入和任务租约恢复。
- **极简黑白主题**：桌面、插件设置弹窗共享日间/夜间主题。

---

## 5 分钟快速开始

### 前置要求

- Windows 10/11 x64
- Chrome、Edge 或其他 Chromium 浏览器
- 一个可以正常登录的 Gemini 网页账号

> 建议保持 Gemini 标签页打开。可以切到后台或最小化浏览器，但不要关闭网页。

### 第 1 步：下载并运行桌面端

从 [Releases](https://github.com/ooyyh/webegg/releases/latest) 下载：

- 推荐：`WebEgg-windows-amd64.zip`
- 或单文件：`WebEgg.exe`

解压后运行 `WebEgg.exe`。如果 Windows SmartScreen 提示未知发布者，请确认文件来自本仓库 Release 后选择继续运行。

首次启动后保留桌面端窗口或让它正常运行。

### 第 2 步：启动 Gemini 宿主并完成一次登录

1. 在 WebEgg 桌面端右上角或「连接」页点击 **「启动 Gemini 窗口」**。
2. WebEgg 会自动探测本机 Chrome（找不到则回退 Edge），以 `--app=https://gemini.google.com/app` 和独立目录 `%LOCALAPPDATA%\WebEgg\gemini-cdp-profile` 启动独立窗口。
3. 首次使用若停留在 Google 登录页（状态显示为「等待登录 Google」），请在弹出的窗口内完成登录；此后关闭重开会持久保留免登录态并自动热重连。

### 第 3 步：授权项目

1. 在 WebEgg 桌面端打开「项目」。
2. 点击「添加项目」，选择一个本地代码目录。
3. 项目会以目录授权方式登记，不会自动修改文件。
4. 根据信任程度选择：
   - **需批准**：写入、删除、Shell、后台进程需桌面确认。
   - **全自动**：工具自动执行，适合完全信任的项目。

### 第 4 步：（可选）外部 MCP 调试令牌

内置 CDP 宿主直接通过进程内 MCP 通信，无需配置令牌。如需使用外部 MCP 客户端调试 `http://127.0.0.1:8787/mcp`，可在「连接」页点击「生成令牌」复制 `we_...`。

### 第 5 步：新建会话并开始任务

1. 回到桌面端默认的「对话」工作区。
2. 在顶部选择项目和会话。
3. 点击 `+` 新建会话。
4. WebEgg 会自动：
   - 新建本地会话
   - 驱动 Gemini 新建网页对话
   - 注入工具协议
   - 执行项目环境初始化
5. 看到「Gemini 已就绪」后，在底部输入任务。

可以尝试：

```text
先浏览项目结构，告诉我这个项目是做什么的。
```

```text
找到项目的测试入口，运行测试并修复失败。
```

```text
检查当前 Git 差异，找出潜在的 bug 并修复，完成后重新验证。
```

```text
启动开发服务器，确认监听地址后告诉我访问链接。
```

### 第 6 步：查看工具执行

工具调用会显示为可折叠卡片：

- 参数和结果默认收束。
- 点击卡片标题展开。
- 文件读取显示路径、行数和哈希。
- 命令显示退出码、stdout、stderr 和耗时。
- 目录显示条目表格。
- 可使用「渲染 / 原文」切换结构化展示与原始 JSON。

长驻开发服务器应使用后台进程工具，而不是 60 秒超时命令。模型需要检查进程日志后，才能报告服务器真正启动成功。

### 第 7 步：更新版本

1. 关闭旧 WebEgg 进程。
2. 下载并解压最新 Release。
3. 启动新 `WebEgg.exe`，点击「重连」即可直接热附着已打开的 Gemini 窗口。

---

## 常见问题

| 现象 | 处理 |
|---|---|
| 提示“等待登录 Google” | 点击「呼出窗口」并在真实浏览器窗口内完成 Google 登录，完成后自动附着 |
| 窗口已开但显示宿主未启动 | 点击顶部或连接页的「重连」按钮热附着旧窗口 |
| 调试端口 15 秒未就绪 | 检查是否已有占用相同 `gemini-cdp-profile` 的异常进程，关闭后重新点击「启动 Gemini 窗口」 |
| 任务停在排队/运行中 | 重启 WebEgg 会标记中断；确认 Gemini 窗口仍打开后重新发送 |
| 开发服务器启动后消失 | 使用 `webegg_shell_start`，再用 `webegg_process_logs` 验证监听地址 |
| 文件写入提示冲突 | 重新读取文件获取最新 hash，再带 `expectedHash` 写入 |

更多排查见 [开发与测试](docs/DEVELOPMENT.md)。

## 工具与权限

当前注册 **26 项工具**：

| 分类 | 工具 |
|---|---|
| 项目与目录 | `project_list`、`project_info`、`directory_list/create/delete` |
| 文件读取 | `file_stat`、`file_read` |
| 文件编辑 | `file_create/write/patch/delete/move/copy` |
| 搜索 | `glob`、`grep` |
| Git | `git_status/diff/log/branches/show` |
| 执行 | `shell_run`、`shell_start`、`process_list/logs/stop`、`project_script` |

所有工具名均带 `webegg_` 前缀。完整参数、错误码和长驻服务器规则见 [工具参考](docs/TOOLS.md)。

- **读取工具**：自动执行。
- **写入/删除/Shell/进程**：根据执行策略自动执行或等待本地批准。
- 审批与工具名和完整参数哈希绑定，5 分钟过期，只能消费一次。
- Shell、项目脚本和后台进程不是操作系统沙箱。

## 安全边界

- 本地服务只监听 `127.0.0.1:8787`。
- MCP 使用 Bearer Token，桌面配置只保存 SHA-256 哈希。
- 文件路径经过规范化和项目根包含性检查。
- 拦截 `..`、绝对路径、盘符、UNC、符号链接逃逸和敏感文件。
- `.env*`、私钥、`.ssh`、`.aws`、credentials 等默认禁止访问。
- 文件覆盖/补丁/删除要求最新 SHA-256，修改前保存隔离备份。
- Git 只读，不提供 commit、push、reset 或 rebase。
- 不自动安装依赖。

## 开发与构建

```powershell
git clone https://github.com/ooyyh/webegg.git
cd webegg

cd frontend
npm ci
cd ..

wails dev
```

运行测试：

```powershell
go test ./...
go vet ./...

cd frontend
npm run build
cd ..
```

Windows 构建：

```powershell
wails build -clean
```

详细说明见 [开发、测试、构建与发布](docs/DEVELOPMENT.md)。

## 自动构建与发布

- `.github/workflows/ci.yml`：push/PR 自动测试、构建前端和 Windows Wails 校验。
- `.github/workflows/release.yml`：推送 `v*` tag 自动构建并发布 GitHub Release。
- Release 自动包含桌面程序、插件包、文档和 `SHA256SUMS.txt`。

```powershell
git tag v0.9.8
git push origin v0.9.8
```

## 文档

- [架构与数据流](docs/ARCHITECTURE.md)
- [26 项工具参考](docs/TOOLS.md)
- [开发、测试、构建与发布](docs/DEVELOPMENT.md)
- [贡献指南](CONTRIBUTING.md)
- [安全说明](SECURITY.md)
- [版本变更](CHANGELOG.md)

## 项目结构

```text
webegg/
├── app.go, main.go          # Wails、桌面 API、宿主控制与审批
├── internal/
│   ├── approval/            # 参数绑定的一次性审批
│   ├── auth/                # 随机令牌与哈希校验
│   ├── bridge/              # Go 协议编排、工具解析循环与嵌入式 thin bridge.js
│   ├── cdp/                 # 原生 WebSocket CDP 客户端与会话状态机
│   ├── chat/                # 项目会话、消息、工具历史与归档恢复
│   ├── config/              # 项目、配置、执行模式和状态目录
│   ├── host/                # Chrome/Edge --app 启动器、热重连与 Win32 窗口控制
│   ├── server/              # loopback HTTP、进程内与外部 MCP 服务
│   └── tools/               # 文件、搜索、Git、Shell、后台进程
├── frontend/                # React 桌面控制中心
├── docs/                    # 架构、工具和开发文档
└── .github/workflows/       # CI 与自动 Release
```

## Star History

[![Star History Chart](https://api.star-history.com/svg?repos=ooyyh/webegg&type=Date)](https://star-history.com/#ooyyh/webegg&Date)

## 致谢

WebEgg 由 [ooyyh](https://github.com/ooyyh) 维护。欢迎提交 Issue、Pull Request 或 Star 支持项目。
