---
title: "Save Files Outside Telegram"
weight: 9
---

# Save Files Outside Telegram

Besides files on Telegram, the bot can also save files from other websites via JavaScript plugins or built-in parsers.

> See the [Contributing Parsers](../../contribute) document for details.

Send a link that matches a parser. Built-in parsers:

- Twitter
- Kemono

## JavaScript plugin API

JavaScript plugins register one parser with:

```js
registerParser({
  metadata: {
    name: 'example',
    version: '1.0.0',
    apiVersion: '1',
    description: 'Example plugin',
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

`apiVersion` is the plugin ABI version and is independent of the plugin's own `version`. The current ABI is `"1"`; plugins with another value are rejected. The available globals are `console`, `ghttp` (`get`, `getJSON`, `postJSON`, `head`), and `playwright`. `parse` returns an `Item` with `resources` containing `url`, `filename`, optional `mime_type`, `extension`, `size`, `hash`, `headers`, and `extra`.

## Trust and egress policy

An installed parser is trusted code: it runs inside the bot, and only the instance owner can install one (`/parser install` or the Parsers page).

`ghttp` refuses to connect to loopback, private, link-local (including the `169.254.169.254` and `100.100.100.200` cloud metadata endpoints), carrier-grade NAT, multicast and unspecified addresses. A plugin that legitimately talks to a private host, such as a LAN media server, names it in its metadata:

```js
metadata: {
  name: 'lan-media',
  version: '1.0.0',
  // Exact hosts, or *.suffix for a whole domain.
  allowHosts: ['media.internal', '*.home.arpa'],
}
```

The same rule is enforced when the connection is opened, so a hostname that resolves to a private address is refused as well. The policy is a mitigation, not a sandbox: a plugin you install can still reach any public host. A proxy configured under the parser settings decides egress for proxied requests instead.

Every plugin has a SHA-256 recorded next to it (`<plugin>.js.sha256`) when it is installed or loaded. The Parsers page lists the current digest, and a plugin file edited outside the bot is reported in the log instead of silently changing what runs.
