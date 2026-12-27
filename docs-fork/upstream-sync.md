# 同步上游

日常运维用不到，只在合并官方代码时看。

```
upstream  →  https://github.com/Wei-Shaw/sub2api        （官方）
origin    →  https://github.com/q920447939/sub2api-plus  （私有 fork）
```

分支：

- `main` — 跟踪 `upstream/main`，不直接开发
- `plus/menu-enhancements` — 二开分支，基于 tag `v0.2.8`

## 步骤

```bash
# 1. 下载上游最新代码
git fetch upstream

# 2. 把你的 main 更新到和上游一致
git checkout main
git merge upstream/main
git push origin main

# 3. 把上游的新内容合进功能分支
git checkout plus/menu-enhancements
git merge main
# 有冲突就解决（见下方），然后：
git push origin plus/menu-enhancements
```

这里用 merge 而不是 rebase，普通 push 就够，不需要强推。
VSCode 的同步按钮也可以正常使用。

## 冲突处理

| 文件 | 怎么办 |
|---|---|
| `backend/cmd/server/wire_gen.go` | 取上游版本，然后在 `backend/` 跑 `go run github.com/google/wire/cmd/wire ./cmd/server` 重新生成 |
| 其他上游文件里带 `// [plus]` 的行 | 保留标记行，其余取上游 |
| `backend/internal/plus/`、`frontend/src/plus/` | 全取本分支 |

快速找到所有接入点：

```bash
git grep '\[plus\]'
```

合并记录：

- 2026-12-01 合并上游 0.2.23 → 0.2.26（277 个提交）：只有 `frontend/src/views/admin/AccountsView.vue` 一处冲突（上游给账号名加了「同步上游分组」按钮），取上游写法后把 `DispatchAccountBadge` 那一行 `[plus]` 放回去；没有新增迁移，Go 版本仍是 1.27.4。
- 2026-12-02 合并上游 0.2.26 → 0.2.27（88 个提交）：两处冲突都在 `[plus]` 改名点。`gateway_scheduling.go` 的 `isAccountInGroupUpstream` 保留改名、函数体取上游 `account.matchesSchedulingGroup`（简易模式分组隔离）；`gemini_messages_compat_service.go` 上游把 `hydrateSelectedAccount` 移进 `SchedulerSnapshotService`，删掉我们这边的旧方法、保留 `listSchedulableAccountsOnceUpstream` 改名。没有新增迁移，Go 版本仍是 1.27.4。

## 发版

推一个 `plus/v*` 格式的 tag，GitHub Actions 自动构建镜像推到 GHCR。

版本号格式：`上游版本-plus.序号`，例如 `0.2.15-plus.1`。

```bash
# 确认工作区干净
git status

# 打 tag 并推送（触发 CI）
git tag plus/v0.2.15-plus.1
git push origin plus/v0.2.15-plus.1
```

推完后去 GitHub → Actions → Plus Release 看进度，约 5-10 分钟。

构建完的镜像：
```
ghcr.io/q920447939/sub2api-plus:0.2.15-plus.1
ghcr.io/q920447939/sub2api-plus:latest
```

**第一次用前**，把镜像包设为公开：GitHub → Settings → Packages → sub2api-plus → Change visibility → Public

**撤销误打的 tag：**
```bash
git tag -d plus/v0.2.15-plus.1                    # 删本地
git push origin --delete plus/v0.2.15-plus.1      # 删远端（不会触发 CI）
```

## 二开改了哪些上游文件

只在解冲突时对照。

**后端**

