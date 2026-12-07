# 开发、测试、构建与发布

## 1. 环境

| 依赖 | 版本 |
|---|---|
| Go | 1.25+ |
| Wails | v2.13.x |
| Node.js | 22+ |
| npm | 10+ |
| WebView2 | Windows 现代版运行库 |

安装 Wails：

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.13.0
```

## 2. 本地开发

```powershell
git clone https://github.com/ooyyh/webegg.git
cd webegg

cd frontend
npm ci
cd ..

wails dev
```

`wails dev` 会启动 Vite 前端和桌面窗口，并自动生成 Wails 绑定。

## 3. 测试

```powershell
# Go 单元、集成和工具测试
go test ./...
go vet ./...

# 前端类型检查与生产构建
cd frontend
npm ci
npm run build
cd ..
```

测试覆盖：

- 令牌生成与常量时间校验
- 配置/项目授权/执行模式持久化
- 审批参数哈希和一次性消费
- 文件完整生命周期、路径逃逸、敏感文件
- 目录创建/删除、文件移动/复制
- glob/grep、Shell、后台进程生命周期
- 本机 Chrome/Edge 探测、`--app` 参数构造与热重连状态持久化
- 原生 CDP Target 筛选（`needs_login`/`ready`）、无 Origin WebSocket 拨号与事件路由
- Gemini `webegg` 工具块解析、自动续行规则与进程内审批闭环

## 4. Windows 构建

```powershell
wails generate module
wails build -clean
```

生成：

```text
build/bin/WebEgg.exe
```

生成 NSIS 安装包：

```powershell
wails build -clean -nsis
```

## 5. 目录

```text
webegg/
├── app.go / main.go
├── internal/
├── frontend/
├── docs/
├── scripts/capture-ui.ps1
└── .github/workflows/
```
