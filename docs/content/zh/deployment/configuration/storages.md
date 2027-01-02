---
title: "存储端配置"
---

# 存储端配置

在 Web 控制台的 **存储** 页面添加存储时填写以下字段。每个存储还有 `enable` 开关：停用的存储会保留记录与名称，但不会被加载，因此在重新启用之前，任何命令、规则、传输或接口调用都无法使用它。

存储名称支持空格、中文与常用符号（最多 64 字符，不可含控制字符）。在 `/dirs`、`/transfer` 等命令中引用含空格的名称时需加双引号。名称可在 Web 控制台随时更改，用户默认存储、目录及规则均基于内部存储 ID 关联，不受重命名影响。

## 冲突处理

除非显式要求覆盖，保存操作不会替换已存在的文件。目标名称已被占用时，文件会以紧随其后的空闲名称保存（如 `photo_1.jpg`、`photo_2.jpg`），任务、元数据 sidecar 与历史记录都会写入这个实际名称。各存储端的冲突检测方式不同：本地磁盘、S3、WebDAV 与 Telegram 在写入前先占用名称（Telegram 通过保存台账），Alist 先在目标旁边上传再以不覆盖的重命名发布，Rclone 先上传到暂存名称再移动到目标位置。Alist 与 Rclone 的复查与发布在同一进程锁内完成，因此本程序的两个并发保存不会互相覆盖；若其他程序在同一时刻写入相同路径，仍可能抢先，下一次保存会选择其他名称。

## 文件操作

每个后端只支持它真正能做的操作，接口与控制台都从运行中的实例读取该清单，而不是查表：

| 后端 | Test | Stat | 列出 | 读取 | 删除 | 复制 | 移动 |
|---|---|---|---|---|---|---|---|
| 本地磁盘 | 支持 | 支持 | 支持 | 支持 | 仅文件 | 支持 | 支持（重命名） |
| Alist | 支持 | 支持 | 支持 | 支持 | 仅文件 | 支持 | 支持 |
| WebDAV | 支持 | 支持 | 支持 | 支持 | 仅文件 | 支持 | 支持 |
| S3 | 支持 | 支持 | 不支持 | 不支持 | 支持 | 支持（服务端） | 复制后删除 |
| Rclone | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | `moveto` |
| Telegram | 支持 | 支持（账本） | 支持（账本） | 不支持 | 仅已映射行 | 转发 | 复制后删除 |

`Test` 用于存储页面的连接测试。传输的源存储必须支持 `读取`，因此 S3 与 Telegram 存储可以作为传输目标，却不能作为传输源，这类传输在开始前就会被拒绝。S3 也不支持列出目录：在 S3 存储上浏览目录会返回 `not_supported`，保存、Stat、删除、复制与移动仍然可用。

删除从不是递归的。所有后端都会拒绝目录路径，因此单个请求无法删掉整棵树；WebDAV 会在发出请求前拒绝集合，因为按规范删除集合是递归的。

复制与移动不会自行改名。目标已存在时返回冲突，除非调用方要求覆盖；覆盖会替换目标，而不是留下两份文件。S3、Rclone 与 Telegram 无法原子移动：它们先复制再删除，并在复制前把这次移动写入数据库、删除后清除记录。启动时若发现该记录，会补完移动——目标保存着同一对象时删除源，目标属于其他内容时放弃记录，避免误删源文件。

删除文件同时会清除其去重条目与已保存路径记录，因此再次保存相同内容可以成功，而不会被判定为已存在而跳过。

Telegram 的列出与 Stat 来自已保存路径账本，而不是聊天本身：只能看到本程序记录过的路径。Telegram 只能修改在记录消息 ID 之后保存的路径。旧版本保存的行，或一次拆分上传把同一路径变成多条消息的情况，没有唯一可改动的消息：Stat 与列出正常，删除、复制与移动返回 `not_supported`。这些文件仍留在聊天中，也仍然可以重新发送。文件会写入配置的会话与论坛主题；发送到 Telegram 存储的相册是一条最多 10 项的媒体组，需要拆分的超大视频会变成多条消息，账本将其记为一条未映射路径。

控制台的文件浏览与 API 的存储文件接口在执行破坏性操作时要求显式配置 `web.api_token`；未配置时返回 `403 not_configured`，不会接受启动时打印的进程令牌。

## Alist

`type=alist`

不支持流式下载（Stream 模式）。

```text
url = "https://alist.example.com" # Alist 的 URL
username = "your_username"  # Alist 的用户名
password = "your_password" # Alist 的密码
base_path = "/path/saveanybot" # Alist 中的基础路径, 所有文件将存储在此路径下
token_exp = 3600 # Alist 访问令牌的自动刷新时间, 单位秒
upload_response_header_timeout = 0 # 上传请求体发送完成后等待响应头的秒数, 0 表示不限制
token = "your_token" 
# Alist 的访问令牌, 可选, 如果不设置则使用用户名和密码进行身份验证. 
# 使用 token 验证时无法自动刷新 token
```

## 本地磁盘

`type=local`

```text
base_path = "./downloads" # 本地存储的基础路径, 所有文件将存储在此路径下
```

存储路径始终相对于 `base_path`。会越出该目录的路径（`..` 段、绝对路径、Windows 盘符前缀或 NUL 字节）会被拒绝而不是写入，因此构造出的文件名无法在存储根目录之外创建、移动或删除任何内容。

