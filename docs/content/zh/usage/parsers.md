---
title: "转存 Telegram 之外的文件"
weight: 9
---

# 转存 Telegram 之外的文件

除 Telegram 文件外，Bot 还可通过内置解析器或 JavaScript 插件转存第三方网站内容。

> 编写与贡献解析器请参阅[相关文档](../../contribute)。

向 Bot 发送符合解析器要求的链接。内置解析器：

- Twitter
- Kemono

## JavaScript 插件 API

JavaScript 插件通过以下结构注册解析器：

```js
registerParser({
  metadata: {
    name: 'example',
    version: '1.0.0',
    apiVersion: '1',
    description: '示例插件',
    author: 'you',
  },
  canHandle(url) { return url.includes('example.com') },
  parse(url) {
    return {
      site: 'example',
      url,
      title: 'Example',
      resources: [{ url: 'https://cdn.example.com/file.zip', filename: 'file.zip' }],
    }
  },
})
```

`apiVersion` 是插件 ABI 版本，与插件自身的 `version` 独立。当前 ABI 为 `"1"`，其他值会被拒绝。可用全局对象为 `console`、`ghttp`（`get`、`getJSON`、`postJSON`、`head`）和 `playwright`。`parse` 返回 `Item`，其中 `resources` 支持 `url`、`filename`，以及可选的 `mime_type`、`extension`、`size`、`hash`、`headers`、`extra`。

## 信任模型与出网策略

已安装的解析器属于受信任代码：它在 Bot 进程内运行，且只有实例所有者可以安装（`/parser install` 或解析器页面）。

`ghttp` 默认拒绝连接回环、私有、链路本地（含 `169.254.169.254` 与 `100.100.100.200` 云元数据端点）、运营商级 NAT、组播和未指定地址。若插件确实需要访问内网主机（例如局域网媒体服务器），在元数据中声明：

```js
metadata: {
  name: 'lan-media',
  version: '1.0.0',
  // 精确主机名，或 *.后缀 覆盖整个域
  allowHosts: ['media.internal', '*.home.arpa'],
}
```

同样的规则在建立连接时也会生效，因此解析到私有地址的主机名同样会被拒绝。该策略是缓解措施而非沙箱：安装的插件仍可访问任意公网主机。若在解析器设置中配置了代理，则由代理决定被代理请求的出网目标。

每个插件安装或加载时都会在文件旁记录 SHA-256（`<plugin>.js.sha256`）。解析器页面会显示当前摘要；在 Bot 之外被修改的插件文件会被记录到日志，而不会静默改变实际运行的代码。