| 文件 | 改动 |
|---|---|
| `internal/handler/dto/settings.go` | `CustomMenuItem` 加 `OpenMode`、`PassParams`、`PlusConfig`；`ParseUserVisibleMenuItems` 清空 `PlusConfig` |
| `internal/handler/admin/setting_handler_update.go` | 菜单 URL 校验加 `plus:` 分支 |
| `internal/server/router.go` | import `plus`，`registerRoutes` 末尾加 `plus.RegisterRoutes(...)` |
| `internal/service/setting_public.go` | `filterUserVisibleMenuItems` 剥离 `plus_config`；`parseCustomMenuItemURLs` 支持 `plus:` |
| `internal/service/gateway_scheduling.go` | 上游调度台钩子：`listSchedulableAccounts`、`isAccountInGroup` 两个函数声明改名为 `xxxUpstream`（原名在 `plus_dispatch_hook.go` 里包一层）。冲突时取上游版本，再把这两行声明改回 `xxxUpstream` |
| `internal/service/openai_gateway_scheduling.go` | 同上：`listSchedulableAccounts` 改名为 `xxxUpstream`（`openAIAccountMatchesSchedulingGroup` 不挂钩子：查库复核每个候选都会调，在那里认暂停会把「只剩暂停的、照常保留」的候选全部拒掉） |
| `internal/service/gemini_messages_compat_service.go` | 同上：`listSchedulableAccountsOnce`、`tryStickySessionHit` 改名为 `xxxUpstream` |
| `internal/service/openai_sticky_compat.go` | 同上：`getStickySessionAccountID` 改名为 `xxxUpstream`（OpenAI 所有粘性路径读绑定的地方，按模型认暂停） |
| `internal/service/openai_ws_forwarder_support.go` | 同上：`resolveAccountByPreviousResponseIDForCapability` 改名为 `xxxUpstream`（previous_response 续链按模型认暂停） |
| `internal/service/concurrency_service.go` | 故障保护采集（原名「秒级避让」）：`ConcurrencyService.AcquireAccountSlot` 改名为 `acquireAccountSlotUpstream`（原名在 `plus_runtime_hook.go` 里包一层：抢到槽位登记一次尝试，释放时结算）。冲突时取上游版本，再把这一行声明改回 |
| `internal/service/ops_upstream_context.go` | 同上：`appendOpsUpstreamError` 改名为 `appendOpsUpstreamErrorUpstream`（原名包一层：把「这个请求在这个账号上失败了」告诉故障保护） |
| `internal/service/gateway_forward.go`、`gateway_forward_as_chat_completions.go`、`gateway_forward_as_responses.go`、`account_test_service.go` | 按思考等级选上游档位：账号映射之后各加一行 `plusEffortTierModel(...)`（`gateway_forward.go` 两处：API Key 透传、主路径；`account_test_service.go` 是后台「测试账号」的 Claude 路径），实现在 `plus_effort_tier.go` → `plus/efforttier`。冲突时取上游版本，再在映射之后补回这一行 |
| `internal/service/gateway_upstream_response.go`、`openai_gateway_upstream_errors.go` | 线路级错误换号：两个 `handleErrorResponse` 在取出 `upstreamMsg` 之后各加一个 `if err := plusLaneLevelFailoverErr(...)` 块（标 `[plus] 线路级错误换号`）。上游说「这个账号接不了这个模型」（404 模型不可用、403 模型无权限）时换号重试，判定在 `plus/dispatch/runtime/verdict.go`。冲突时取上游版本，再在 `upstreamMsg` 之后补回这个块 |
| `internal/service/ratelimit_service.go` | `HandleUpstreamError` 在 403 跳罚块之后、加一个 `plusNoChannelSkipsPenalty(...)` 块（标 `[plus]`）：上游 503「分组没有可用渠道」只写线路冷却，不按账号故障处理；非 OAuth 401 / 默认 402 / 通用 403 三处 `handleAuthError` 前各加一个 `plusDispatchOwnsAuthError(...)` 提前返回（调度台打开时交给闸门，不永久 SetError）；`HandleUpstreamModelNotFound` 写库成功后补一行 `plusNotifyLaneCooldown(...)`。冲突时取上游版本，再把这几个块补回 |
| `internal/service/gateway_forward.go`、`gateway_forward_as_chat_completions.go`、`gateway_forward_as_responses.go`、`gateway_anthropic_passthrough.go`、`gemini_messages_compat_service.go`、`antigravity_gateway_retry.go`、`openai_account_runtime_block_fastpath.go`、`antigravity_quota_scope.go` | 错误侧效应传「请求模型」而不是映射后的名字（冷却键会再映射一次，传映射后的名字就对不上）：`handleErrorResponse` / `handleFailoverSideEffects` / `handleRetryExhaustedSideEffects` / `sseStreamErrorEventFailover` 改传 `originalModel`，没有模型参数的路径补 `plusRequestedModels(ctx)...`；`IsSchedulableForModelWithContext` 在按模型剔除前加一行 `plusDispatchShadowModelRateLimit(...)`（影子日志，不改执行）。都有 `[plus]` 标记。冲突时取上游版本，再补回这几行 |
| `internal/service/gateway_upstream_response.go`、`gateway_anthropic_passthrough.go`、`gateway_forward_as_chat_completions.go`、`gateway_forward_as_responses.go`、`gateway_forward_compat_stream.go`、`openai_gateway_response_handling.go`、`openai_gateway_passthrough.go`、`openai_gateway_chat_completions_raw.go`、`openai_gateway_cc_pipeline.go`、`openai_gateway_chat_completions.go`、`openai_gateway_messages.go`、`openai_ws_http_bridge.go` | 首帧过滤：Anthropic（`GatewayService`）与 OpenAI（`OpenAIGatewayService`）各响应处理入口（`handleStreamingResponse`、`handleNonStreamingResponse`、`handleStreamingResponseAnthropicAPIKeyPassthrough`、`handleNonStreamingResponseAnthropicAPIKeyPassthrough`、`ForwardAsChatCompletions`、`ForwardAsResponses`、`handleStreamingResponseWithReasoning`、`handleStreamingResponsePassthrough`、`handleNonStreamingResponsePassthrough`、`streamRawChatCompletions`、`bufferRawChatCompletions`、`scanCCStream`、`readCCUpstreamJSONResponse`、`handleChatStreamingResponse`、`readOpenAICompatBufferedTerminal`、`handleAnthropicStreamingResponse`、WS HTTP bridge）各加一行 `plusWrapFirstFrameResponse(...)`（`// [plus]`），并在流/非流错误收尾处加 `plusIsFirstFrameFailoverError` 判断以透传仅占位空回复的换号错误；实现在 `plus_first_frame.go` → `plus/firstframe`。冲突时取上游版本，再补回这些行 |
| `internal/service/openai_ws_v2_passthrough_adapter.go`、`openai_ws_forwarder_v2.go`、`openai_ws_forwarder_ingress.go` | 首帧过滤（WS）：passthrough 适配器在 `UpstreamConn` 处包一层 `plusWrapFirstFrameFrameConn(...)`；forwarder v2 与 ctx_pool ingress 默认主路径在事件解析前用 `plusNewFirstFrameSession` + `plusFilterWSResponsesMessage` 过滤 `response.*` 事件、暂存 `response.created` 等元事件，并在仅占位无真实输出时触发首字前回退/换号（`// [plus]`）。冲突时取上游版本，再补回这些行 |
| `internal/handler/gateway_handler.go` | 首帧过滤兜底切组：`FallbackGroupIDOnInvalidRequest` 切换 `fallbackAPIKey` 时补一行 `ctx = context.WithValue(ctx, ctxkey.Group, fallbackGroup)`（`// [plus]`），使首帧过滤按实际执行的兜底分组判定。冲突时取上游版本，再补回这一行 |
| `internal/pkg/adminaccess/catalog.go` | 登记 plus 路由权限 `firstframe.read` / `firstframe.write`（`// [plus]`）。冲突时取上游版本，再补回这些条目 |
| `internal/payment/types.go` | BEpusdt 原生支付：`TypeBepusdt` 常量、`GetBasePaymentType` 分支、`CreatePaymentRequest.TimeoutSeconds` 字段（`// [plus]`） |
| `internal/payment/provider/factory.go` | `CreateProvider` 新增 `case payment.TypeBepusdt: return NewBepusdt(...)`（`// [plus]`） |
| `internal/service/payment_config_providers.go` | 注册 `TypeBepusdt` 的 `providerSensitiveConfigFields`、`providerPendingOrderProtectedConfigFields`、`validProviderKeys`，并在建/改实例时调用 `plusValidateBepusdtRefundConfig` 禁止开启自动退款（`// [plus]`） |
| `internal/service/payment_currency.go` | `paymentProviderConfigCurrency` 新增 `case payment.TypeBepusdt: return "USD"`（`// [plus]`） |
| `internal/service/payment_order.go` | `CreateOrder` 余额充值传 `plusBalanceQuoteConfigForMethod`（`USD` 1:1 忽略 `BalanceRechargeMultiplier`）；`buildPaymentOrderProviderSnapshot` 调用 `plusApplyBepusdtOrderSnapshot`；`invokeProvider` 设置 `TimeoutSeconds`（`// [plus]`） |
| `internal/service/payment_order_provider_snapshot.go` | `validateProviderSnapshotMetadata` 新增 `case payment.TypeBepusdt: return plusValidateBepusdtSnapshotMetadata(...)`（`// [plus]`） |
| `internal/service/payment_fulfillment.go` | `confirmPayment` 在 `toPaid` 前调用 `s.plusRecordBepusdtTxAudit(...)` 记录链上交易审计日志（`// [plus]`） |
| `internal/service/payment_refund.go` | `PrepareRefund` 禁止 `bepusdt` 发起自动退款（`// [plus]`） |
| `internal/handler/payment_webhook_handler.go` | 新增 `BepusdtWebhook`、`extractOutTradeNo` 分支、`writeSuccessResponse` 返回 `"ok"`（`// [plus]`） |
| `internal/server/routes/payment.go` | 注册 `webhook.POST("/bepusdt", webhookHandler.BepusdtWebhook)`（`// [plus]`） |
| `go.mod` / `go.sum` | 新增依赖 `github.com/Ikaleio/lm-detector/sdk/go`（数字指纹，MIT），连带 `klauspost/compress` 1.18.2 → 1.18.4（注：BEpusdt 原生集成纯 Go 标准库实现，未对 `go.mod` / `go.sum` 做任何改动） |

