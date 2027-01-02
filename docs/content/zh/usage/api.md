---
title: "HTTP API"
weight: 30
---

# HTTP API

网页控制台的所有操作都通过这套 JSON API 完成，因此控制台能做的事情都可以脚本化。请求与响应均为 JSON；唯一的例外是 `GET /api/v1/auth/token` 建立会话后返回的重定向。API 与控制台监听同一端口，路径前缀为 `/api/v1`。

## 认证

接受两种凭据：

- **Bearer 令牌。** 发送 `Authorization: Bearer <token>`。令牌在配置了 `web.api_token` 时使用该值，否则使用启动时打印并在 **设置 → 网页** 中显示的随机令牌。
- **会话 Cookie。** 使用密码调用 `POST /api/v1/auth/login` 会设置一个 `HttpOnly` 会话 Cookie。Cookie 会话的每次写请求都必须把 `GET /api/v1/auth/me` 返回的 CSRF 令牌放进 `X-CSRF-Token` 头；缺失或错误会返回 `403 csrf_failed`。Bearer 请求不需要 CSRF 头。

`GET /health`、`GET /api/v1/auth/token` 与 `POST /api/v1/auth/login` 是仅有的公开路由。其余路由在没有凭据时返回 `401 unauthorized`。

破坏性的存储接口（`DELETE …/files` 与 `POST …/files/{copy,move}`）还要求**显式配置** `web.api_token`：只有进程令牌时会返回 `403 not_configured`。每次成功调用都会记录审计日志，包含凭据类型、存储、路径与结果。

```bash
curl -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/tasks
```

```bash
# 密码登录：保留 Cookie，并在写请求中复用其 CSRF 令牌。
curl -c cookies.txt -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"..."}'
curl -b cookies.txt http://localhost:8080/api/v1/auth/me
```

## 错误

失败时返回 `{"error": "<code>", "message": "<detail>"}`，状态码见下表。校验失败时可能额外包含 `fields`，用于逐字段提示。

