# StackQL PQC migration plan

## Configuration and ownership

OmniSDK owns TLS policy resolution and the client, server, and HTTP transport builders. StackQL parses `--cryptography` once, selects policies by endpoint, and passes typed DTOs to OmniSDK. Standalone Go callers can use the same DTOs. The PostgreSQL wire server consumes a configured TLS config and enforces the TLS requirement during protocol negotiation.

```sh
--cryptography '{
  "tls": {
    "default": {"shorthand": "hybrid"},
    "deny_key_exchange_groups": ["P-521"]
  },
  "pg": {
    "server": {"tls": {"shorthand": "x25519-mlkem768-only"}},
    "client": {"tls": {"shorthand": "hybrid"}}
  },
  "http": {
    "proxy": {"tls": {"shorthand": "pqc_only"}},
    "clients": {
      "default": {"tls": {"shorthand": "hybrid"}},
      "aws": {
        "tls": {
          "shorthand": "hybrid",
          "min_version": "1.3",
          "deny_key_exchange_groups": ["X25519"]
        }
      }
    }
  },
  "mcp": {
    "clients": {"default": {"tls": {"shorthand": "hybrid"}}},
    "servers": {"default": {"tls": {"shorthand": "pqc_only"}}}
  }
}'
```

## TLS policy resolution

- Resolve a named endpoint first, then its client or server default, then `tls.default`. Use `hybrid` when the global default is absent. MCP over HTTP uses its MCP destination policy and the separate HTTP proxy policy when proxied.
- Support TLS objects with `shorthand` and optional tighter controls. Also support explicit configuration with fields such as `required`, `min_version`, `key_exchange_groups`, and `deny_key_exchange_groups`.
- Define `hybrid` as hybrid preference with classical fallback, and `classical` as classical key exchange. Define `pqc_only` as requiring TLS 1.3 and a post-quantum component in the negotiated exchange, including hybrid groups. Define `x25519-mlkem768-only` as requiring TLS 1.3 and permitting only that group.
- Expand the shorthand, intersect its groups with any explicit allowlist, and subtract the endpoint and deployment-wide denylists. Apply global denials to every endpoint, including both proxy legs. Endpoint restrictions may raise the minimum version and require TLS.
- Match group identifiers exactly. Denying standalone `X25519` leaves `X25519MLKEM768` eligible. Group lists express permission; negotiation preference depends on the TLS implementation.
- Reject unknown values, conflicting constraints, empty effective group sets, and configurations the selected transport cannot enforce. Verify group support and the interaction with `GODEBUG=tlsmlkem=0` against the pinned Go toolchain.
- Preserve existing certificates, keys, trust roots, hostname verification, mTLS, and proxy credentials. Clone caller configs before applying policy and account for TLS callbacks and custom dialers that can replace configuration. Certificate and JWT signatures and cipher-suite controls are separate from the initial key-exchange scope.

## Implementation sequence

1. **OmniSDK.** Land the DTOs, resolver, TLS builders, and HTTP transport builder. Give HTTPS proxy TLS and destination TLS independently configured policies. The destination handshake runs inside CONNECT for tunneled HTTPS. Fail if a policy requires TLS to a plaintext HTTP proxy. Prove both HTTPS handshakes with different policies before migrating callers. Apply the builder to OmniSDK-owned provider and authentication traffic and audit OAuth, JWKS, metadata, and registry paths for transport injection.
2. **psql-wire.** Add an option for a configured server TLS config and consume it during the handshake. Enforce required TLS during PostgreSQL negotiation so plaintext cannot bypass strict policy. StackQL obtains the config from OmniSDK using `pg.server` and the existing `pgsrv.tls` certificate and client-CA settings. For outbound PostgreSQL, apply `pg.client` through the database driver's TLS hook and inspect fallback configurations, including plaintext and alternate hosts.
3. **StackQL.** Wire the CLI and migrate the registry transport used for provider document downloads, the outbound MCP client, and the MCP server's outbound OAuth client to the OmniSDK HTTP builder. Keep the existing `http.proxy.*` settings for connection details. Apply the OmniSDK server builder to inbound MCP HTTPS and preserve access-management mTLS.
4. **Remaining boundaries.** Inventory OTLP exporters, package and query-library downloads, database drivers, and direct uses of default HTTP clients. Record the owner and enforcement hook for each, including any local-only OAuth callback. Document supported policy settings, proxy coverage, and negotiated TLS version and key-exchange diagnostics.

## Verification

Test shorthand expansion, constraint conflicts, global denylist precedence, and certificate and CA preservation. Exercise independently configured proxy and destination handshakes, custom CA and mTLS, PostgreSQL hybrid negotiation, rejection of plaintext and classical-only peers under strict policy, and outbound database fallback behavior. Exercise registry downloads and MCP through their normal StackQL entry points. Add Robot scenarios for user-visible regressions using the applicable repository skills.

Run targeted TLS tests, then the repository checks:

```sh
python cicd/python/build.py --build
python cicd/python/build.py --test
python cicd/python/build.py --robot-test
golangci-lint run
```

## Migration checklist


**Table M-1**: Migration aspects

| Aspect | Description | Migration status | Evidence logged |
| --- | --- | --- | --- |
| Opt-in enforcement of server PQC. |  Not yet implemented, however PQC primitives are already supported by existing `go` version `>= 1.27`.  |  ❌  |  ❌ |
| Turn on X25519MLKEM768 in your servers, load balancers, reverse proxies, and API gateways. |  Applies to the `stackql` mcp resverse proxy and a bunch of vendor hosting infra.  |  ❌ |  ❌ |
| Configurable, opt-in enforcement TLS 1.3 and disablement of TLS 1.2 fallbacks. | Applies to all servers, clients and proxies.  Not yet implemented, however PQC primitives are already supported by existing `go` version `>= 1.27`.  |  ❌ |  ❌ |
| Test ML-DSA certificates for provider signing in provider registry and verification in `stackql`.  | This only pertains to our document signing and it is done.  |  ✅  | ❌ |
| Log live TLS traffic to find and isolate legacy apps still using classical crypto.  | Will be a repeated step in the migration and evidence processes.  | ⚠️  | ❌ |


**Table M-2**: Affected assets

| Asset | Type | Migration status | Evidence logged |
| --- | --- | --- | --- |
| `stackql` |  Application  |  ❌  |  ❌ |
| `omnisdk` |  Library  |  ❌  |  ❌ |
| `psql-server` |  Library  |  ❌  |  ❌ |
| `provider-registry` |  Application  |  ❌  |  ❌ |
| stackql.io website |  Cloudflare PAAS   |  ❌  |  ❌ |
| stackqlstudios.io website |  Cloudflare PAAS   |  ❌  |  ❌ |
| Dashboard frontends |  Cloudflare PAAS  |  ❌  |  ❌ |
| Dashboard backends |  VM-based postgres  |  ❌  |  ❌ |