**前端**

| 文件 | 改动 |
|---|---|
| `types/index.ts` | `CustomMenuItem` 加三个可选字段；新增 `KeyLaunchConfig` |
| `components/layout/AppSidebar.vue` | 新增 `navItemForCustomMenu()`（`plus:` 菜单不论打开方式都直达 `/launch/:id`）；渠道状态：用户端 `/channel-status` 一项、管理端「渠道管理」下「渠道状态设置」一项（上游 `/monitor` 未改，靠关闭上游 `channel_monitor_enabled` 隐藏）；智商检测：用户端「模型画廊」`/model-gallery` 一项（跟随 `iqNavFlag()`）、管理端「智商检测」分组一项（`iqAdminNav`）；管理端「上游调度台」分组一项（`dispatchAdminNav`）；管理端「增强配置」分组一项（`enhancedAdminNav`），均带 `[plus]` 标记；子菜单高亮和分组展开多认 `route.meta.plusNav`（上游调度台的分组详情、账号详情高亮所属菜单，两处判断各改一处并标 `[plus]`） |
| `App.vue` | 挂载 `<CheckinPopup>` 和 `<PlusEmbedHost>`（plus 菜单嵌入时的常驻 iframe 层，切换菜单不重载），各一个 import + 一行模板 |
| `utils/embedded-url.ts` | `buildEmbeddedUrl` 加第 6 个参数 `passParams` |
| `views/admin/SettingsView.vue` | 插入 `<PlusMenuSettings>`；BEpusdt 支付配置：在 `allPaymentTypes`、`providerKeyOptions` 注册 `bepusdt`，`handleToggleField` 阻止开启自动退款（`// [plus]`） |
| `views/user/CustomPageView.vue` | `plus:` URL 重定向到 `/launch/:id` |
| `router/index.ts` | 新增 `/launch/:id`；展开 `plusChannelStatusRoutes`；展开 `plusIQRoutes`（`/model-gallery`、`/admin/model-iq/*`）；展开 `plusDispatchRoutes`（`/admin/dispatch/*`）；展开 `plusEnhancedRoutes`（`/admin/enhanced-config/*`，增强配置/首帧过滤） |
| `views/admin/AccountsView.vue` | 账号名下面加 `<DispatchAccountBadge>`（上游调度台的「已暂停 / ×0.3」标签），一个 import + 一行模板 |
| `types/payment.ts` | `PaymentType` 联合类型增加 `'bepusdt'`（`// [plus]`） |
| `components/payment/providerConfig.ts` | 注册 `bepusdt` 到 `PROVIDER_SUPPORTED_TYPES`、`METHOD_ORDER`、`WEBHOOK_PATHS`、`PROVIDER_CALLBACK_PATHS`、`PROVIDER_CONFIG_FIELDS`（`// [plus]`） |
| `components/payment/paymentFlow.ts` | `VISIBLE_METHOD_ALIASES` 与 `VisiblePaymentMethod` 增加 `'bepusdt'`（`// [plus]`） |
| `components/payment/PaymentMethodSelector.vue` | 导入 `bepusdt.svg`，注册 `METHOD_ICONS.bepusdt` 与 Tether 绿色选中样式（`// [plus]`） |
| `style.css` | 新增 `.btn-bepusdt` Tether 绿色（`#26A17B`）按钮样式（`// [plus]`） |
| `views/user/PaymentView.vue` | 新增 `effectiveBalanceRechargeMultiplier`（选中 `bepusdt` 时强制 `1:1` 忽略全局充值倍率）及 `paymentButtonClass` 返回 `btn-bepusdt`（`// [plus]`） |
| `components/payment/PaymentProviderDialog.vue` | 选中 `bepusdt` 时隐藏并强制关闭 `refund_enabled` / `allow_user_refund`，新增 `bepusdtGuide`（`// [plus]`） |
| `components/payment/ProviderCard.vue` | `PROVIDER_KEY_LABELS` 增加 `bepusdt`，隐藏 `bepusdt` 卡片的自动退款开关（`// [plus]`） |
| `views/admin/orders/AdminOrdersView.vue` | `paymentTypeFilterOptions` 增加 `bepusdt`（`// [plus]`） |
| `components/admin/payment/AdminOrderTable.vue` | `paymentTypeFilterOptions` 增加 `bepusdt`（`// [plus]`） |
| `i18n/locales/{zh,en}/index.ts` | 引入 `plus` 语言包 |
| `i18n/locales/{zh,en}/misc.ts` | 新增 `payment.methods.bepusdt`（`'USDT'`）及 `payment.errors.REFUND_UNSUPPORTED` / `REFUND_DISABLED`（`// [plus]`） |
| `i18n/locales/{zh,en}/admin/settings.ts` | 新增 `plusMenu.*` 键；新增 `admin.settings.payment` 下 BEpusdt 服务商名称、字段提示及指南文案（`// [plus]`） |

