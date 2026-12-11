# Behind a reverse proxy

Anything beyond `localhost` needs Reeltinee behind a reverse proxy that
terminates TLS. Reeltinee needs https for more than privacy:

- sign-in cookies are marked `Secure` (and named `__Host-…`) only on an
  `https://` `REELTINEE_BASE_URL`;
- the Reeltinee engine (WebGPU), installing to a home screen, casting and
  picture-in-picture all need a secure context, so over plain http the
  browser's own player takes over and those features are missing;
- an identity provider will usually only redirect to an https callback.

## What the proxy must do

- **Forward to Reeltinee's port** (8080), and publish that port only to the
  proxy: `127.0.0.1:8080:8080` in compose, or a shared Docker network with
  no published port at all.
- **Not buffer responses, and not cut long requests short.** A live channel
  is one response that lasts for hours; a proxy that buffers it stalls the
  player, and one with a 60-second read timeout ends it.
- **Pass the client address** in `X-Forwarded-For`, and name the proxy in
  `REELTINEE_TRUSTED_PROXIES` (an address or a CIDR). Otherwise every request
  seems to come from the proxy, and one person's failed sign-ins rate-limit
  everyone. Reeltinee reads only `X-Forwarded-For` from trusted proxies, never
  `X-Forwarded-Host`.
- **Keep the `Host` header** people used, or set it to the public name.

Then set `REELTINEE_BASE_URL` to the public address, e.g.
`https://tv.example.com`.

## Caddy

Caddy gets a certificate on its own and streams by default:

```caddyfile
tv.example.com {
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
```

```yaml
environment:
  REELTINEE_BASE_URL: "https://tv.example.com"
  # Where the proxy's requests come from as Reeltinee sees them. Reeltinee in Docker
  # with a published port sees a proxy on the host as the Docker bridge's gateway,
  # not 127.0.0.1: use that network's subnet (docker network inspect bridge, or the
  # compose project's network), or the shared network's when the proxy is a container.
  REELTINEE_TRUSTED_PROXIES: "172.16.0.0/12"
```

## nginx

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name tv.example.com;
    ssl_certificate     /etc/letsencrypt/live/tv.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/tv.example.com/privkey.pem;

    client_max_body_size 8m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_request_buffering off;
        proxy_read_timeout 6h;
        proxy_send_timeout 6h;
    }
}
```

## Traefik

With the Docker provider, label the Reeltinee service and give Traefik's
entrypoint long timeouts (Traefik streams without buffering unless a
buffering middleware is added):

```yaml
services:
  reeltinee:
    labels:
      traefik.enable: "true"
      traefik.http.routers.reeltinee.rule: "Host(`tv.example.com`)"
      traefik.http.routers.reeltinee.entrypoints: "websecure"
      traefik.http.routers.reeltinee.tls.certresolver: "letsencrypt"
      traefik.http.services.reeltinee.loadbalancer.server.port: "8080"
    environment:
      REELTINEE_BASE_URL: "https://tv.example.com"
      REELTINEE_TRUSTED_PROXIES: "172.16.0.0/12"   # the Docker network Traefik reaches Reeltinee on
```

In Traefik's static configuration, set
`entryPoints.websecure.transport.respondingTimeouts.writeTimeout` and
`readTimeout` to `0` (no limit); Traefik's defaults can end long streams.

## Checking it

- `curl -sI https://tv.example.com/healthz` answers 200.
- Behind a load balancer or on Kubernetes, use `/readyz` for readiness. It
  answers 503 from the moment Reeltinee starts shutting down, so no new
  viewer is sent to it, and while its database doesn't answer. Keep
  `/healthz` for liveness. Allow about a minute
  for shutdown (`terminationGracePeriodSeconds: 75`): it writes everyone's
  last position and stops FFmpeg. Open plays end at shutdown, and the
  players start them again where they were once a server answers.
- **Settings, Server** shows the address you set.
- Play a live channel for ten minutes: if it stops at a round number of
  seconds, a proxy timeout is cutting it.
- A warning at startup that `REELTINEE_BASE_URL` isn't https means the cookies
  aren't `Secure`.
