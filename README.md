# SearchLiteBackend

面向 Android 客户端 **搜索 Lite（SearchLite）** 的轻量化、可自托管开源配套后端服务。同时提供 **Go + 纯 Go SQLite（零 CGo，单文件部署）** 与 **Netlify Functions v2（Serverless 零运维 + 自动 HTTPS）** 双运行时实现，共享同一套种子数据、契约测试与规范 REST 接口。

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)

---

## 功能特性

- **搜索引擎联想、自动探测与自定义收录**
  - 内置精选 **51 个** 主流安全 HTTPS 搜索引擎（覆盖通用搜索、百科学术、开发开源、视频社区、音乐、购物、词典翻译、地图与应用商店，支持中文名、拼音、首字母、别名与 URL 模糊匹配）。
  - **浏览器级站内搜索自动发现（零手工维护）**：当用户在客户端输入未收录的网站域名/网址（如 `archlinux.org`、`rubygems.org`）或网站关键词（如 `Arch Linux`、`GitLab`）时，后端自动通过 **Wikidata 官方站点解析 + OpenSearch XML + Schema.org SearchAction (JSON-LD) + HTML 搜索表单提取** 实时发现原生 `%s` 站内搜索模板，直接无缝返回给 `GET /api/v1/search-providers` 联想列表（也可通过 `GET /api/v1/search-providers/discover?key=...` 或 `/submit` 网页「探测」按钮调用）。内置 SSRF 防护、超时与体积限制、24h 正缓存 / 10m 负缓存及每 IP 限流。
  - 提供规范 REST 接口 `GET/POST /api/v1/search-providers`、`GET /api/v1/search-providers/discover` 与响应式提交页面 `GET /submit`（标准 UTF-8 查询参数）。
  - 支持 `AUTO_APPROVE` 开关（个人自托管默认开启，提交即生效）及 `ADMIN_TOKEN` 审核管理接口，内置每 IP 限流、防重与 URL 安全校验。
- **中国城市检索**
  - 内置 423 个中国城市数据（直辖市及主要区、全部地级市、港澳台主要城市与自治州别名，含 9 位中国天气网城市 ID、拼音、首字母与经纬度）。
  - 提供 `GET /api/v1/cities?key={q}`，精准匹配优先排序。
