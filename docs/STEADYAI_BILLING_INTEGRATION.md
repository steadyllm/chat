# SteadyAI 用户中心 · Chat 商业集成 API

本接口只供受信任的商业平台后端调用。用户中心负责用户归属验证、商品价格、订单、支付回调验签及财务管理；Chat 只负责发放使用权益，不重复收款。不得把集成 Token 暴露给网页、移动客户端或用户。

## 1. 启用与认证

- 前缀：`/api/v1/integration`。所有接口使用 `Authorization: Bearer <BILLING_INTEGRATION_TOKEN>`，返回 Chat 现有的 JSON envelope。
- 默认未启用（未设置环境变量不注册路由），本地 sidecar 模式永不注册。
- 使用独立的 32 字节随机密钥，生成命令：`openssl rand -hex 32`。不能复用 JWT 密钥、数据加密密钥、MCP 用户上下文密钥或管理员凭证。常规用户 JWT、管理员 JWT 均不适用于集成 API，反之亦然。
- 在生产 Compose 的服务端环境中设置 `BILLING_INTEGRATION_TOKEN`；独立 staging 使用 `STEADY_STAGING_BILLING_INTEGRATION_TOKEN`。四种 Compose 模板均已添加透传。修改密钥后重新创建 Chat 容器；生产/staging 密钥分离，密钥仅保存到受保护的服务端配置，不进入 Git。
- 同一受控 Docker 网络可直接访问 Chat 服务，跨主机须使用 HTTPS。建议在反向代理限制 `/api/v1/integration/` 只允许用户中心后端访问；不对浏览器公开 Token。
- 部署启动时沿现有 GORM schema migration 创建 `billing_external_orders` 表和唯一索引，不需要人工改表。上线前备份数据库并先在独立 staging 验证。
- 单实例的外部订单号全局唯一；如果中心订单含多商品项，使用稳定的订单行号作为 externalOrderNo。

```bash
export CHAT_BASE='https://chat.steadyllm.com'
# BILLING_INTEGRATION_TOKEN 从受保护的后端环境加载，不把密钥写入脚本。
curl --fail-with-body "$CHAT_BASE/api/v1/integration/plans" \
  -H "Authorization: Bearer $BILLING_INTEGRATION_TOKEN"
```

## 2. 接口

| 方法 | 路径（相对于前缀） | 说明 |
|---|---|---|
| GET | /plans | 可售周期套餐、价格、额度策略、充值是否可用 |
| PATCH | /prices/:id | 更新周期套餐的默认公开售价 |
| GET | /users/resolve?provider=steadyllm&subject=10086 | 按已绑定 OAuth 身份解析 Chat userID |
| POST | /users/delete | 用户在用户中心删除账号后，删除绑定的 Chat 账号 |
| GET | /users/:id/billing | 指定用户计费概览、当前订阅和未来权益 |
| POST | /subscriptions | 根据中心确认付款或后台授权的订单发放周期订阅（含续费及升级） |
| POST | /topups | 已支付订单原子增量入账 |
| GET | /orders/:order_no | 查询已提交的外部订单凭证 |

成功响应统一为 HTTP 200、`{"errorMsg":"","data":...}`。以下 ID、订单号和金额为示例，必须替换为测试环境真实映射；不要用生产账户试发权益。

### 2.1 商品目录

GET /plans

data 包含 `mode`（self / usage / period）、`topupEnabled`、`plans`。period 模式返回启用的非 free、具有月/年有效价格的套餐，价格字段 `prices[].id` 为订阅请求中的 priceID。usage / self 模式 plans 为空；self 模式不允许充值，usage / period 模式允许充值。套餐 `quotaPolicy`（如配置）包含周额度、周窗口、小时额度、windowHours、小时窗口和月度硬限制。Chat 的标价不是用户中心的实际收款金额。

目录也返回 `usdToCNYRate` 和 `subscriptionPriceUpdateEnabled`，供用户中心判断可用性和换算币种。当前订阅权益引用实时套餐策略。用户中心在下单时保存商品快照，调整权益或周期前需处理未履约订单。

`PATCH /prices/:id` 接收 `planID`、`billingInterval`、`currency`、`expectedAmountCents` 和 `amountCents`。只允许在周期模式下更新启用套餐的默认月价或年价，价格 ID、币种和周期保持原值。原金额不匹配时返回冲突，同一目标金额可重试。改价后重新读取 `GET /plans` 确认生效。

