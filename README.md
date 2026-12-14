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
service_account_file = "/absolute/path/to/service-account.json"
root_folder_id = "YOUR_FOLDER_ID"
listen = "127.0.0.1:8080"
site_name = "drivebrowser"
google_export = "office"
mask = ["**/*.tmp"]
disallow = ["private/**"]
```

### 配置项一览

配置优先级从高到低依次为：**命令行参数 > 环境变量 > TOML 配置文件 > 默认值**。

| TOML 字段 | 环境变量 | 命令行参数 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `service_account_file` | `DRIVEBROWSER_SERVICE_ACCOUNT_FILE` | `--service-account-file` | 无 | Service Account JSON 文件路径，与 `service_account_base64` 互斥 |
| `service_account_base64` | `DRIVEBROWSER_SERVICE_ACCOUNT_BASE64` | 无 | 无 | Base64 编码的 Service Account JSON 内容，与 `service_account_file` 互斥 |
| `root_folder_id` | `DRIVEBROWSER_ROOT_FOLDER_ID` | `--root-folder-id` | 无（必填） | 展示根目录的 Google Drive 文件夹 ID |
| `impersonate_user` | `DRIVEBROWSER_IMPERSONATE_USER` | `--impersonate-user` | 无 | 模拟用户的邮箱 |
| `listen` | `DRIVEBROWSER_LISTEN` | `--listen` | `127.0.0.1:8080` | HTTP 监听地址 |
| `site_name` | `DRIVEBROWSER_SITE_NAME` | 无 | `drivebrowser` | 网站名称 |
| `google_export` | `DRIVEBROWSER_GOOGLE_EXPORT` | `--google-export` | `office` | Google 原生文档导出模式：`office`或 `disabled` |
| `mask` | `DRIVEBROWSER_MASK` | `--mask` | 空 | 隐藏的配路径（glob 格式） |
| `disallow` | `DRIVEBROWSER_DISALLOW` | `--disallow` | 空 | 禁止访问的路径（glob格式） |
| `footer.show_debug` | `DRIVEBROWSER_FOOTER_SHOW_DEBUG` | 无 | `false` | 是否在页脚展示 commit hash、构建时间与 Go 版本等调试信息 |
| `footer.custom_html` | `DRIVEBROWSER_FOOTER_CUSTOM_HTML` | 无 | 空 | 页脚自定义 HTML 片段（可用于免责声明、站点说明或统计脚本） |
| 无 | `DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS` | 无 | `false` | 是否放宽 `Content-Security-Policy` 以允许页脚中的自定义内联/外链脚本执行（仅支持环境变量开启） |
| 无 | `DRIVEBROWSER_AB_VERSION` | 无 | 空 | 页脚展示的 A/B 测试版本标识，未设置时不渲染 |
| `ui.size_unit` | `DRIVEBROWSER_UI_SIZE_UNIT` | 无 | `iec` | 文件大小单位制：`iec`（1024，`KiB`/`MiB` 等）或 `si`（1000，`KB`/`MB` 等） |
| `ui.size_max_unit` | `DRIVEBROWSER_UI_SIZE_MAX_UNIT` | 无 | `T` | 文件大小最大进位单位：`G`、`T` 或 `P` |
| `ui.size_precision` | `DRIVEBROWSER_UI_SIZE_PRECISION` | 无 | `2` | 文件大小保留的小数位数：`0`、`1` 或 `2` |
| `ui.home_title_mode` | `DRIVEBROWSER_UI_HOME_TITLE_MODE` | 无 | `root_and_site` | 根目录页面标题模式：`site`、`root` 或 `root_and_site` |
| `ui.title_separator` | `DRIVEBROWSER_UI_TITLE_SEPARATOR` | 无 | `·` | 页面 `<title>` 中目录标题与网站名称之间的分隔符（前后空格由程序自动补全，不支持设置为无空格；支持 `\uXXXX` 写法如 `\u00b7`） |
| `ui.breadcrumb_root_mode` | `DRIVEBROWSER_UI_BREADCRUMB_ROOT_MODE` | 无 | `custom` | 面包屑根节点展示模式：`custom`（使用自定义文案）、`site`（网站名称）或 `root`（根目录名） |
| `ui.breadcrumb_root_text` | `DRIVEBROWSER_UI_BREADCRUMB_ROOT_TEXT` | 无 | `Home` | `ui.breadcrumb_root_mode` 为 `custom` 时面包屑根节点的显示文案 |
| `ui.fixed_row_height` | `DRIVEBROWSER_UI_FIXED_ROW_HEIGHT` | 无 | `true` | 是否固定目录列表行高并对过长文件名显示单行省略号 |
| `public.dir` | `DRIVEBROWSER_PUBLIC_DIR` | 无 | 空 | 公共静态文件目录（运行时读取，支持覆盖 `robots.txt`、`llms.txt`、`favicon.svg` 等；不存在时回退至内置默认值） |

注：
1. `--mask` 和 `--disallow` 可重复传入多个参数，传入空值可清空已有规则；`DRIVEBROWSER_MASK` 和 `DRIVEBROWSER_DISALLOW` 值需为 JSON 字符串数组（例如 `'["**/*.tmp"]'`）。
2. `--mask` 匹配的文件（夹）将不展示在目录列表中，但依然可通过 URL 下载。
3. `--disallow` 匹配的文件（夹）既不展示在目录列表中，也会被禁止下载（返回 404）。
4. `footer.*` 配置归属 TOML 的 `[footer]` 子表，可通过对应的 `DRIVEBROWSER_FOOTER_*` 环境变量覆盖，不提供命令行参数。`DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS` 与 `DRIVEBROWSER_AB_VERSION` 仅支持通过环境变量配置。
5. `ui.*` 配置归属 TOML 的 `[ui]` 子表，均可通过对应的 `DRIVEBROWSER_UI_*` 环境变量覆盖，不提供命令行参数。
6. `public.dir` 归属 TOML 的 `[public]` 子表，可通过 `DRIVEBROWSER_PUBLIC_DIR` 环境变量覆盖，不提供命令行参数。内置路由（`/_/`、`/assets/`、`/schema/`、`/healthz`、`/readyz`）优先级高于公共静态文件，无法被外部文件覆盖。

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
启动后在浏览器中打开 [http://127.0.0.1:8080/_/](http://127.0.0.1:8080/_/) 即可浏览目录。

如需查看所有命令行参数，可运行 `./drivebrowser --help`。

### 使用 systemd
仓库中已提供参考服务文件 [systemd/drivebrowser.service](systemd/drivebrowser.service)。根据实际部署环境调整其中的二进制路径、配置文件路径与运行用户后，即可交由 systemd 托管运行。

### 使用 Docker
镜像会通过 GitHub Actions 自动构建多架构版本（`linux/amd64`、`linux/arm64`）并发布至 `ghcr.io/luotianyi-dev/drivebrowser`。

直接运行已发布镜像（以通过环境变量传入配置为例）：
```sh
docker run --rm -p 8080:8080 \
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
http://127.0.0.1:8080/_/
```

对应的 JSON Schema 可通过 `/schema/fs-content` 端点获取。

## 反向代理与安全提示
- **访问控制**：drivebrowser 不内置任何应用层认证功能。在向其他用户公开服务前，请务必通过反向代理配置认证与访问控制，或仅在受信任网络中监听。
- **反向代理请求头**：程序会识别 `Forwarded` 与 `X-Forwarded-Proto` 请求头，以便在 JSON 目录列表中生成正确的外部访问地址。
- **自定义页脚与 CSP 放宽风险**：`footer.custom_html` 会按原始 HTML 渲染到所有目录页和错误页的 `<footer>` 中，请仅配置可信内容。默认情况下，服务会发送严格的 `Content-Security-Policy`（禁止内联脚本与外部脚本加载），因此纯免责声明或静态链接无需放宽策略；仅在确实需要运行访问统计等自定义脚本时，再通过 `DRIVEBROWSER_FOOTER_ALLOW_UNSAFE_SCRIPTS=true` 显式放宽 CSP。开启后会允许内联脚本及外部脚本/样式/连接，会降低浏览器对 XSS 与第三方脚本供应链风险的防护能力。
