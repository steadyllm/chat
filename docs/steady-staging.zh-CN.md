# SteadyLLM 镜像与 staging 验收（本地构建）

## 发布策略

由于 GitHub Actions 费用限制，本仓库不使用 GitHub Actions 构建、测试或发布镜像。原工作流均归档至 `.github/workflows-disabled/`，不应恢复至 `.github/workflows/`，也不应重新运行历史 Actions 任务。同步上游 DEEIX 更新时要检查是否重新引入了活动工作流。

本地测试通过后，在自己的 Mac 或独立服务器上使用现有 Dockerfile 构建镜像。不要推送或覆盖生产 `latest` 镜像。

```bash
git status --short
COMMIT=$(git rev-parse HEAD)
IMAGE="steadyllm/chat:staging-$COMMIT"
docker build --build-arg GIT_COMMIT="$COMMIT" \
  --build-arg REFRESH_CATALOG_SNAPSHOTS=false \
  -t "$IMAGE" .
```

构建使用当前机器的原生架构。如需在不同架构的服务器部署，请在该架构服务器上构建，或在本地使用 Docker Buildx 交叉构建。

## 独立的测试部署

使用单独的 Compose 项目、PostgreSQL 数据库和存储卷。不要读取生产配置，不访问生产数据库，不使用真实模型密钥或发起付费模型调用。

从仓库根目录执行（复用上面的 IMAGE 和 COMMIT；仅在首次创建测试环境时生成密钥）：

```bash
umask 077
{
  printf 'STEADY_CHAT_IMAGE=%s\n' "$IMAGE"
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
  --commit "$COMMIT"
```

真实 PostgreSQL 计费并发测试可使用独立的、可丢弃的测试数据库，设置 `DEEIX_TEST_DATABASE_DSN` 后在 backend 目录运行：

```bash
go test -count=1 -p=2 -v ./internal/infra/persistence/postgres/billing -run 'Test.*Postgres'
```

不要将该变量指向生产数据库。真实浏览器和外部模型联调仍需在专用测试主机完成。

停止该环境（保留测试数据）：

```bash
docker compose --env-file /tmp/steady-chat-staging.env \
  -p steady-chat-staging -f deploy/docker-compose.staging.yml down
```

只在确认测试数据不再需要时才追加 `--volumes` 删除本测试项目的数据卷。不要对生产 Compose 项目执行此操作。