## WebDAV
`type=webdav`

```text
url = "https://webdav.example.com" # WebDAV 的 URL
username = "your_username"  # WebDAV
password = "your_password" # WebDAV 的密码
base_path = "/path/to/webdav" # WebDAV 中的基础路径, 所有文件将存储在此路径下
upload_response_header_timeout = 0 # 上传请求体发送完成后等待响应头的秒数, 0 表示不限制
```

写穿型 WebDAV/Alist 后端可能在接收完请求体后继续上传或落盘，再返回响应头。若大文件上传稳定在 30 秒后超时，可保持默认值 `0` 或设置更大的秒数。

## S3

`type=s3`

不支持流式传输：流式任务会先落盘再上传，因此上传失败可以重试而无需重新下载。

```text
endpoint = "https://s3.example.com" # S3 的端点, 默认为 aws S3 的端点
region = "us-east-1" # S3 的区域, 留空时使用 us-east-1
access_key_id = "your_access_key_id" # S3 的访问密钥 ID
secret_access_key = "your_secret_access_key" # S3 的秘密访问密钥
bucket_name = "your_bucket_name" # S3 的存储桶名称
base_path = "/path/to/s3" # S3 中的基础路径, 所有文件将存储在此路径下
virtual_host = false # 使用虚拟主机风格的 URL, 默认为 false
```

`region` 会原样参与每个请求的签名，因此留空时会被替换为 `us-east-1`，而不会以空值签名。`endpoint` 留空时按区域推导 AWS 端点（`us-east-1` 为 `https://s3.amazonaws.com`，其他区域为 `https://s3.<region>.amazonaws.com`）。

虚拟主机风格的 URL 示例:

```
https://your_bucket_name.s3.example.com/path/to/s3/your_file
```

路径风格(关闭 virtual_host)的 URL 示例:

```
https://s3.example.com/your_bucket_name/path/to/s3/your_file
```

第三方 S3 兼容服务通常采用路径风格 URL，AWS S3 则默认使用虚拟主机风格。具体请参考对应服务文档。

## Telegram

`type=telegram`

不支持流式下载（Stream 模式）。

```text
# Telegram 聊天 ID, Bot 将把文件发送到这个聊天
chat_id = "-1001234567890" # Bot API 聊天 ID（用户为正数，普通群为负数，超级群/频道使用 -100...）
# 论坛话题的根消息 ID, 0 表示不指定话题. 所有发送都会回复到该根消息, 从而发送到对应话题
topic_id = 0
# 是否强制使用文件方式发送, 默认为 false
force_file = false
# 是否跳过大文件, 默认为 false. 如果启用, 超过 Telegram 限制的文件将不会上传.
skip_large = false
# 超限视频是否使用 FFmpeg 分割为单组（最多 10 个）独立播放的小视频；失败或超过 10 段时回退为 ZIP 分卷.
split_large_video = false
# 分卷大小, 单位 MB. 设为 0 时使用实际上传账号的限制：Bot/普通用户为 2000 MB，Premium 用户为 4000 MB.
# 超过该大小的文件将被分割成多个部分上传；非视频使用 ZIP 格式.
# 当 skip_large 启用时, 该选项无效.
split_size_mb = 0
# 没有实时 caption 时，用元数据中的消息文本作为发送 caption
use_metadata_caption = false
# 没有实时分组信息时，用元数据 grouped_id 将文件作为媒体组发送
use_metadata_album = false
# 两次发送之间的间隔秒数, 0 使用默认值 (2)
rate_limit = 0
# 速率限制的突发数量, 0 使用默认值 (1)
rate_burst = 0
```

启用消息元数据后，Telegram 存储会直接消费元数据，不会把 `.meta.json` 作为文件上传。`use_metadata_caption` 在没有实时 caption 时用原消息文本还原 caption；`use_metadata_album` 在没有实时分组信息时用元数据 `grouped_id` 将文件作为媒体组发送。两项默认关闭。媒体组只会在第一个文件上添加 caption，以符合 Telegram 客户端行为。

## Rclone

`type=rclone`

通过 [rclone](https://rclone.org/) 命令行工具支持多种云存储服务. 需要先安装 rclone 并配置好远程存储.

```text
# rclone 配置的远程名称, 可以是任何在 rclone.conf 中配置的远程
remote = "mydrive"
# 在远程存储中的基础路径, 所有文件将存储在此路径下
base_path = "/telegram"
# rclone 配置文件的路径, 可选, 留空使用默认路径 (~/.config/rclone/rclone.conf)
config_path = ""
# 传递给 rclone 命令的额外参数, 可选
flags = ["--transfers", "4", "--checkers", "8"]
```

### 配置 rclone 远程

首先需要配置 rclone 远程，运行 `rclone config` 进行交互式配置，或直接编辑 `rclone.conf` 文件。

支持 Google Drive、Dropbox、OneDrive、S3 兼容存储、SFTP/FTP 等服务，详见 [rclone 官方文档](https://rclone.org/overview/)。

### 使用示例

配置 Google Drive 后，在 **存储** 页面新增类型为 `rclone` 的存储并填写如下字段：

```text
name = "GoogleDrive"
remote = "gdrive"
base_path = "/SaveAnyBot"
```

如果使用自定义的 rclone 配置文件：

```text
name = "MyRemote"
remote = "myremote"
base_path = "/backup"
config_path = "/path/to/rclone.conf"
flags = ["--progress"]
```
