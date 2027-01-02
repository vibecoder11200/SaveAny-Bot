---
title: "从 v0 升级"
weight: 15
---

# 从 v0 升级

v1 使用本地 SQLite 数据库保存配置。首次启动若检测到 v0 的 `config.toml`，会自动导入该配置；此后所有配置均在 Web 控制台管理。

本分支还可以迁移 v0 数据库：用 `--fork-db`（或环境变量 `SAVEANY_FORK_DB`）指向 v0 数据库的副本，会以单个事务导入用户、目录、规则、监听（含追平游标）、内容去重账本和 Telegram 已保存路径账本。进行中的任务与 gotgproto 会话文件无法迁移：请先清空任务队列，并准备重新登录。

v1 不迁移 Telegram 会话。旧版 `session.db` 与 `usersession.db` 由 gotgproto 创建，已不再读取。Bot 将使用当前 Token 重新登录，Userbot 则需在 Web 控制台重新登录。升级前请完整备份数据。

## 1. 停止并备份

先停止 v0，再备份配置、数据和下载目录：

```bash
docker compose down
cp -a config.toml data downloads /path/to/backup/
```

如果使用二进制部署，直接停止进程后备份相同目录即可。

不要同时运行 v0 和 v1，也不要让两个实例共用同一个 `data/` 目录。

## 2. 复制 v0 数据库副本

v1 不会在原地打开 v0 数据库。若配置的数据库路径上是一个带有 v0 表的文件，进程会拒绝启动，因为打开它就等于原地迁移掉唯一的回滚依据。请复制一份，再导入副本：

```bash
mkdir -p data-v1 backups
cp data/saveany.db backups/v0-saveany.db
```

| v0 文件 | v1 | 说明 |
|---|---|---|
| `data/saveany.db` | 通过 `--fork-db` 从副本一次性导入；原文件保留作备份与回滚依据 | 用户、目录、规则、监听（含游标）、内容去重账本和 Telegram 已保存路径账本。进行中任务的记录只统计并在摘要中报告，不导入。 |
| `data/session.db`、`data/usersession.db` | 忽略 | 确认已备份后可删除。 |

导入过程对源数据库只读，写入新数据库的单个事务，并写入 `meta.fork_db_imported` 标记：重复运行不会重复导入，导入失败时新数据库保持原样。`--config` 是有效导入的前提：v0 中记录的存储名要映射到 `config.toml` 导入生成的存储记录，若引用的存储名一个都无法解析，导入会拒绝执行且不写标记。存储名无法解析的行会被跳过并在摘要中计数。

v1 使用新的会话文件：

| 文件 | 说明 |
|---|---|
| `data/bot_session.db` | Bot 会话 |
| `data/userbot_session.db` | Userbot 会话 |

Bot 使用当前 Token 重新登录。启用 Userbot 时，请稍后在 Telegram 页面重新登录。

## 3. 首次启动时导入

首次启动必须让 v1 能读到旧版 `config.toml`，同时需要 v0 数据库副本。这些挂载只需保留一次运行：

```yaml
services:
  saveany-bot:
    image: ghcr.io/vibecoder11200/saveany-bot:latest
    restart: unless-stopped
    ports:
      - "28080:28080"
    environment:
      SAVEANY_LISTEN: 0.0.0.0:28080
      SAVEANY_FORK_DB: /backups/v0-saveany.db
    volumes:
      - ./data-v1:/app/data
      - ./config.toml:/app/config.toml:ro
      - ./backups:/backups:ro
      - ./downloads:/app/downloads
      - ./cache:/app/cache
```

`SAVEANY_FORK_DB` 是 `--fork-db` 的环境变量形式；容器入口脚本不转发命令行参数，因此容器中请使用该变量。`data/` 请挂载新目录：挂载旧目录会让 v0 文件重新落在活动数据库路径上，从而被拒绝启动。

```bash
docker compose up -d
docker compose logs -f saveany-bot
```

二进制部署：

```bash
./saveany-bot --config /path/to/config.toml --fork-db /backups/v0-saveany.db
```

省略 `--config` 时，v1 会依次查找工作目录下的 `./config.toml` 和 `/etc/saveany/config.toml`。

启动日志会分别报告两次导入（先是 `Legacy configuration imported into the database`，随后是带各表计数的 `Fork database imported`）。看到日志后即可移除 `config.toml` 与 `--fork-db` 输入并重启；v1 会为两者各写入导入标记，不会重复导入。`config.toml` 中的 `db.session` 和 `telegram.userbot.session` 会被忽略，v1 始终使用新的会话文件路径。

## 4. 登录并核对

启动日志会打印带访问 Token 的 Web UI 直达地址，直接打开即可登录。如果首次启动没有设置 `SAVEANY_ADMIN_PASSWORD`，备用管理员密码也会打印在日志中：

```bash
docker compose logs saveany-bot | grep -E "Web UI available at|Generated web admin password"
```

登录后打开 **指南**，确认：

- Bot 已使用当前 Token 重新连接。
- 若启用了 Userbot，已重新登录并显示账号。
- 存储已启用且没有初始化错误。
- 用户列表包含原有账号。v0 配置中不存在的旧用户会被禁用，需要时手动启用。
- 从 `config.toml` 导入的存储、用户和设置仍然存在。
- 从 v0 数据库导入的目录、规则和监听仍然存在；`/watch` 会列出这些监听及其存储、目录和媒体类型筛选条件。
- `/history stats` 显示账本统计，包含 v0 时期的记录。

然后向 Bot 发送一个文件或 Telegram 消息链接，确认任务能正常完成。

## 5. 迁移之后

- 修改 `config.toml` 不再生效，请直接在 Web 控制台调整设置。
- MinIO 存储会在启动时转换为 `s3`，请在 Web 控制台核对 Endpoint、密钥和 Bucket。
- 更新前备份整个 `data/` 目录，并保留 Docker 数据卷。
- Docker 更新使用 `docker compose pull && docker compose up -d`。
- 若更换 Bot Token，建议删除 `data/bot_session.db` 后重启，避免旧会话不匹配。

## 常见问题

### 未导入配置

确认配置文件路径正确、内容仍是合法 TOML，并检查启动日志。导入标记只会在导入成功后写入；已有同名存储或配置组不会被覆盖。

### 未导入 v0 数据库

先看启动日志：没有标记说明导入跑过但失败了。常见原因是缺少 `--config`（v0 中的存储名要映射到配置导入生成的存储记录，缺少时导入会拒绝执行），以及配置里已不存在对应的存储名。修正输入后重启即可，导入会一直重试直到某次成功。

### 旧会话未迁移

v1 不读取旧版 gotgproto 的 `session.db` 或 `usersession.db`。Bot 会使用当前 Token 自动重新登录；启用 Userbot 时，在 Telegram 页面重新登录即可。旧文件可以保留在备份中，确认不再需要后删除。

### 本地存储路径失效

v0 的本地存储路径相对于进程工作目录。Docker 中通常是 `/app`，请确认 `downloads/` 仍挂载到同一路径。

### 忘记登录密码

查看首次启动日志中的 `Generated web admin password`。密码只保存哈希，无法从数据库还原；若日志已丢失，请先备份数据库，再清空其中的 `auth` 设置并重启，重新生成密码。

## 相关文档

- [安装与更新](../installation)
- [Web 控制台配置](../configuration/)
- [使用帮助](../../usage/)
