# drivebrowser

drivebrowser 可以将指定的 Google Drive 文件夹发布为只读 Web 目录。它提供以下功能：

- 服务端渲染的 HTML 浏览/下载页面，不依赖浏览器渲染页面
- JSON 格式的 REST API 
- 流式文件下载（支持断点续传）
- 下载时将 Google Docs、Sheets、Slides 自动导出为 Office 文档

## 准备工作

在运行 drivebrowser 之前，你需要准备以下信息：

1. **Service Account 凭据** —
   请在 Google Cloud 控制台创建 Service Account，并保存 JSON 格式的凭据。可以将需要公开的目录共享给该 Service Account；或者使用 `impersonate_user` 模式模拟用户。
2. **目标文件夹 ID（`root_folder_id`）** —
   在 Google Drive 网页端打开目标文件夹，地址栏中 `/folders/` 后面的字符串即为文件夹 ID。
3. **模拟用户 (`impersonate_user`)** —
   如果使用 `impersonate_user`，请在 Google Workspace 对 Service Account 授予「全网域权限」，并授权 `https://www.googleapis.com/auth/drive.readonly` 权限。

## 配置说明

drivebrowser 默认读取当前工作目录下的 `drivebrowser.toml`，也可以通过 `--config` 参数或 `DRIVEBROWSER_CONFIG` 环境变量指定配置文件路径。

配置示例（`drivebrowser.toml`）：

```toml
[server]
listen = "127.0.0.1:6742"
public_directory = ""
strict_csp = true

[google]
service_account_file = "/absolute/path/to/service-account.json"
root_folder_id = "YOUR_FOLDER_ID"
native_export = "office"

[rules]
mask = ["**/*.tmp"]
disallow = ["private/**"]

[ui]
site_name = "drivebrowser"
```

### 配置项一览

配置优先级从高到低依次为：**命令行参数 > 环境变量 > TOML 配置文件 > 默认值**。

#### `[server]`

| TOML 字段 | 环境变量 | 命令行参数 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `listen` | `DRIVEBROWSER_LISTEN` | `--listen` | `127.0.0.1:6742` | HTTP 监听地址 |
| `public_directory` | `DRIVEBROWSER_PUBLIC_DIRECTORY` | `--public-directory` | 空 | 公共静态文件目录（运行时读取，支持托管任意公共文件并覆盖内置 `robots.txt`、`favicon.svg`；不存在时回退至内置默认值） |
| `strict_csp` | `DRIVEBROWSER_STRICT_CSP` | `--strict-csp` | `true` | 是否启用严格的 `Content-Security-Policy`（设为 `false` 可放宽限制以允许页脚中的自定义内联/外链脚本执行） |
| `download_domains` | `DRIVEBROWSER_DOWNLOAD_DOMAINS` | `--download-domain` | 空 | 允许在目录页下拉框中选择的文件下载域名白名单（每项支持 `host[:port]` 或 `http(s)://host[:port]`，省略协议时跟随当前页面协议） |

注：
- 内置路由（`/_/`、`/assets/`、`/schema/`、`/healthz`、`/readyz`）优先级高于 `public_directory` 中的公共静态文件，无法被外部文件覆盖。
- 在 TOML 中填写 `public_directory` 相对路径时，相对于配置文件所在目录解析。
- 命令行关闭 `strict_csp` 需使用 `--strict-csp=false`。
- `--download-domain` 可重复传入多个参数，传入空值可清空；`DRIVEBROWSER_DOWNLOAD_DOMAINS` 使用逗号分隔（例如 `dl1.example.com,https://dl2.example.com`）。切换下载域名仅改写文件下载链接并保存在 Cookie 中，不影响目录浏览域名。

#### `[google]`

| TOML 字段 | 环境变量 | 命令行参数 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `service_account_file` | `DRIVEBROWSER_SERVICE_ACCOUNT_FILE` | `--service-account-file` | 无 | Service Account JSON 文件路径，与 `service_account_base64` 互斥 |
| `service_account_base64` | `DRIVEBROWSER_SERVICE_ACCOUNT_BASE64` | 无 | 无 | Base64 编码的 Service Account JSON 内容，与 `service_account_file` 互斥 |
| `impersonate_user` | `DRIVEBROWSER_IMPERSONATE_USER` | `--impersonate-user` | 无 | 模拟用户的邮箱 |
| `root_folder_id` | `DRIVEBROWSER_ROOT_FOLDER_ID` | `--root-folder-id` | 无（必填） | 展示根目录的 Google Drive 文件夹 ID |
| `native_export` | `DRIVEBROWSER_NATIVE_EXPORT` | `--native-export` | `office` | Google 原生文档导出模式：`office` 或 `disabled` |

注：
- 在 TOML 中填写 `service_account_file` 相对路径时，相对于配置文件所在目录解析。

#### `[rules]`

| TOML 字段 | 环境变量 | 命令行参数 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `mask` | `DRIVEBROWSER_MASK` | `--mask` | 空 | 隐藏的路径（glob 格式） |
| `disallow` | `DRIVEBROWSER_DISALLOW` | `--disallow` | 空 | 禁止访问的路径（glob 格式） |

