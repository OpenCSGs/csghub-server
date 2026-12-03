# 项目配置

| 环境变量名 | 默认值 | 描述 |
| --- | --- | --- |
| STARHUB_SERVER_INSTANCE_ID | none | 一个唯一的实例 ID，用于部署多个实例时做标识 |
| STARHUB_SERVER_ENABLE_SWAGGER | false | 是否开启 Swagger 文档服务 |
| STARHUB_SERVER_API_TOKEN | f3a7b9c1d6e5f8e2a1b5d4f9e6a2b8d7c3a4e2b1d9f6e7a8d2c5a7b4c1e3f5b8a1d4f9b7d6e2f8a5d3b1e7f9c6a8b2d1e4f7d5b6e9f2a4b3c8e1d7f995hd82hf | 用于和前端做身份校验的 API token |
| STARHUB_SERVER_SERVER_PORT | 8080 | Starhub Sever 启动后监听的端口 |
| STARHUB_SERVER_SERVER_EXTERNAL_HOST | localhost | Starhub Server 启动后的 Host |
| STARHUB_SERVER_SERVER_DOCS_HOST | `http://localhost:6636` | Swagger 启动后的 Host|
| STARHUB_DATABASE_DRIVER | pg | 数据库的类别 |
| STARHUB_DATABASE_DSN | postgresql://postgres:postgres@localhost:5432/STARHUB_SERVER?sslmode=disable | 数据库的 DSN |
| STARHUB_SERVER_TIMEZONE | Asia/Shanghai | 应用全局时区（用于格式化 Loki 日志时间戳） |
| STARHUB_SERVER_GIT_COMMIT_SESSION_SIGNING_KEY | 无 | 批量提交会话的必需配置。使用至少 32 字节的随机密钥，可用 `openssl rand -hex 32` 生成。所有 API 副本和暂存分支清理任务使用同一个值。轮换前用旧密钥清理遗留的暂存分支和发布凭据。要保留已有会话的重试时间，可以等它们过期后再运行清理命令。 |
| STARHUB_SERVER_GIT_COMMIT_SESSION_TTL | 86400 | 批量提交会话有效期，单位为秒。有效期内重试 finalize 会返回首次发布的 SHA，即使目标分支已经移动。清理命令会删除过期的暂存分支和发布凭据。此配置也是 `trigger clean-staging-branches` 默认使用的过期阈值。 Git 已发布后返回 503 时，请用同一个会话 ID 重试 finalize，以补发回调任务。 |
| STARHUB_SERVER_GITSERVER_URL | http://localhost:3000 | Git server 的地址 |
| STARHUB_SERVER_GITSERVER_TYPE | gitea | Git server 的类别，目前只支持 gitea |
| STARHUB_SERVER_GITSERVER_HOST | http://localhost:3000 | Git server 的 Host |
| STARHUB_SERVER_GITSERVER_SECRET_KEY | 619c849c49e03754454ccd4cda79a209ce0b30b3 | Git server 管理员用户的 access token |
| STARHUB_SERVER_GITSERVER_USERNAME | root | Git server 管理员用户的账号 |
| STARHUB_SERVER_GITSERVER_PASSWORD | password123 | Git server 管理员用户的密码 |
| STARHUB_SERVER_FRONTEND_URL | https://portal-stg.opencsg.com | Starhub 前端项目启动后的 URL |
| STARHUB_SERVER_POSTHOG_ENABLED | false | 是否向 PostHog 上报服务端分析事件 |
| STARHUB_SERVER_POSTHOG_PROJECT_TOKEN | none | 服务端事件写入使用的 PostHog Project Token |
| STARHUB_SERVER_POSTHOG_API_HOST | none | PostHog API Host，可配置为 Cloud 或自部署环境的接收地址 |
| STARHUB_SERVER_POSTHOG_ENVIRONMENT | development | 写入 PostHog 事件的部署环境标识 |
| STARHUB_SERVER_S3_ACCESS_KEY_ID | none | S3 存储的 Access key ID |
| STARHUB_SERVER_S3_ACCESS_KEY_SECRET | none | S3 存储的 Access key Secret |
| STARHUB_SERVER_S3_REGION | none | S3 存储的 region |
| STARHUB_SERVER_S3_ENDPOINT | none | S3 存储的地址 |
| STARHUB_SERVER_S3_BUCKET | none | S3 存储的 bucket |
| STARHUB_SERVER_SENSITIVE_CHECK_ENABLE | false | 是否开启文本审核(目前只支持阿里云内容审核服务)|
| STARHUB_SERVER_SENSITIVE_CHECK_ACCESS_KEY_ID | none | 阿里云内容审核的 Access key ID |
| STARHUB_SERVER_SENSITIVE_CHECK_ACCESS_KEY_SECRET | none | 阿里云内容审核的 Access key secret |
| STARHUB_SERVER_SENSITIVE_CHECK_REGION | none | 阿里云内容审核的 region |
| STARHUB_SERVER_SENSITIVE_CHECK_ENDPOINT | none | 阿里云内容审核的服务地址 |