| 错误码 | 状态码 | 含义 |
|---|---|---|
| `already_latest` | 409 | 要应用的版本已经是当前运行的版本 |
| `bot_restart_failed` | 409 | 机器人无法重启 |
| `bot_start_failed` | 400 | 机器人无法启动 |
| `bot_stop_failed` | 409 | 机器人无法停止 |
| `cancel_failed` | 500 | 任务取消失败 |
| `client_unavailable` | 503 | 所需的 Telegram 客户端未运行 |
| `csrf_failed` | 403 | Cookie 会话的写请求缺少 CSRF 头 |
| `dir_exists` | 409 | 该用户与存储下已存在同一目录 |
| `file_not_found` | 404 | 存储路径不存在 |
| `incomplete_upload` | 400 | 创建任务前上传尚未完成 |
| `install_failed` | 400 | 解析器插件安装失败 |
| `insufficient_storage` | 507 | 目标空间不足以容纳上传 |
| `internal_error` | 500 | 未预期的失败，消息中包含细节 |
| `invalid_credentials` | 401 | 密码错误 |
| `invalid_path` | 400 | 路径为空、指向目录或越出存储根目录 |
| `invalid_request` | 400 | 请求体、ID 或参数无法解析 |
| `invalid_token` | 401 | 访问令牌错误 |
| `invalid_upload_limit` | 500 | 配置的上传上限无法解析 |
| `major_upgrade_required` | 409 | 该更新需要手动进行大版本升级 |
| `metadata_extraction_failed` | 400 | 提供的媒体元数据无法归一化 |
| `metadata_not_found` | 404 | 该任务没有已存储的媒体元数据 |
| `missing_bot_token` | 400 | 未配置机器人令牌 |
| `no_release` | 404 | 没有与请求匹配的发布版本 |
| `not_configured` | 403 | 该操作需要显式配置 web.api_token |
| `not_found` | 404 | 没有匹配该请求的路由 |
| `not_supported` | 501 | 后端无法在该路径上执行该操作 |
| `not_updatable` | 409 | 当前构建无法自我更新（开发构建或权限不足） |
| `nothing_to_retry` | 409 | 任务没有可重试的失败项 |
| `parser_disabled` | 409 | 解析器插件已被禁用 |
| `password_change_failed` | 400 | 密码修改被拒绝 |
| `path_forbidden` | 403 | 路径超出可浏览范围 |
| `path_not_found` | 404 | 文件系统路径不存在 |
| `path_unavailable` | 400 | 请求的路径无法被解析器使用 |
| `read_failed` | 500 | 上传内容读取失败 |
| `retry_failed` | 500 | 重试任务无法入队 |
| `retry_unsupported` | 400 | 任务类型或状态不支持重试 |
| `session_cleanup_failed` | 500 | 过期会话清理失败 |
| `settings_update_failed` | 400 | 某个设置值未通过校验 |
| `snapshot_failed` | 500 | 无法写入迁移前数据库快照 |
| `source_unavailable` | 409 | 传输或转发的源不可用 |
| `storage_create_failed` | 400 | 存储配置无效 |
| `storage_delete_failed` | 400 | 存储无法删除 |
| `storage_exists` | 409 | 已存在同名存储 |
| `storage_in_use` | 409 | 该存储被规则、监听或目录引用 |
| `storage_missing` | 409 | 引用的存储不存在 |
| `storage_not_found` | 404 | 没有该 ID 的已加载存储 |
| `storage_operation_failed` | 502 | 后端拒绝了该文件操作 |
| `storage_update_failed` | 400 | 存储更新无效 |
| `sync_failed` | 409 | 对话同步无法执行 |
| `target_exists` | 409 | 复制或移动目标已存在且未请求覆盖 |
| `task_active` | 409 | 任务仍在排队或运行中 |
| `task_creation_failed` | 400 | 任务参数被拒绝 |
| `task_not_active` | 409 | 任务不在排队或运行状态 |
| `task_not_found` | 404 | 没有该 ID 的任务 |
| `tasks_running` | 409 | 仍有任务运行，进程暂时无法重启 |
| `too_many_attempts` | 429 | 登录尝试次数超过限制 |
| `unauthorized` | 401 | 没有有效令牌也没有会话 Cookie |
| `update_check_failed` | 502 | 无法读取发布信息 |
| `update_failed` | 500 | 更新无法应用 |
| `upload_failed` | 500 | 上传内容无法保存 |
| `upload_timeout` | 408 | 上传超过时间限制 |
| `upload_too_large` | 413 | 上传超过配置上限 |
| `user_exists` | 409 | 用户已存在 |
| `user_not_found` | 404 | 没有该 ID 的用户 |
| `userbot_login_failed` | 409 | UserBot 登录步骤失败 |
| `userbot_logout_failed` | 500 | UserBot 注销失败 |
| `validation_failed` | 400 | 某个请求字段被拒绝，`fields` 指出具体字段 |
| `watch_exists` | 409 | 该用户已监听该聊天 |
| `watch_not_found` | 404 | 没有匹配该用户与聊天的监听 |
| `worker_create_failed` | 409 | worker 无法创建 |
| `worker_disabled` | 400 | worker 已被禁用 |
| `worker_not_found` | 404 | 没有该 ID 的 worker |
| `worker_session_cleanup_failed` | 500 | worker 会话文件清理失败 |
| `worker_start_failed` | 500 | worker 无法启动 |
| `worker_update_failed` | 409 | worker 更新无效或与当前状态冲突 |

## 接口

除上面列出的三个公开路由外，下列路由均需认证。`{id}`、`{storage_id}`、`{dirID}`、`{ruleID}`、`{chatID}` 与 `{flow}` 是路径参数，任务 ID 同样作为路径参数。请求体为 JSON。

### 请求说明

