# SteadyLLM 用户中心登录入口

用户中心访问 Chat 的 `/sso/start` 时，入口会直接启动 SteadyLLM 授权。授权完成后，Chat 通过现有的回调路由建立会话。启动失败时，页面提供 Chat 登录页链接。

在仓库根目录，用项目的 pnpm 锁文件安装依赖，再用 Bun 构建入口脚本。

```bash
pnpm install --frozen-lockfile
bun build deploy/chat-sso/entry.ts --target=browser --format=iife \
  --define 'process.env.NODE_ENV="production"' \
  --define 'process.env.NEXT_PUBLIC_API_BASE_URL=""' \
  --outfile /tmp/steadyllm-chat-sso/start.js
```

将 `index.html` 和生成的 `start.js` 放入 `nginx.conf` 中配置的 `sso` 目录，随后将 `nginx.conf` 加入 Chat 站点的代理配置。这两个入口文件和 Chat API 由同一个域名提供。