注：
- `--mask` 和 `--disallow` 可重复传入多个参数，传入空值可清空已有规则；`DRIVEBROWSER_MASK` 和 `DRIVEBROWSER_DISALLOW` 值需为 JSON 字符串数组（例如 `'["**/*.tmp"]'`）。
- `mask` 匹配的文件（夹）将不展示在目录列表中，但依然可通过 URL 下载。
- `disallow` 匹配的文件（夹）既不展示在目录列表中，也会被禁止下载（返回 404）。
- 启用目录缓存后，文件夹大小统计与后台扫描会自动跳过被 `mask` 与 `disallow` 匹配的路径；直接通过 URL 访问 `mask` 路径时仍会按需单层查询并正常提供下载。

#### `[ui]`

`[ui]` 下的配置均不提供命令行参数。

| TOML 字段 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `site_name` | `DRIVEBROWSER_UI_SITE_NAME` | `drivebrowser` | 网站名称 |
| `title_separator` | `DRIVEBROWSER_UI_TITLE_SEPARATOR` | `·` | 页面 `<title>` 中目录标题与网站名称之间的分隔符（前后空格由程序自动补全，不支持设置为无空格；支持 `\uXXXX` 写法如 `\u00b7`） |
| `title_home_mode` | `DRIVEBROWSER_UI_TITLE_HOME_MODE` | `default` | 根目录页面（`/_/`）的 `<title>` 与 `<h1>` 显示模式：`default`（`<title>` 显示「根目录名 + 分隔符 + 网站名」，`<h1>` 显示根目录名）、`site_name`（均为网站名）或 `root`（均为根目录名） |
| `breadcrumb_home_mode` | `DRIVEBROWSER_UI_BREADCRUMB_HOME_MODE` | `custom` | 面包屑根节点展示模式：`custom`（使用自定义文案）、`site`（网站名称）或 `root`（根目录名） |
| `breadcrumb_home_text` | `DRIVEBROWSER_UI_BREADCRUMB_HOME_TEXT` | `首页` | `breadcrumb_home_mode` 为 `custom` 时面包屑根节点的默认显示文案（作为多语言回退值；未自定义时随当前语言自动翻译） |
| `filelist_height_fixed` | `DRIVEBROWSER_UI_FILELIST_HEIGHT_FIXED` | `true` | 是否固定目录列表行高并对过长文件名显示单行省略号 |
| `filelist_size_unit_si` | `DRIVEBROWSER_UI_FILELIST_SIZE_UNIT_SI` | `true` | 是否使用 SI 十进制文件大小单位（`true` 为 1000 进制 `KB`/`MB` 等；`false` 为 1024 进制 `KiB`/`MiB` 等） |
| `filelist_size_max_unit` | `DRIVEBROWSER_UI_FILELIST_SIZE_MAX_UNIT` | `T` | 文件大小最大进位单位：`G`、`T` 或 `P` |
| `filelist_size_precision` | `DRIVEBROWSER_UI_FILELIST_SIZE_PRECISION` | `2` | 文件大小保留的小数位数：`0`、`1` 或 `2` |
| `footer_show_debug_info` | `DRIVEBROWSER_UI_FOOTER_SHOW_DEBUG_INFO` | `false` | 是否在页脚展示 commit hash、构建时间与 Go 版本等调试信息 |
| `footer_custom_html` | `DRIVEBROWSER_UI_FOOTER_CUSTOM_HTML` | 空 | 页脚自定义 HTML 片段，与 `footer_custom_html_file` 互斥 |
| `footer_custom_html_file` | `DRIVEBROWSER_UI_FOOTER_CUSTOM_HTML_FILE` | 空 | 页脚自定义 HTML 文件路径（启动时读取），与 `footer_custom_html` 互斥 |
| `footer_abtest_hint_text` | `DRIVEBROWSER_UI_FOOTER_ABTEST_HINT_TEXT` | 空 | 页脚展示的 A/B 测试版本标识，未设置时不渲染 |

注：
- 在 TOML 中填写 `footer_custom_html_file` 相对路径时，相对于配置文件所在目录解析。

#### `[i18n.<lang>]`

页面支持简体中文（`zh-Hans`，默认回退语言）、繁體中文（`zh-Hant`）与英文（`en`），默认按 `Accept-Language` 自动识别，并可通过顶部导航栏切换（保存在 Cookie 中）。`[ui]` 下的 `site_name` 与 `breadcrumb_home_text` 作为回退配置，可在 `[i18n.<lang>]` 下按语言覆盖（不提供命令行参数）：