### 2.2 账号映射

GET /users/resolve?provider=steadyllm&subject=10086

provider 使用 Chat 后台实际 OAuth 身份源 slug；subject 使用该身份源验证并存储的不可变 subject（SteadyAI 用户 ID），不是邮箱、昵称或可修改用户名。只查询已经通过 OAuth 建立的身份绑定，不创建用户，不自动按邮箱关联账号。首次使用需让用户完成 Chat SSO 登录或现有账号绑定。中心须验证当前中心用户确实拥有该 subject，并在下单前复核映射。

```json
{"errorMsg":"","data":{"userID":128,"status":"active"}}
```

404 表示当前没有有效匹配的身份绑定；不可猜测目标 userID。停用用户会返回状态，发放新权益时只接受 active 用户。

### 2.2.1 删除账号

POST /users/delete

```json
{"provider":"steadyllm","subject":"10086"}
```

用户在用户中心删除自己的账号后调用。Chat 按身份绑定找到账号，删除账号及其对话、文件等用户数据，与用户在 Chat 设置里删除账号相同，但不再要求验证码（用户中心已验证）。不可恢复。没有绑定账号时返回 `{"deleted":false}`，删除成功返回 `{"deleted":true}`，可安全重试。超级管理员账号不会被删除，返回错误。

### 2.3 用户计费状态

GET /users/128/billing

data.user 是 userID/status；data.overview 与 Chat 原有 billing/overview 一致，包含 mode、plan、account、periodCreditNanousd、periodUsedNanousd、periodRemainingNanousd、quotaWindows、subscriptionEntitlements 等。data.currentSubscription 包含当前套餐 tier、planID、planName、status 和 expiresAt，连续同级续费的到期时间合并显示；未命中订阅时为 null（可从 overview.plan 查看 free 方案）。余额金额使用 USD/nanousd。overview.periodEndAt 是**计费自然月结束时间**，不是订阅到期时间；请用 currentSubscription.expiresAt 展示到期日。subscriptionEntitlements 表示当前及未来权益段，展示层可合并相邻同级连续订阅，随升降级可能调整。

计费概览适用于展示，不用于判断付款是否已经履约；后者以 orders 接口为准。查询计费账户遵循现有 Chat 行为，必要时建立零余额账户。

### 2.4 发放订阅

POST /subscriptions

```json
{
  "externalOrderNo":"SA202612060001-1",
  "userID":128,
  "priceID":5,
  "cycles":1,
  "identityProvider":"steadyllm",
  "identitySubject":"10086"
}
```

仅 period 模式；priceID 必须对应启用的非 free 月或年价格，cycles 为 1–120 的整数（必填）。按实际履约时间 UTC 计算购买周期的时长，再复用 Chat 已有时间线发放逻辑；同级续费排队、高级套餐优先、低级套餐原有时长保留。不会把原订阅直接替换，也不启用 Chat 自动续费。周/小时/月额度仍由 Chat 原计费策略执行，充值不能绕过硬额度限制。

成功凭证示例（省略其他字段）：

```json
{
  "errorMsg":"",
  "data":{
    "externalOrderNo":"SA202612060001-1",
    "kind":"subscription",
    "userID":128,
    "priceID":5,
    "cycles":1,
    "status":"fulfilled",
    "planID":3,
    "subscriptionID":220,
    "grantedDurationSeconds":2678400,
    "subscriptionStartAt":"2026-12-06T16:00:00Z",
    "subscriptionEndAt":"2027-01-06T16:00:00Z",
    "fulfilledAt":"2026-12-06T16:00:00Z"
  }
}
```

凭证中的 subscriptionID、subscriptionStartAt/EndAt 是当时首个发放权益段的快照；低级套餐可能分成多个时间段，grantedDurationSeconds 为本订单实际购买的总时长。后续时间线调整不回写历史凭证。当前状态始终从 billing 接口查询，不能用旧凭证推断当前权益。

### 2.5 余额增量充值

POST /topups

```json
{
  "externalOrderNo":"SA202612060002-1",
  "userID":128,
  "creditNanousd":20000000000,
  "identityProvider":"steadyllm",
  "identitySubject":"10086"
}
```

