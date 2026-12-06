# SteadyLLM 镜像与 staging 验收

## 发布门禁

仓库的 [SteadyLLM staging image](https://github.com/steadyllm/chat/actions/workflows/steady-staging.yml) 工作流由 `feature/subscription-quotas` 分支的推送触发，也可手动运行。先使用临时 pgvector/PostgreSQL 数据库执行实际并发计费集成测试，再分别构建和启动 amd64、arm64 镜像。各架构通过 HTTP、版本、品牌链接、静态页面、旧关于地址重定向和额度数据库字段检查后，发布该架构镜像；两个架构都通过后才创建多架构候选清单。

候选标签为 `ghcr.io/steadyllm/chat:staging-<完整提交 SHA>`，不改动 `latest` 或上游的版本镜像。GHCR 包如果不是公开可读，需要使用有读取该包权限的凭据登录。以 Actions 的实际成功状态及镜像摘要为准，不要仅根据提交号认定已经发布。

## 独立的测试部署

工作流使用临时 runner、单独的 Compose 项目、PostgreSQL 数据库和存储卷。没有读取生产配置，不访问生产数据库，不使用真实模型密钥或发起付费模型调用；验收后自动清理临时资源。真实浏览器和外部模型联调仍需在专用测试主机完成。

如需在本机或独立服务器上运行已通过的候选镜像，从仓库根目录执行以下命令（先将 IMAGE_TAG 替换为已成功发布的标签）：

```bash
umask 077
IMAGE_TAG=staging-REPLACE_WITH_VERIFIED_FULL_SHA
{
  printf 'STEADY_CHAT_IMAGE=ghcr.io/steadyllm/chat:%s\n' "$IMAGE_TAG"
  printf 'STEADY_STAGING_DB_PASSWORD=%s\n' "$(openssl rand -hex 24)"
  printf 'STEADY_STAGING_JWT_SECRET=%s\n' "$(openssl rand -hex 32)"
  printf 'STEADY_STAGING_ENCRYPTION_KEY=%s\n' "$(openssl rand -hex 32)"
} > /tmp/steady-chat-staging.env

docker compose --env-file /tmp/steady-chat-staging.env \
  -p steady-chat-staging -f deploy/docker-compose.staging.yml up -d
```

应用默认仅监听宿主机回环地址 `127.0.0.1:18080`，PostgreSQL 不映射宿主机端口。测试配置使用 dev 模式及内存缓存，不能直接作为公开生产配置。持久测试环境应将 env 文件保存在权限受限的独立目录并保留密钥，不要重用生产密钥或数据卷。远程验收可通过 SSH 端口转发访问测试服务。

```bash
python3 scripts/staging-smoke.py --base-url http://127.0.0.1:18080 \
  --commit "${IMAGE_TAG#staging-}"
```

停止该环境（保留测试数据）：

```bash
docker compose --env-file /tmp/steady-chat-staging.env \
  -p steady-chat-staging -f deploy/docker-compose.staging.yml down
```

只在确认测试数据不再需要时才追加 `--volumes` 删除本测试项目的数据卷。不要对生产 Compose 项目执行此操作。