| TOML 节与字段 | 环境变量 | 说明 |
| --- | --- | --- |
| `[i18n.en] site_name` | `DRIVEBROWSER_I18N_EN_SITE_NAME` | 英文界面下的网站名称 |
| `[i18n.en] breadcrumb_home_text` | `DRIVEBROWSER_I18N_EN_BREADCRUMB_HOME_TEXT` | 英文界面下的面包屑根节点文案 |
| `[i18n.zh-Hans] site_name` | `DRIVEBROWSER_I18N_ZH_HANS_SITE_NAME` | 简体中文界面下的网站名称 |
| `[i18n.zh-Hans] breadcrumb_home_text` | `DRIVEBROWSER_I18N_ZH_HANS_BREADCRUMB_HOME_TEXT` | 简体中文界面下的面包屑根节点文案 |
| `[i18n.zh-Hant] site_name` | `DRIVEBROWSER_I18N_ZH_HANT_SITE_NAME` | 繁體中文界面下的网站名称 |
| `[i18n.zh-Hant] breadcrumb_home_text` | `DRIVEBROWSER_I18N_ZH_HANT_BREADCRUMB_HOME_TEXT` | 繁體中文界面下的面包屑根节点文案 |

#### `[cache]`

`[cache]` 下的配置用于目录树元数据缓存、校验文件预览缓存与文件夹大小统计，均不提供命令行参数。

| TOML 字段 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `backend` | `DRIVEBROWSER_CACHE_BACKEND` | `memory` | 缓存后端：`memory`（内存 KV 缓存）或 `none`（关闭缓存，文件夹大小显示为 `—`） |
| `ttl` | `DRIVEBROWSER_CACHE_TTL` | `10m` | 目录元数据逻辑过期时间（Soft TTL，如 `10m`、`1h`；过期后立即返回旧缓存并在后台异步刷新） |
| `scan_interval` | `DRIVEBROWSER_CACHE_SCAN_INTERVAL` | `30m` | 后台全量目录树扫描与文件夹大小汇总间隔（设为 `0` 或 `0s` 则仅在启动时后台扫描一次） |
| `scan_concurrency` | `DRIVEBROWSER_CACHE_SCAN_CONCURRENCY` | `4` | 后台扫描请求 Google Drive API 的并发数（`1`～`64`） |

## 运行方式
### 直接运行
准备好 `drivebrowser.toml` 后，在终端执行：
```sh
./drivebrowser
```
或者显式指定配置文件路径：
```sh
./drivebrowser --config /path/to/drivebrowser.toml
```
启动后在浏览器中打开 [http://127.0.0.1:6742/_/](http://127.0.0.1:6742/_/) 即可浏览目录。

如需查看所有命令行参数，可运行 `./drivebrowser --help`。

### 使用 systemd
仓库中已提供参考服务文件 [systemd/drivebrowser.service](systemd/drivebrowser.service)。根据实际部署环境调整其中的二进制路径、配置文件路径与运行用户后，即可交由 systemd 托管运行。

### 使用 Docker
镜像会通过 GitHub Actions 自动构建多架构版本（`linux/amd64`、`linux/arm64`）并发布至 `ghcr.io/luotianyi-dev/drivebrowser`。

直接运行已发布镜像（以通过环境变量传入配置为例）：
```sh
docker run --rm -p 6742:6742 \
  -e DRIVEBROWSER_ROOT_FOLDER_ID=YOUR_FOLDER_ID \
  -e DRIVEBROWSER_SERVICE_ACCOUNT_BASE64=... \
  ghcr.io/luotianyi-dev/drivebrowser:main
```

或本地自行构建镜像：
```sh
docker build -t drivebrowser:local .
```

### 自行构建
构建 drivebrowser 需要 **Go 1.26 或更高版本**。
```sh
make build
make build-all
make test
make lint
```
或者直接使用 `go` 命令：
```sh
go build -o drivebrowser .
go test ./...
```

## JSON 目录接口
drivebrowser 提供了 REST JSON API。向任意目录路径发送包含特定 `Accept` 请求头的请求即可获取 JSON 格式的目录列表：

```sh
curl -H \
'Accept: application/prs.drivebrowser-fs-content+json' \
http://127.0.0.1:6742/_/
```

对应的 JSON Schema 可通过 `/schema/fs-content` 端点获取。

## 反向代理与安全提示
- **访问控制**：drivebrowser 不内置任何应用层认证功能。在向其他用户公开服务前，请务必通过反向代理配置认证与访问控制，或仅在受信任网络中监听。
- **反向代理请求头**：程序会识别 `Forwarded` 与 `X-Forwarded-Proto` 请求头，以便在 JSON 目录列表中生成正确的外部访问地址。
- **自定义页脚与 CSP 放宽风险**：`ui.footer_custom_html` 与 `ui.footer_custom_html_file` 会按原始 HTML 渲染到所有目录页和错误页的 `<footer>` 中，请仅配置可信内容。默认情况下 `server.strict_csp = true`，服务会发送严格的 `Content-Security-Policy`（禁止内联脚本与外部脚本加载），因此纯免责声明或静态链接无需放宽策略；仅在确实需要运行访问统计等自定义脚本时，再通过 `server.strict_csp = false`、`DRIVEBROWSER_STRICT_CSP=false` 或 `--strict-csp=false` 显式放宽 CSP。关闭严格 CSP 后会允许内联脚本及外部脚本/样式/连接，会降低浏览器对 XSS 与第三方脚本供应链风险的防护能力。
