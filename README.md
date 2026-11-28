# hitokoto-go

用 Go 写的独立「一言（Hitokoto）」HTTP 服务。单文件直接跑，不依赖数据库，兼容官方 API 协议，每天自动同步官方开源句库 [`sentences-bundle`](https://github.com/hitokoto-osc/sentences-bundle)。

![首页预览](docs/images/hitokoto-go-screenshot.png)

## 特点

- **单文件零依赖**：编译出来就是一个可执行文件，不配配置文件也能直接启动。
- **自带可视化首页**：访问 `/` 就能抽句、看分类分布、查调用统计（含近 30 天趋势图）、翻接口文档和在线调试；支持子路径反代，把 API 挂到 `/` 时首页会自动让位，也可以通过配置关闭。
- **内存响应 + 本地缓存**：句库常驻内存，同时落盘到 `./data/hitokoto`（调用统计存在同目录 `stats.json`），重启秒加载；首次启动断网时自动用内置句子兜底，后台重试拉取。
- **每日自动更新**：默认每天 `03:00` 检查远端版本，没变化不重复下载；主源（jsDelivr CDN）挂了会自动切官方备源。
- **兼容官方协议**：支持 `c`（多选）、`encode`（`json`/`text`/`js`）、`charset`（`utf-8`/`gbk`）、`callback`、`select`、`min_length`、`max_length`。
- **路由随便配**：默认接口在 `GET /v1`，可以改成 `/` 或同时挂多个路径（如 `/,/v1`），直接平替官方接口地址。

## 快速开始

需要 Go 1.24+。

### 本地运行

```bash
go run ./cmd/server
```

打包成单个二进制（按当前系统编译）：

```bash
# Linux / macOS
make build
./bin/hitokoto-go
```

```powershell
# Windows (PowerShell)
go build -trimpath -ldflags="-s -w" -o bin/hitokoto-go.exe ./cmd/server
.\bin\hitokoto-go.exe
```

启动后默认监听 `8080` 端口：

- 内置首页：`http://127.0.0.1:8080/`
- 一言接口：`http://127.0.0.1:8080/v1`
- 运行状态：`http://127.0.0.1:8080/status`
- 健康检查：`http://127.0.0.1:8080/healthz`

### Docker 部署

镜像里只放了极简 Alpine 运行环境，先在本机交叉编译出 Linux 静态二进制，再挂载进容器跑：

```bash
# 1. 编译 Linux 二进制（ARM64 用 make build-linux-arm64）
make build-linux

# 2. 把 bin/hitokoto-go、Dockerfile、docker-compose.yaml 传到服务器并启动
docker compose up -d --build

# 以后更新代码只需要替换 ./bin/hitokoto-go 然后重启，不用重新打镜像
docker compose restart
```

Windows PowerShell 下交叉编译 Linux 二进制（ARM64 把 `GOARCH` 改成 `arm64`）：

```powershell
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"
go build -trimpath -ldflags="-s -w" -o bin/hitokoto-go ./cmd/server
Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH
```

默认挂载 `./bin/hitokoto-go` 和 `./data`（如需自定义配置文件，额外挂载 `config.yaml` 到 `/app/config.yaml` 即可）。`Dockerfile` 默认切了阿里云 Alpine 源和 `Asia/Shanghai` 时区，海外机器按需改一下。

## 配置

不写配置文件也能直接跑。配置优先级：**环境变量 > 配置文件 > 内置默认值**。

- **环境变量**：所有配置项都能用 `APP_` 前缀覆盖；数组类项（如 `APP_SERVER_ROUTES`、`APP_CORS_ALLOW_ORIGINS`、`APP_HITOKOTO_FALLBACK_URLS`）用英文逗号分隔。
- **YAML 文件**：参考 [config.example.yaml](config.example.yaml) 新建 `config.yaml` 放在工作目录会自动读取，也可以用 `-config /path/to/config.yaml` 指定。

常用环境变量：

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `APP_SERVER_PORT` | `8080` | 监听端口 |
| `APP_SERVER_ROUTES` | `/v1` | 一言接口路径，支持多个（如 `/,/v1`），不能和 `/healthz`、`/status` 冲突 |
| `APP_SERVER_HOME_ENABLED` | `true` | 是否启用 `/` 内置首页 |
| `APP_HITOKOTO_CACHE_DIR` | `./data/hitokoto` | 句库与调用统计的本地缓存目录 |
| `APP_HITOKOTO_SYNC_ENABLED` | `true` | 是否开启每日定时同步 |
| `APP_HITOKOTO_SYNC_TIME` | `03:00` | 每天几点检查同步（24 小时制 `HH:MM`） |

举个例子：

```bash
APP_SERVER_PORT=9090 APP_SERVER_ROUTES="/,/v1" go run ./cmd/server
```

超时、日志轮转、CORS、数据源等全部配置项直接看 [config.example.yaml](config.example.yaml)。

## 接口文档

### 获取一言：`GET /v1`

路径按 `server.routes` 或 `APP_SERVER_ROUTES` 生效。

| 参数 | 可选值 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `c` | `a`~`l`（可重复传，如 `?c=a&c=h`） | 全部 | 句子分类，对应关系见[官方文档](https://developer.hitokoto.cn/sentence/#句子类型-参数) |
| `encode` | `json` / `text` / `js` | `json` | 返回格式 |
| `charset` | `utf-8` / `gbk` | `utf-8` | 返回编码 |
| `callback` | 合法 JS 标识符 | 空 | JSONP 回调名（仅 `encode=json` 生效） |
| `select` | CSS 选择器 | `.hitokoto` | 写入的目标 DOM 节点（仅 `encode=js` 生效） |
| `min_length` | 整数 ≥ 0 | `0` | 最小字数（包含） |
| `max_length` | 整数 ≥ 1 | `30` | 最大字数（包含） |

调用示例：

```bash
curl "http://127.0.0.1:8080/v1"
curl "http://127.0.0.1:8080/v1?c=a&c=h&min_length=5&max_length=25"
curl "http://127.0.0.1:8080/v1?encode=text&charset=gbk"
curl "http://127.0.0.1:8080/v1?encode=js&select=.hitokoto"
curl "http://127.0.0.1:8080/v1?encode=json&callback=onHitokoto"
```

默认 JSON 返回（响应头带 `X-Hitokoto-Version`、`X-Request-ID` 和 `Cache-Control: no-store`）：

```json
{
  "id": 1001,
  "uuid": "ea6df56b-f24f-4de0-9cd8-24c86a38c9d3",
  "hitokoto": "凡是过往，皆为序章。",
  "type": "d",
  "from": "暴风雨",
  "from_who": "莎士比亚",
  "creator": "hitokoto",
  "creator_uid": 0,
  "reviewer": 1,
  "commit_from": "web",
  "created_at": "1651298447",
  "length": 10
}
```

### 运行状态：`GET /status`

返回当前句库版本、收录句数、各分类数量、定时同步状态（`sync`）以及接口调用统计（`stats`，含累计、今日与近 30 天每日调用量）。缓存为空时返回 `503`。

### 健康检查：`GET /healthz`

供 Docker / K8s 做探活和就绪检查，返回 `status`、`service`、`version`、`time`、`request_id`。缓存为空时返回 `503`。

## 开源协议

- 本项目代码采用 [MIT License](LICENSE)。
- 句库数据来自 [`hitokoto-osc/sentences-bundle`](https://github.com/hitokoto-osc/sentences-bundle)，遵循其原有开源协议与版权声明。