- **100% HTTPS 开放气象数据架构（零 API Key）**
  - 提供 `GET /api/v1/weather?key={cityNameOrId}` 与 `GET /api/v1/weather/{cityId}`，输出客户端完整的 `WeatherV2` 结构。
  - **主上游（并行拉取）**：同时并发请求 [Open-Meteo Forecast](https://open-meteo.com/)（含实时天气、7 天高低温、日出日落及每日主导风向/最大风速）与 [Open-Meteo Air Quality](https://open-meteo.com/en/docs/air-quality-api)（真实 `us_aqi`、`pm2_5`、`pm10`、`co`、`no2`、`so2`、`o3`）。空气质量采用 Best-Effort 策略：永不阻塞或导致天气失败，有真实数据时映射中文等级（`优 / 良 / 轻度污染 / 中度污染 / 重度污染 / 严重污染`），不可用时诚实回退为 `aqi: "--", quality: ""`。
  - **自动回退上游**：当 Open-Meteo Forecast 不可用时，自动切换至 [MET Norway Locationforecast 2.0](https://api.met.no/weatherapi/locationforecast/2.0/documentation)（携带合规 `User-Agent`，按东八区聚合为实时 + 7 天预报，并自动结合已成功的并行空气质量数据）。
  - **过期缓存兜底（Stale-Cache Fallback）**：默认本地缓存 30 分钟；当缓存过期且所有上游均暂时不可用时，自动返回最近的过期缓存数据而非直接报错 `{"status":-1}`。
- **可选私有访问密码（`SERVER_PASSWORD`）**
  - 默认留空保持开放；配置后对 `/healthz` 及所有公开查询/提交接口启用恒定时间（SHA-256 + `ConstantTimeCompare` / `timingSafeEqual`）密码校验。
  - 仅接受请求头 `X-Server-Password` 或 `Authorization: Bearer <pw>`，严禁 URL 查询参数传密；与 `/api/v1/admin/*` 使用的 `ADMIN_TOKEN` 完全隔离，互不冲突。

---

## 快速部署

### 方式一：Docker Compose（推荐，VPS / NAS 自托管）

```bash
cp .env.example .env
# 可选：编辑 .env 设置 SERVER_PASSWORD（私有访问密码）或 ADMIN_TOKEN（管理员令牌）
docker compose up -d --build
```

> 内置容器 `HEALTHCHECK` 会自动检测 `$SERVER_PASSWORD`：配置密码时自动附带 `X-Server-Password` 请求头检查 `/healthz`，不会误报 `unhealthy`。

验证服务状态：

```bash
# 未设置 SERVER_PASSWORD 时：
curl http://127.0.0.1:8080/healthz
curl "http://127.0.0.1:8080/api/v1/cities?key=%E5%8C%97%E4%BA%AC"
curl "http://127.0.0.1:8080/api/v1/weather?key=%E5%8C%97%E4%BA%AC"

# 设置了 SERVER_PASSWORD 时：
curl -H "X-Server-Password: your-password" http://127.0.0.1:8080/healthz
```

公网部署建议前置 Caddy / Nginx 启用 HTTPS（Android 9+ 默认禁止明文 HTTP 请求）。

### 方式二：Go 单二进制编译运行

需要 Go 1.25+（纯 Go SQLite，无需 GCC / CGo）：

```bash
go build -o searchlite-backend ./cmd/server
./searchlite-backend
```

### 方式三：Netlify Serverless 一键部署（零运维 + 自动 HTTPS）

仓库内置原生 **Netlify Functions v2**（Node.js 20+ 与 `@netlify/blobs` 持久化），无需维护服务器即可获得免费 HTTPS 域名。

#### 一键按钮部署

[![Deploy to Netlify](https://www.netlify.com/img/deploy/button.svg)](https://app.netlify.com/start/deploy?repository=https://github.com/gengyj16/SearchLiteBackend)

#### 使用 Netlify CLI 部署

```bash
# 1. 安装依赖并运行契约测试
npm install
npm test

# 2. 登录并创建你自己的站点（站点名需全局唯一）
npm install -g netlify-cli@latest
netlify login
netlify sites:create --name <your-site-name>

# 3. 可选：配置私有访问密码或管理员令牌
netlify env:set SERVER_PASSWORD "your-server-password"
netlify env:set ADMIN_TOKEN "your-admin-token"

# 4. 部署到生产环境
netlify deploy --prod --dir public
```

部署完成后，访问 `https://<your-site-name>.netlify.app` 即可查看站点概览与接口地址。

> 说明：Netlify 模式下使用 **Netlify Blobs** 持久化用户提交的搜索引擎与天气缓存（本地单测或脱离 Netlify 运行时自动降级为内存存储）；Docker / VPS 部署的 Go + SQLite 服务不受任何影响。

---

## 访问密码与安全机制（`SERVER_PASSWORD` & `ADMIN_TOKEN`）

| 机制 | 环境变量 | 生效范围 | 鉴权请求头 | 说明 |
|---|---|---|---|---|
| 私有访问密码 | `SERVER_PASSWORD` | `/healthz`（含 `HEAD`）、搜索联想/提交、城市查询、天气查询 | `X-Server-Password: <pw>`（优先）或 `Authorization: Bearer <pw>` | 留空不启用；校验失败返回 HTTP `401` JSON + `WWW-Authenticate` + `Cache-Control: no-store`；校验通过的响应附带 `Cache-Control: private, no-store` 防止 CDN 缓存泄露。 |
| 网页提交页 | *(受 `SERVER_PASSWORD` 联动)* | `GET /submit` | 页面保持 `200 OK`（`Cache-Control: no-store`） | 当服务端启用 `SERVER_PASSWORD` 时，页面自动渲染密码输入框，提交时通过 `X-Server-Password` 请求头发送，绝不在 HTML 或 URL 中暴露密码。 |
| 管理员审核 | `ADMIN_TOKEN` | `/api/v1/admin/*` | `Authorization: Bearer <token>` 或 `X-Admin-Token: <token>` | 仅受 `ADMIN_TOKEN` 保护，与 `SERVER_PASSWORD` 完全隔离；留空则返回 `503` 禁用管理接口。 |

---

## 环境变量

| 变量名 | 默认值 | 说明 |
|---|---|---|
| `ADDR` | `:8080` | Go 服务监听地址 |
| `DB_PATH` | `./data/searchlite.db` | Go SQLite 数据库文件路径（自动创建父目录） |
| `AUTO_APPROVE` | `true` | 公开提交的搜索引擎是否自动审核通过 |
| `SERVER_PASSWORD` | *(空)* | 可选私有访问密码；留空则开放访问 |
| `ADMIN_TOKEN` | *(空)* | 管理员接口鉴权令牌；留空则禁用 `/api/v1/admin/*` |
| `WEATHER_CACHE_TTL` | `30m` | 天气缓存有效期（Go duration 格式，如 `30m`、`1h`） |
| `WEATHER_UPSTREAM_TIMEOUT` | `5s`（Go）/ `4.5s`（Netlify） | 单次上游气象请求超时时间 |
| `OPEN_METEO_URL` | `https://api.open-meteo.com/v1/forecast` | 主天气预报上游地址（HTTPS） |
| `OPEN_METEO_AQ_URL` | `https://air-quality-api.open-meteo.com/v1/air-quality` | 并行空气质量上游地址（HTTPS） |
| `MET_NORWAY_URL` | `https://api.met.no/weatherapi/locationforecast/2.0/compact` | 备用天气预报上游地址（HTTPS） |
| `WEATHER_USER_AGENT` | `SearchLiteBackend/1.0 (+https://github.com/gengyj16/SearchLiteBackend)` | 请求气象上游时携带的 `User-Agent` |
| `SUBMIT_RATE_LIMIT_PER_MIN` | `10` | 每 IP 每分钟公开提交上限（鉴权通过后计次） |
| `AUTO_DISCOVER` | `true` | 是否启用未收录网站的站内搜索自动发现 |
| `DISCOVER_CACHE_TTL` | `24h` | 站内搜索自动发现结果缓存有效期（未命中缓存 10 分钟） |
| `DISCOVER_TIMEOUT` | `3s` | 单次自动探测 HTTP 请求超时时间 |
| `DISCOVER_RATE_LIMIT_PER_MIN` | `30` | 每 IP 每分钟自动探测上限 |
| `WIKIDATA_API_URL` | `https://www.wikidata.org/w/api.php` | 关键词反查网站官方地址使用的 Wikidata API |

---

## 接口一览

完整 OpenAPI 3.1 规范见 [`openapi.yaml`](./openapi.yaml)。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` / `HEAD` | `/healthz` | 健康检查（若开启 `SERVER_PASSWORD` 同步校验密码） |
| `GET` | `/api/v1/search-providers?key={q}` | 搜索引擎联想（未命中时自动触发站内搜索发现，`discover=0` 可关闭） |
| `GET` | `/api/v1/search-providers/discover?key={q}` | 站内搜索自动探测（支持域名、URL 或网站关键词，返回发现来源与模板） |
| `POST` | `/api/v1/search-providers` | 提交自定义搜索引擎（支持 JSON 与表单） |
| `GET` | `/submit?name={n}&url={u}` | 搜索引擎提交网页（标准 UTF-8 参数） |
| `GET` | `/api/v1/cities?key={q}` | 城市查询（返回 `[{"id":"CN101010100","name":"北京"}]`） |
| `GET` | `/api/v1/weather?key={cityNameOrId}` | 按城市名/拼音/ID 查天气 |
| `GET` | `/api/v1/weather/{cityId}` | 按 9 位城市 ID 查天气（Pixel 小部件路由） |
| `GET` | `/api/v1/admin/search-providers` | 管理员查看全部/待审引擎（需 `ADMIN_TOKEN`） |
| `POST` | `/api/v1/admin/search-providers` | 管理员新增或审核通过引擎（需 `ADMIN_TOKEN`） |
| `POST` | `/api/v1/admin/search-providers/{id}/approve` | 管理员按 ID 审核通过引擎（需 `ADMIN_TOKEN`） |
| `DELETE` | `/api/v1/admin/search-providers/{id}` | 管理员删除引擎（支持路径 `{id}` 或 `?id=`，需 `ADMIN_TOKEN`） |

---

## 在搜索 Lite Android 客户端中配置

1. 打开 **搜索 Lite** → **设置** → **自定义后端地址**。
2. 填入你部署的服务根地址（不含末尾斜杠，例如 `https://<your-site-name>.netlify.app` 或 `https://searchlite.example.com`）。
3. 如果服务端设置了 `SERVER_PASSWORD`，在同一对话框中填写对应的 **访问密码**（客户端将通过 `X-Server-Password` 请求头自动携带）。
4. 点击 **测试连接**，应用会请求 `GET {baseUrl}/healthz` 验证连通性与密码是否正确。
5. 配置完成后即可启用云端搜索引擎联想与分享、搜索框实时天气卡片（如输入 `北京天气`）以及桌面 Pixel 天气小部件。

---

## 管理员操作示例

设置 `ADMIN_TOKEN=your-secret` 启动后，通过 `Authorization: Bearer <token>` 或 `X-Admin-Token: <token>` 调用管理接口：

```bash
# 查看待审核引擎
curl -H "Authorization: Bearer your-secret" \
  "http://127.0.0.1:8080/api/v1/admin/search-providers?status=pending"

# 审核通过指定 ID
curl -X POST -H "Authorization: Bearer your-secret" \
  "http://127.0.0.1:8080/api/v1/admin/search-providers/52/approve"

# 管理员直接新增引擎
curl -X POST -H "Authorization: Bearer your-secret" \
  -H "Content-Type: application/json" \
  -d '{"name":"SearXNG","url":"https://searx.example.com/search?q=%s","aliases":"searx","isSafe":1}' \
  "http://127.0.0.1:8080/api/v1/admin/search-providers"

# 删除指定 ID
curl -X DELETE -H "Authorization: Bearer your-secret" \
  "http://127.0.0.1:8080/api/v1/admin/search-providers/52"
```

---

## 开发与测试

```bash
# Go + SQLite 后端静态检查与竞态测试
go vet ./...
go test -race -count=1 ./...
go build ./cmd/server

# Netlify Functions v2 适配层测试
npm test
```

---

## 开放数据致谢与开源协议

- 气象预报与空气质量数据默认来自 [Open-Meteo](https://open-meteo.com/)，备用气象预报数据来自 [MET Norway](https://www.met.no/)（CC BY 4.0）。
- 本项目基于 [MIT License](./LICENSE) 开源。