- `POST /api/v1/tasks` 接收 `{"type": "<任务类型>", "storage_id": 1, ...}`；`GET /api/v1/task-types` 列出每种类型的参数及必填项。`path`、`dir_id` 与 `conflict_strategy` 为所有类型共用。
- `GET /api/v1/tasks` 接受 `status`、`type`、`limit`、`offset` 与 `owner_user_id`。`owner_user_id` 是视图过滤：省略则列出全部，传 `0` 只列出无主任务。它不是权限边界——取消、重试与删除仍是管理员级操作。
- `POST /api/v1/uploads` 以流式方式接收文件并创建上传任务；请求体即文件内容，存储选择通过控制台发送的查询参数或请求头传递。
- `PUT /api/v1/settings/{group}` 接收该分组下的键；返回为 `__MASKED__` 的密文需省略以保留原值。
- worker 与 UserBot 登录路由操作的是 Telegram 客户端而非存储数据：客户端未运行时会返回 `client_unavailable`。

### 示例：创建直链任务

```bash
curl -X POST http://localhost:8080/api/v1/tasks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"type":"directlinks","storage_id":1,"path":"downloads","urls":["https://example.com/file.zip"]}'
```

```json
{
  "task_id": "c8f0...",
  "status": "queued",
  "type": "directlinks"
}
```

### 示例：修改所有者聊天

```bash
curl -X PUT http://localhost:8080/api/v1/settings/web \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"owner_chat_id": 123456789}'
```

该值必须是已启用且在白名单中的用户，传 `0` 可清除。未显式配置时，机器人会退回使用此前启动捕获的值，再退回按 `users.id` 排序的第一个白名单用户。

### 示例：检查更新

```bash
curl -f -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/system/update | jq .
```

`GET` 返回可用版本，`POST` 应用更新。`POST` 会先写入迁移前数据库快照；快照无法验证时返回 `snapshot_failed` 而不是继续更新。


## 接口清单

### 认证

| 方法 | 路径 | 用途 |
|---|---|---|
| `POST` | `/api/v1/auth/login` | 用密码换取会话 Cookie |
| `GET` | `/api/v1/auth/token` | 用查询参数中的访问令牌建立会话 |
| `POST` | `/api/v1/auth/logout` | 注销当前会话 |
| `GET` | `/api/v1/auth/me` | 返回当前会话信息 |
| `POST` | `/api/v1/auth/password` | 修改控制台密码 |
| `GET` | `/health` | 存活探针，返回版本（公开） |

### 元数据、引导与设置

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/v1/meta` | 能力词表与数据库结构版本 |
| `GET` | `/api/v1/onboarding` | 首次配置是否完成 |
| `GET` | `/api/v1/settings` | 读取全部设置分组，密文已遮蔽 |
| `PUT` | `/api/v1/settings/{group}` | 更新一个设置分组 |

### 存储

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/v1/storages` | 列出已加载的存储 |
| `POST` | `/api/v1/storages` | 新建存储 |
| `PUT` | `/api/v1/storages/{storage_id}` | 更新存储 |
| `DELETE` | `/api/v1/storages/{storage_id}` | 删除存储 |
| `POST` | `/api/v1/storages/{storage_id}/test` | 测试存储连接 |
| `GET` | `/api/v1/storages/{storage_id}/files` | 列出目录并返回能力集 |
| `GET` | `/api/v1/storages/{storage_id}/files/stat` | 查看单个路径 |
| `DELETE` | `/api/v1/storages/{storage_id}/files` | 删除单个文件（需显式令牌） |
| `POST` | `/api/v1/storages/{storage_id}/files/copy` | 复制单个文件（需显式令牌） |
| `POST` | `/api/v1/storages/{storage_id}/files/move` | 移动单个文件（需显式令牌） |

