# API keys

Open **Security → API Keys** in the Web sidebar. Create a key for one of your teams, select the operations it needs, and copy the secret when it appears. The page shows the full secret only once. Keys expire after 90 days by default. You can choose a different expiration or choose no expiration when creating the key.

Each key uses your current role in its bound team. Team administrators can grant write permissions. The key loses the corresponding access when your role changes, and it stops working when you leave or are removed from the team. Revoke the key from this page to stop subsequent requests. To replace a key, create a new one, update your script, and revoke the old one.

## Call the API

Send the key in the `Authorization: Bearer` header over HTTPS. Use the main Hub URL.

```sh
curl --fail-with-body \
  -H "Authorization: Bearer ${MOSONA_API_KEY}" \
  'https://mosona.example.com/api/v1/automation/server'
```

The server list includes servers with monitoring disabled. It returns up to 50 items in `data.servers`. When `data.next_cursor` is nonempty, pass it as the `cursor` query parameter for the next page.

```sh
curl --fail-with-body -X PATCH \
  -H "Authorization: Bearer ${MOSONA_API_KEY}" \
  -H 'Content-Type: application/json' \
  --data '{"name":"Production EU","allow_monitor":true}' \
  'https://mosona.example.com/api/v1/automation/server/42'
```

## Permissions

All paths below start with `/api/v1/automation`. Read and write permissions are selected individually.

| Scope | Routes |
| --- | --- |
| `server:read` | `GET /server`, `GET /server/:id` |
| `monitor:read` | `GET /server/monitor`, `GET /server/monitor/:id`, `GET /server/monitor/:id/chart?time_frame=1h`, `GET /server/monitor/:id/realtime` |
| `category:read` | `GET /category` |
| `alert:read` | `GET /alert` |
| `alert:write` | `PUT /alert/:id`, `DELETE /alert/:item/:id` |
| `server:create` | `POST /server` |
| `server:update` | `PATCH /server/:id` |
| `server:delete` | `DELETE /server/:id` |

Server creation accepts URL-encoded form fields in the request body. Include `name`, `category_id`, and `mode` (`0` for SSH, `1` for active Agent, `2` for passive Agent). Set `allow_monitor=true` to enable monitoring. A newly created server is private unless you set `public_visible=true`. For SSH, provide the connection fields and SSH authentication. When asked to confirm an SSH host key, verify the fingerprint against the server and submit the confirmed `host_key` on the next attempt. The passive Agent response includes its enrollment token.

Server updates accept a JSON object with any of `name`, `category`, `weight`, `note`, and `allow_monitor`. Omitted fields retain their current values. Manage connection settings and credentials in the Web UI.

Alert updates accept form fields `item`, `threshold`, and `for_duration`. A positive ID targets a server. Use `-1` for team defaults. For team defaults, `override=true` applies the change to existing server rules as well. Use it as a form field on `PUT` or a query parameter on `DELETE`.

An expired, revoked, missing or invalid key returns HTTP `401`. A denied scope, current role, or source IP returns `403`.

## IP allowlists and reverse proxies

Enable the allowlist on a key to restrict it to 1–32 IPv4 addresses, IPv6 addresses, or CIDR ranges. Use the source address seen by the Hub, which may be your network's egress address.

For a directly exposed Hub, the source is the connection's peer address. If the Hub is behind a reverse proxy, configure the **proxy's** addresses in the Hub environment. For example, if the Hub sees one proxy as `10.20.0.5`:

```dotenv
API_KEY_TRUSTED_PROXY_CIDRS=10.20.0.5/32
```

Use the addresses the Hub actually sees and list each trusted hop. Configure the proxy to append its immediate client's address to `X-Forwarded-For` or replace the header with the verified source. A trusted chain is read from right to left, and the first address outside the configured proxy networks is used for the allowlist. A request from a trusted proxy with no usable client address fails the allowlist check.