1 USD = 1,000,000,000 nanousd；上述示例发放 20 USD 计费额度，不代表实际收款金额。使用正整数（最大 10^18 nanousd），不要用浮点数或不安全的 JavaScript 大整数计算。usage 和 period 模式都可增量充值，不能覆盖当前余额，不接受负数或零。

成功凭证示例：

```json
{
  "errorMsg":"",
  "data":{
    "externalOrderNo":"SA202612060002-1",
    "kind":"topup",
    "userID":128,
    "creditNanousd":20000000000,
    "status":"fulfilled",
    "balanceTransactionID":331,
    "balanceAfterNanousd":25000000000,
    "fulfilledAt":"2026-12-06T16:00:00Z"
  }
}
```

balanceAfterNanousd 是这次入账时的余额快照，不是实时余额。使用 billing 读取实时余额。

### 2.6 查询履约凭证、幂等与失败处理

GET /orders/SA202612060002-1

同一 externalOrderNo 同时覆盖订阅和充值两类订单；1–128 个 ASCII 字符，首字符为字母或数字，之后允许字母、数字、点、下划线、冒号、连字符。相同订单号、相同有效请求参数重复请求返回首次提交凭证，不重复加余额或发放订阅。参数不同返回 409 integration.order_conflict。

写入事务同时提交订单凭证、订阅权益或增量余额和余额流水；错误或事务回滚不留下成功凭证。超时/5xx 时中心必须查询订单或使用**原订单号、原参数**重试；查询 404 只说明查询时尚无已提交凭证，可能有事务执行中。禁止为了重试生成新订单号。409 冲突不自动更改参数重试。已履约订单在计费模式或用户状态变化后仍可查询及原样重放（接口未被关闭的情况下）。

| HTTP | errorCode | 处理 |
|---|---|---|
| 400 | integration.invalid_input | 请求体、ID、金额、周期或订单号无效 |
| 401 | integration.unauthorized | 检查专用 Token 和部署环境 |
| 404 | integration.not_found | 用户、身份、启用价格/套餐或已提交订单不存在 |
| 409 | integration.order_conflict | 同订单号不同参数，停止并人工核对 |
| 409 | integration.billing_mode | 当前模式不允许该业务 |
| 409 | integration.user_inactive | 用户或余额账户不是 active |
| 409 | integration.identity_changed | OAuth 绑定已解除或移到其他账号，按原订单人工核对 |
| 409 | integration.balance_overflow | 余额溢出保护 |
| 429 | 原有 rate limit 错误码 | 退避并用原订单号重试 |
| 500 | internal.error | 查询原订单，退避后安全重试 |

订阅及充值请求可同时提供 `identityProvider` 和 `identitySubject`。用户中心请求应携带两个字段，分别对应原订单的 OAuth 身份源 slug 和稳定 subject。Chat 在发放事务内锁定并核对该绑定是否仍指向订单的 userID。两个字段属于幂等请求参数；已提交凭证可在解绑后原样重放。旧客户端可以同时省略两个字段。

未配置接口或本地模式直接无路由；不要把这种 404 当作订单不存在，先调用 plans 确认集成已启用。

## 3. 测试与上线

```bash
cd backend
make test-billing-integration
make test-billing
# 如本地已安装 PostgreSQL，使用自动创建/销毁的私有 Unix socket 测试实例：
make test-billing-integration-local-postgres
```

覆盖真实路由树、专用认证隔离、默认禁用、身份映射、套餐/额度读取、订单重放、冲突、回滚、并发充值及订阅时间线。PostgreSQL 并发测试需要显式配置隔离测试库 `DEEIX_TEST_DATABASE_DSN`（拥有创建临时 schema 的权限），测试自行创建/删除专用 schema；未配置则跳过。不要指向生产数据库。2026-12-06 已在 Mac 独立临时 PostgreSQL 实例通过并发充值与续费测试；测试实例关闭并删除，不影响现有数据库。

本阶段仅实现正向订阅/充值履约和查询。自动退款/撤销、自动创建 OAuth 用户、支付收款及跨产品资金结算不在此模块范围。退款先由中心走人工核对流程，不能直接使用负充值或删除订阅 ID 代替；时间线可能拆分/合并，已消费额度可能不能回收。生产上线前需要定义退款政策及补偿流程。