### 用户、目录、规则与监听

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/v1/users` | 列出用户 |
| `POST` | `/api/v1/users` | 新建用户 |
| `PUT` | `/api/v1/users/{id}` | 更新用户 |
| `DELETE` | `/api/v1/users/{id}` | 删除用户 |
| `GET` | `/api/v1/users/{id}/dirs` | 列出用户的存储目录 |
| `POST` | `/api/v1/users/{id}/dirs` | 为用户新增目录 |
| `DELETE` | `/api/v1/users/{id}/dirs/{dirID}` | 删除目录 |
| `GET` | `/api/v1/users/{id}/rules` | 列出用户规则 |
| `POST` | `/api/v1/users/{id}/rules` | 新建规则 |
| `POST` | `/api/v1/users/{id}/rules/presets` | 导入规则预设 |
| `DELETE` | `/api/v1/users/{id}/rules/{ruleID}` | 删除规则 |
| `GET` | `/api/v1/users/{id}/watches` | 列出用户监听的聊天 |
| `POST` | `/api/v1/users/{id}/watches` | 为用户新增监听 |
| `DELETE` | `/api/v1/users/{id}/watches/{chatID}` | 停止监听某个聊天 |

### Telegram 客户端

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/v1/telegram/status` | 机器人、UserBot 与 worker 状态 |
| `POST` | `/api/v1/telegram/bot/start` | 启动机器人 |
| `POST` | `/api/v1/telegram/bot/stop` | 停止机器人 |
| `POST` | `/api/v1/telegram/bot/restart` | 重启机器人 |
| `POST` | `/api/v1/telegram/userbot/login` | 开始 UserBot 登录 |
| `POST` | `/api/v1/telegram/userbot/login/{flow}/code` | 提交登录验证码 |
| `POST` | `/api/v1/telegram/userbot/login/{flow}/password` | 提交两步验证密码 |
| `DELETE` | `/api/v1/telegram/userbot/login/{flow}` | 取消登录流程 |
| `POST` | `/api/v1/telegram/userbot/logout` | 注销 UserBot |
| `POST` | `/api/v1/telegram/userbot/sync-peers` | 刷新 UserBot 对话缓存 |
| `GET` | `/api/v1/telegram/workers` | 列出机器人 worker |
| `POST` | `/api/v1/telegram/workers` | 新建 worker |
| `PUT` | `/api/v1/telegram/workers/{id}` | 更新 worker |
| `DELETE` | `/api/v1/telegram/workers/{id}` | 删除 worker |
| `POST` | `/api/v1/telegram/workers/{id}/start` | 启动 worker |
| `POST` | `/api/v1/telegram/workers/{id}/stop` | 停止 worker |
| `POST` | `/api/v1/telegram/workers/{id}/test` | 探测 worker 状态 |

### 任务与上传

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/v1/tasks` | 按条件列出任务记录 |
| `POST` | `/api/v1/tasks` | 创建任务 |
| `GET` | `/api/v1/tasks/{id}` | 查看单个任务 |
| `GET` | `/api/v1/tasks/{id}/metadata` | 读取任务的 Telegram 元数据 |
| `POST` | `/api/v1/tasks/{id}/cancel` | 取消排队或运行中的任务 |
| `POST` | `/api/v1/tasks/{id}/retry` | 重试失败任务 |
| `DELETE` | `/api/v1/tasks/{id}` | 删除已结束的任务记录 |
| `POST` | `/api/v1/uploads` | 以任务形式上传文件 |
| `GET` | `/api/v1/task-types` | 列出任务类型及其参数 |
| `GET` | `/api/v1/media-metadata` | 归一化 Telegram 媒体元数据 |

### 解析器、文件系统与系统

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/v1/parsers` | 列出已安装的解析器插件 |
| `POST` | `/api/v1/parsers` | 安装解析器插件 |
| `GET` | `/api/v1/filesystem` | 浏览服务器文件系统 |
| `GET` | `/api/v1/system/info` | 版本、运行时与路径 |
| `POST` | `/api/v1/system/restart` | 重启进程 |
| `GET` | `/api/v1/system/update` | 检查更新 |
| `POST` | `/api/v1/system/update` | 执行更新 |

