# SteadyLLM 用户菜单

- 普通用户的设置菜单不再显示「关于」；旧地址 `/settings/about` 由 Go 静态文件服务返回 HTTP 307，跳转至 `/settings/general`；前端路由同步跳转。
- 管理员的 `/admin/about` 保持原状。
- 左下角账户菜单始终提供「返回用户中心」和「联系方式」，不依赖计费能力或管理员角色。
- Web 端返回用户中心使用当前标签页，联系方式使用新标签页；桌面端使用系统浏览器。跳转不主动注销 Chat 会话，也不携带 API Key 或访问令牌。

## 配置

默认使用现有 SteadyLLM 用户中心和联系页面。需要更改时修改容器挂载的 `config.yaml`：

```yaml
branding:
  user_center_url: https://my.steadyllm.com/
  subscription_url: https://my.steadyllm.com/#/plan?product=chat
  contact_url: https://www.steadyllm.com/contact/
```

对应环境变量（优先于 YAML）：`STEADY_PORTAL_URL`、`STEADY_SUBSCRIPTION_URL`、`STEADY_CONTACT_URL`。三项均为公开的绝对 HTTP(S) URL，不得嵌入凭据；无效值回退到默认地址。

## 订阅与支付

用户中心负责售卖 Chat 套餐、收款和退款，付款后通过 [计费集成接口](STEADYAI_BILLING_INTEGRATION.md) 发放权益。`subscription_url` 非空时，「设置 → 订阅」里的订阅、续费、升级和充值按钮都改为打开该地址（网页端新标签页，桌面端系统浏览器），不再弹出 Chat 自带的 Stripe/易支付对话框；订阅状态、额度和用量展示不变，兑换见下一节。打开后页面显示「已完成支付？刷新」按钮，窗口重新获得焦点或页面重新可见时也会刷新计费概览（30 秒内最多一次）。

地址由服务器通过 `/api/v1/branding` 下发，桌面端改地址无需重新发版。设为 `off`（或 `none`、`disabled`）时，接口返回空字符串，订阅页恢复 Chat 自带的支付流程。修改配置后重启应用，刷新浏览器。部署新版本需要重新构建包含更新后前端的镜像。

## 兑换

配置了订阅链接时，礼品卡统一在用户中心兑换：订阅页的「兑换」按钮变成「前往用户中心兑换」，用免登录跳转打开用户中心概览页（概览页里有兑换表单），失败时打开普通的用户中心链接。管理后台的「兑换码」区块随之隐藏，兑换接口和数据保持不变。把订阅链接清空，订阅页和管理后台就恢复 Chat 自己的兑换码。

## 免登录进入用户中心

用户用 SteadyLLM 账号（身份源 slug 由 `portal_handoff_provider` / `STEADY_PORTAL_HANDOFF_PROVIDER` 指定，默认 `steadyllm`）登录 Chat 时，Core 会随授权码一起签发 refresh token（30 天，每次使用都轮换）。Chat 用数据加密密钥加密后存进 `identity_user_links.oauth_refresh_token_encrypted`，密文绑定到这条身份记录和用户，参与密钥轮换。

点「前往用户中心订阅 / 续费 / 充值」或「返回用户中心」时，前端先调 `POST /api/v1/me/portal-handoff`（`target` 为 `subscription` 或 `user_center`）。服务器用 refresh token 换新的 access token，写回轮换后的 refresh token，再调 Core 的 `POST /oauth/portal-handoff` 拿到 60 秒内有效、只能用一次的用户中心登录链接。链接必须和 `user_center_url` 同源才会返回。

任何一步失败（没存令牌、令牌被吊销、Core 不可用、超时 8 秒）都返回 `fallback: true`，前端照常打开 `subscription_url` / `user_center_url`，用户在用户中心手动登录即可。Core 拒绝 refresh token 时 Chat 清掉存储的令牌，下次用 SteadyLLM 登录会重新保存。从读出旧令牌到写回新令牌使用服务端自己的 15 秒期限，不受浏览器超时或断开影响，避免 Core 已经轮换、新令牌却没写回。同一身份的轮换在进程内串行，避免并发请求重放旧令牌导致整条令牌链被 Core 作废；多实例部署时这一保护只在单个实例内有效。设为 `off` 可关闭免登录，入口回到普通链接。

部署顺序：先部署 Core（需要执行迁移，且 deeix 客户端开启 refresh token），再部署 Chat。只部署 Chat 时登录拿不到 refresh token，入口全部走普通链接。已登录的用户要重新用 SteadyLLM 登录一次才会存下 refresh token。

## 测试

```sh
make -C backend test-navigation
node --experimental-strip-types --test apps/web/scripts/user-menu-links.test.mjs apps/web/scripts/billing-refresh.test.mjs
pnpm --filter @deeix/web check
pnpm --filter @deeix/web build
pnpm api:check
```
