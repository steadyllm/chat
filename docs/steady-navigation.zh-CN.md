# SteadyLLM 用户菜单

- 普通用户的设置菜单不再显示「关于」；旧地址 `/settings/about` 由 Go 静态文件服务返回 HTTP 307，跳转至 `/settings/general`；前端路由同步跳转。
- 管理员的 `/admin/about` 保持原状。
- 左下角账户菜单始终提供「返回用户中心」和「联系方式」，不依赖计费能力或管理员角色。
- Web 端返回用户中心使用当前标签页，联系方式使用新标签页；桌面端使用系统浏览器。跳转不主动注销 Chat 会话，也不携带 API Key 或访问令牌。

## 配置

默认使用现有 SteadyLLM 用户中心和联系页面。需要更改时修改容器挂载的 `config.yaml`：

```yaml
branding:
  user_center_url: https://ai.steadyllm.com/
  contact_url: https://www.steadyllm.com/contact/
```

对应环境变量（优先于 YAML）：`STEADY_PORTAL_URL`、`STEADY_CONTACT_URL`。两项均为公开的绝对 HTTP(S) URL，不得嵌入凭据；无效值回退到默认地址。修改配置后重启应用，刷新浏览器。部署新版本需要重新构建包含更新后前端的镜像。

## 测试

```sh
make -C backend test-navigation
node --experimental-strip-types --test apps/web/scripts/user-menu-links.test.mjs
pnpm --filter @deeix/web check
pnpm --filter @deeix/web build
pnpm api:check
```