**部署与文档**

| 文件 | 改动 |
|---|---|
| `deploy/docker-compose.plus.yml` | 新增 `bepusdt`（`v03413/bepusdt:latest`）服务定义，加入 `sub2api-network`、挂载 `./bepusdt_data:/var/lib/bepusdt:Z`、默认绑定 `127.0.0.1:8088`（`# [plus]`） |
| `deploy/docker-compose.plus-local.yml` | 新增 `bepusdt`（`v03413/bepusdt:latest`）服务与 `sub2api-plus-bepusdt-data` 持久化卷，默认绑定 `127.0.0.1:8088`（`# [plus]`） |

**fork 自己的文件（不会冲突）**

```
backend/internal/plus/           key_launch.go / plus_handler.go / plus_routes.go（`registerIQ` 在此注册）
backend/internal/plus/iq/        智商检测（鹈鹕画图）全部后端代码
backend/migrations/258_plus_iq.sql
backend/internal/plus/dispatch/     上游调度台全部后端代码（hook/ 是选号钩子引擎）
backend/internal/service/plus_dispatch_hook.go   选号钩子（6 个改名函数的原名实现）
backend/internal/service/plus_runtime_hook.go    故障保护采集（2 个改名函数的原名实现）
backend/internal/plus/efforttier/   按思考等级选上游档位（纯函数，不依赖 service）
backend/internal/service/plus_effort_tier.go   选档的桥接（4 处 [plus] 调用都进这里）
backend/internal/plus/firstframe/   首帧过滤配置、三级开关与流式/非流式占位过滤状态机
backend/internal/service/plus_first_frame.go   首帧过滤与仅占位换号的网关响应体/WS 包装器
frontend/src/plus/enhanced/         增强配置（首帧过滤三级开关管理页面）
backend/internal/service/plus_lane_verdict.go  线路级错误换号的桥接（2 处 [plus] 调用都进这里）
backend/internal/payment/provider/bepusdt.go        BEpusdt 原生协议客户端、EpusdtSign 与 Webhook 验签（纯 Go 标准库）
backend/internal/payment/provider/bepusdt_test.go   BEpusdt provider 单元测试与 httptest 集成测试
backend/internal/service/plus_bepusdt.go            BEpusdt 1:1 USD 计价、快照、审计与退款禁用辅助
backend/internal/service/plus_bepusdt_test.go       BEpusdt service 层集成测试
backend/internal/handler/plus_bepusdt_webhook.go    BEpusdt Webhook out_trade_no 提取
backend/internal/handler/plus_bepusdt_webhook_test.go  BEpusdt Webhook handler 测试
backend/migrations/267_plus_dispatch_base.sql    分配表：人工基准
backend/migrations/268_plus_dispatch_timeline.sql   账号履历
backend/migrations/269_plus_dispatch_snooze.sql   「已知，暂时不提醒」
backend/migrations/270_plus_dispatch_lock.sql   人工锁定
backend/migrations/271_plus_dispatch_newcomer_baseline.sql   删掉新接入账号的初始基线（数据迁移，不建表）
backend/migrations/272_plus_dispatch_billing.sql   上游余额和实际倍率的读数
backend/migrations/273_plus_dispatch_auto.sql   自动权重、故障保护状态落库、份额快照、凭证指纹；删掉初始基线；人工设定加到期时间
backend/migrations/259_plus_dispatch.sql
backend/migrations/260_plus_dispatch_reference_defaults.sql   流量类参照默认值（至少 1 家可比；报错率 / 限流率按绝对值兜底）
backend/migrations/261_plus_dispatch_v2.sql   上游调度台 v2（体检按账号 × 模型、权重按分组 × 模型）
frontend/src/plus/dispatch/         上游调度台全部前端代码
frontend/src/plus/iq/            智商检测全部前端代码（user/ admin/ shared/）
backend/internal/service/plus_bridge.go
frontend/src/plus/               api.ts / LaunchView.vue / PlusMenuSettings.vue
frontend/src/assets/icons/bepusdt.svg               Tether USDT 图标
frontend/src/components/payment/__tests__/bepusdt.spec.ts  BEpusdt 前端组件与 1:1 计价测试
frontend/src/i18n/locales/{zh,en}/plus.ts
docs-fork/bepusdt.md             BEpusdt 生产部署、反代安全加固、配置与备份排查指南
deploy/                          Dockerfile.plus-local / docker-compose.plus-local.yml / .env.plus-local
                                 （compose 显式传 GOLANG_IMAGE=golang:1.27.3-alpine，因 deploy/Dockerfile 默认值落后于 go.mod；合并上游后若 Dockerfile 已对齐可删）
.github/workflows/plus-release.yml
```

## 新增 plus 模块

1. `backend/internal/plus/` 新建 `xxx_launch.go`，定义 `XxxConfig` 和业务逻辑
2. `plus_handler.go` 加 handler 方法
3. `plus_routes.go` 加一行路由
4. `PlusMenuSettings.vue` 加 `plus:xxx` 的配置分支
5. 需要新页面就在 `frontend/src/plus/` 建组件，在 `router/index.ts` 注册路由

不用改上游文件。
