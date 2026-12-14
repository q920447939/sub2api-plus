# BEpusdt 原生 USDT 支付接入与运维指南

`sub2api-plus` 原生集成了 [BEpusdt](https://github.com/v03413/bepusdt)（`v03413/bepusdt:latest`）作为一等公民支付服务商（Provider Key: `bepusdt`），纯 Go 标准库实现，无任何外部或 GPLv3 Go SDK 依赖。

---

## 1. 架构与核心特性

```
浏览器用户 ──▶ Sub2API-Plus ──(内网 http://bepusdt:8080)──▶ BEpusdt 容器
    │                                                           │
    └──── 跳转公网收银台 (checkoutBaseUrl /pay/checkout/...) ────┘
                                                                │
Sub2API-Plus ◀──(Webhook POST /api/v1/payment/webhook/bepusdt)──┘
```

- **全链路 `USD` 1:1 计价结算**：
  - 站内前端展示单一 `USDT` 支付按钮，币种固定为 `USD`。
  - 无论**余额充值**还是**订阅套餐**，使用 `bepusdt` 时严格按 `1:1` USD 计价与入账，自动忽略全局 CNY 渠道的 `BalanceRechargeMultiplier`（例如 `0.14` 等汇率系数不会作用到 `USDT` 订单）。
- **不支持自动退款**：链上转账不可逆，`bepusdt` 在后端接口、服务商配置及管理界面均禁用自动退款。
- **内网建单 + 公网收银台对齐**：`sub2api` 通过 Docker 内网（`http://bepusdt:8080`）向 BEpusdt 发起建单/取消请求；返回的 `PayURL` 会按 `checkoutBaseUrl` 重写为公网 HTTPS 收银台地址，无需将 BEpusdt 的管理后台直接暴露到公网。

---

## 2. Docker Compose 编排与初始化

### 2.1 服务定义说明

两个编排文件均已内置 `bepusdt` 服务，且**不让 `sub2api` 强依赖 `bepusdt`**（即使暂未启用 USDT 支付，主服务也可正常启动）：

| 文件 | 网络 | 宿主机端口绑定（默认仅本机） | 数据持久化 |
|---|---|---|---|
| `deploy/docker-compose.plus.yml`（生产） | `sub2api-network` | `${BEPUSDT_BIND_HOST:-127.0.0.1}:${BEPUSDT_PORT:-8088}:8080` | `./bepusdt_data:/var/lib/bepusdt:Z` |
| `deploy/docker-compose.plus-local.yml`（本地构建测试） | 默认 compose 内网 | `${BEPUSDT_BIND_HOST:-127.0.0.1}:${BEPUSDT_PORT:-8088}:8080` | `sub2api-plus-bepusdt-data:/var/lib/bepusdt` |

> 默认绑定 `127.0.0.1:8088` 既避免与 `sub2api` 的 `8080` 端口冲突，也防止 BEpusdt 管理后台和未鉴权端口直接暴露在公网 IP 上。

### 2.2 首次启动与获取初始凭据

以生产环境为例（在 `deploy/` 目录执行，先确保 `.env` 中已设置 `POSTGRES_PASSWORD`）：

```bash
docker compose -f docker-compose.plus.yml up -d bepusdt
docker compose -f docker-compose.plus.yml logs bepusdt
```

首次初始化时，BEpusdt 日志会打印一次性的管理员凭据与 API 对接令牌（**请立即保存**）：
- 登录账号、登录密码
- **安全入口**（随机路径，如 `/0a40e5358a`）
- **API 对接令牌**（`apiToken`）

如果忘记管理员密码，可通过内置命令重置：

```bash
docker exec -it sub2api-bepusdt bepusdt reset
```

---

## 3. BEpusdt 后台初始配置

建议通过 SSH 端口转发从本地安全访问 BEpusdt 管理后台（无需对公网开放 `8088`）：

```bash
ssh -L 8088:127.0.0.1:8088 user@your-server
```

然后在本地浏览器打开 `http://127.0.0.1:8088/<安全入口>` 登录后完成以下配置：

1. **收款钱包地址**：添加需要接收 USDT（或 USDC 等）的钱包地址（如 TRC20、BSC、Polygon、Arbitrum、Solana 等）。
2. **区块链节点 / RPC**：确认对应公链的监听 RPC / API 节点可用（TRC20 建议配置 TronGrid API Key 以避免限流）。
3. **API 对接令牌（`apiToken`）**：在「系统设置 / 对接信息」中查看或修改令牌，保持与 Sub2API-Plus 后台配置一致。
4. **收银台地址（`app_uri`）**：建议填写公网收银台域名（如 `https://pay.example.com`）；同时在 Sub2API-Plus 中配置 `checkoutBaseUrl` 做兜底重写对齐，双保险确保前端跳出的 `PayURL` 始终是公网 HTTPS。

---

## 4. 反向代理与后台安全保护（Nginx / Caddy）

BEpusdt 收银台前端 HTML 会请求根路径下的接口与静态资源（如 `/pay/...`、`/checkout/...`、`/api/v1/pay/...`），因此**强烈建议为收银台分配独立子域名**（例如 `pay.example.com`），不要直接挂在子路径下。

反向代理的核心安全原则：
- **仅对外放行收银台页面与收银台前端接口**（`/pay/`、`/checkout/`、`/payment/`、`/assets/`、`/api/v1/pay/`）。
- **严禁公网访问**根路径 `/`、管理后台入口（随机安全入口、`/admin`、`/secure/`）以及服务端管理/建单接口（`/api/v1/order/`、`/api/v1/admin/`）。服务端建单应走 Docker 内网 `http://bepusdt:8080`。

### 4.1 Nginx 示例

```nginx
server {
    listen 443 ssl http2;
    server_name pay.example.com;

    ssl_certificate     /etc/letsencrypt/live/pay.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/pay.example.com/privkey.pem;

    # 仅放行 BEpusdt 多链/单链收银台页面、静态资源与前端查单接口
    location ^~ /pay/ {
        proxy_pass http://127.0.0.1:8088;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location ~ ^/(checkout|payment|assets)/ {
        proxy_pass http://127.0.0.1:8088;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location ^~ /api/v1/pay/ {
        proxy_pass http://127.0.0.1:8088;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # 其余路径（包括 /、安全入口、/secure/、/api/v1/order/、/api/v1/admin/）一律拒绝公网访问
    # 如需通过公网临时维护后台，请改为 SSH 隧道或单独加 allow <office_ip>; deny all; + auth_basic
    location / {
        return 404;
    }
}
```

### 4.2 Caddy 示例

```caddyfile
pay.example.com {
    @checkout {
        path /pay/* /checkout/* /payment/* /assets/* /api/v1/pay/*
    }

    handle @checkout {
        reverse_proxy 127.0.0.1:8088
    }

    # 拒绝其他所有管理端、安全入口与建单接口的公网访问
    handle {
        respond 404
    }
}
```

> Sub2API-Plus 主站反代（如 `api.example.com`）需确保 `POST /api/v1/payment/webhook/bepusdt` 可被 BEpusdt 容器正常访问且不被额外鉴权中间件拦截。

---

## 5. Sub2API-Plus 后台配置清单

进入 Sub2API-Plus 管理后台 → **系统设置 → 支付配置 → 新增支付渠道**，选择服务商 `BEpusdt (USDT)`：

| 配置项 | 必填 | 推荐值 / 示例 | 说明 |
|---|---|---|---|
| `apiBase` | 是 | `http://bepusdt:8080` | 后端发起建单/撤单的 API 基地址。同 Compose 内网直接填 `http://bepusdt:8080`；独立部署填对应内部或 HTTPS 地址。 |
| `apiToken` | 是 | `BEpusdt 后台对接令牌` | 用于 `EpusdtSign`（MD5 签名与 Webhook 验签），保存后脱敏展示。 |
| `checkoutBaseUrl` | 推荐 | `https://pay.example.com` | 公网收银台基地址。若 BEpusdt 返回内网或相对地址，后端自动将 `PayURL` 的 scheme/host 对齐到此公网域名。 |
| `currencies` | 否 | `USDT`（默认） | 多链收银台可选币种（逗号分隔，如 `USDT`、`USDT,USDC` 或排除语法 `-ETH,-BNB`）。仅在 `tradeType` 留空时生效。 |
| `tradeType` | 否 | 留空（推荐）或 `usdt.trc20` | 留空走 `POST /api/v1/order/create-order`，用户在 BEpusdt 收银台自选网络（TRC20/BSC/Polygon/Arbitrum/Solana 等）；填写具体链路则走单链 `POST /api/v1/order/create-transaction`。 |
| `notifyUrl` | 是 | `https://api.example.com/api/v1/payment/webhook/bepusdt` | 弹窗自动预填为当前站点域名 + `/api/v1/payment/webhook/bepusdt`。若 BEpusdt 与 Sub2API 在同一 Compose 内网且公网不可回环，也可在确认路由一致的前提下填内网回调地址 `http://sub2api:8080/api/v1/payment/webhook/bepusdt`。 |
| `returnUrl` | 推荐 | `https://api.example.com/payment/result` | 支付完成后收银台回跳地址，弹窗自动预填。 |

### 配置核对要点
- 确保「启用」状态已开启，支持的支付方式包含 `bepusdt`。
- 自动退款与用户退款开关对 `bepusdt` 已强制禁用。
- 订单超时时间：后端自动对齐到 BEpusdt 最小限制（`create-order` 最低 180 秒，`create-transaction` 最低 120 秒）。

---

## 6. 数据备份与恢复

BEpusdt 默认以 WAL 模式运行 SQLite，数据目录下包含三个关联文件：`sqlite.db`、`sqlite.db-wal`、`sqlite.db-shm`。**切勿在容器运行中只拷贝单个 `sqlite.db`**，否则可能丢失未 checkpoint 的事务。

### 6.1 生产环境备份（`./bepusdt_data`）

推荐短暂停机做一致性冷备：

```bash
cd /path/to/sub2api/deploy
docker compose -f docker-compose.plus.yml stop bepusdt
tar -czf bepusdt_data_$(date +%F_%H%M%S).tar.gz ./bepusdt_data
docker compose -f docker-compose.plus.yml start bepusdt
```

### 6.2 本地测试环境备份（`sub2api-plus-bepusdt-data` 命名卷）

```bash
docker run --rm \
  -v deploy_sub2api-plus-bepusdt-data:/data:ro \
  -v "$(pwd)":/backup \
  alpine tar -czf /backup/bepusdt_local_backup.tar.gz -C /data .
```

> 注：实际卷名前缀取决于 Compose 项目名（可用 `docker volume ls | grep bepusdt` 确认）。

---

## 7. 故障排查

1. **点击支付后跳转到 `http://bepusdt:8080/pay/...` 无法打开**
   - 检查 `checkoutBaseUrl` 是否已填写为公网域名（如 `https://pay.example.com`），并在 BEpusdt 后台确认 `app_uri` 配置正确。
2. **链上已转账但订单长期未到账**
   - 检查 BEpusdt 容器是否能连通 `notifyUrl`（可在 BEpusdt 容器内用 `wget` 测试访问 `notifyUrl`）。
   - 查看 `sub2api` 日志是否报 `verify failed`：核对两边 `apiToken` 是否完全一致（注意前后无空格）。
   - 查看 BEpusdt 后台订单状态与区块链 RPC 节点是否同步正常。
3. **用户取消订单或超时后，钱包地址 / 尾数金额仍被占用**
   - `sub2api` 在取消订单或过期清理时会自动调用 `POST /api/v1/order/cancel-transaction` 释放锁定；检查 `sub2api` 日志确认 `apiBase` 连通性与 `apiToken` 是否正确。
4. **订单已过期后才收到链上确认**
   - `QueryOrder` 采用防御性设计，不会阻塞订单过期释放 `MaxPendingOrders` 配额；若交易在最后时刻上链，BEpusdt 的指数退避 Webhook 仍会回调 `/api/v1/payment/webhook/bepusdt` 触发履约恢复。
5. **Sub2API 容器无法连接 `http://bepusdt:8080`**
   - 确认两个容器在同一 Compose 网络（`docker compose ... ps` 查看 `bepusdt` 状态为 `healthy`）。
   - 若 Sub2API 开启了 `SECURITY_URL_ALLOWLIST_ENABLED=true`，需确认 `SECURITY_URL_ALLOWLIST_ALLOW_INSECURE_HTTP=true` 与 `SECURITY_URL_ALLOWLIST_ALLOW_PRIVATE_HOSTS=true`（`docker-compose.plus.yml` 默认已设置）。
