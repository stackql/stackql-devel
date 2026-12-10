# stackql PQC migration plan

## Configuration and ownership

omnisdk owns TLS policy resolution and the client, server, and HTTP transport builders. stackql parses `--cryptography` once, selects policies by endpoint, and passes typed DTOs to omnisdk. Standalone Go callers can use the same DTOs. The PostgreSQL wire server consumes a configured TLS config and enforces the TLS requirement during protocol negotiation.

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

1. **omnisdk.** Land the DTOs, resolver, TLS builders, and HTTP transport builder. Give HTTPS proxy TLS and destination TLS independently configured policies. The destination handshake runs inside CONNECT for tunneled HTTPS. Fail if a policy requires TLS to a plaintext HTTP proxy. Prove both HTTPS handshakes with different policies before migrating callers. Apply the builder to omnisdk-owned provider and authentication traffic and audit OAuth, JWKS, metadata, and registry paths for transport injection.
2. **psql-wire.** Add an option for a configured server TLS config and consume it during the handshake. Enforce required TLS during PostgreSQL negotiation so plaintext cannot bypass strict policy. stackql obtains the config from omnisdk using `pg.server` and the existing `pgsrv.tls` certificate and client-CA settings. For outbound PostgreSQL, apply `pg.client` through the database driver's TLS hook and inspect fallback configurations, including plaintext and alternate hosts.
3. **stackql.** Wire the CLI and migrate the registry transport used for provider document downloads, the outbound MCP client, and the MCP server's outbound OAuth client to the omnisdk HTTP builder. Keep the existing `http.proxy.*` settings for connection details. Apply the omnisdk server builder to inbound MCP HTTPS and preserve access-management mTLS.
4. **Remaining boundaries.** Inventory OTLP exporters, package and query-library downloads, database drivers, and direct uses of default HTTP clients. Record the owner and enforcement hook for each, including any local-only OAuth callback. Document supported policy settings, proxy coverage, and negotiated TLS version and key-exchange diagnostics.

## Verification

Test shorthand expansion, constraint conflicts, global denylist precedence, and certificate and CA preservation. Exercise independently configured proxy and destination handshakes, custom CA and mTLS, PostgreSQL hybrid negotiation, rejection of plaintext and classical-only peers under strict policy, and outbound database fallback behavior. Exercise registry downloads and MCP through their normal stackql entry points. Add Robot scenarios for user-visible regressions using the applicable repository skills.

Run targeted TLS tests, then the repository checks:

```sh
python cicd/python/build.py --build
python cicd/python/build.py --test
python cicd/python/build.py --robot-test
golangci-lint run
```

## Migration checklist

**Table M-1. Migration requirements**

| Requirement | Evidence needed | Migration status | Evidence logged |
| --- | --- | --- | --- |
| Hybrid TLS support | Record the negotiated group for each in-scope TLS hop. Go has included `X25519MLKEM768` in its default group list since Go 1.24. Verify deployed endpoints individually. | ⚠️ | ❌ |
| Opt-in server enforcement of hybrid or post-quantum key exchange | Under strict policy, a classical-only TLS 1.3 client fails and a compatible client completes a request or query using an allowed group. | ❌ | ❌ |
| Opt-in client enforcement of hybrid or post-quantum key exchange | Under strict policy, a classical-only TLS 1.3 server fails and a compatible server completes a request or query using an allowed group. Test each HTTPS proxy leg independently, keeping the other leg compatible. | ❌ | ❌ |
| Opt-in TLS 1.3 minimum | With TLS 1.3 required, a TLS 1.2-only peer fails. Test plaintext rejection separately where the protocol supports fallback, including PostgreSQL. | ❌ | ❌ |
| ML-DSA provider document signing and verification | Log successful verification of a signed registry document and rejection of a tampered copy. | ✅ | ❌ |
| Live TLS telemetry | Record TLS versions, negotiated groups, and handshake failures where exposed to identify legacy peers and monitor rollout. | ⚠️ | ❌ |

For each enforcement test, record the endpoint or hop, policy, peer capabilities, and outcome. Record the negotiated TLS version and group for successful connections. Where a managed hop supports hybrid negotiation but offers no strict enforcement control, document the available control and mark enforcement unavailable.

**Table M-2. Affected assets**

| Asset | TLS boundary or scope | Migration status | Evidence logged |
| --- | --- | --- | --- |
| `stackql` | Provider document downloads, MCP client and server, MCP OAuth, and outbound PostgreSQL | ❌ | ❌ |
| `omnisdk` | Provider and authentication traffic, HTTPS proxies, and other transport owners identified in the audit | ❌ | ❌ |
| `psql-wire` | Inbound PostgreSQL TLS and plaintext rejection | ❌ | ❌ |
| `provider-registry` | Registry HTTPS and provider document signing, tracked separately | ❌ | ❌ |
| `stackql` MCP reverse proxy | Client to reverse proxy, and reverse proxy to upstream where TLS is used | ❌ | ❌ |
| stackql.io website | Browser to Cloudflare, and Cloudflare to origin where applicable | ❌ | ❌ |
| stackqlstudios.io website | Browser to Cloudflare, and Cloudflare to origin where applicable | ❌ | ❌ |
| Dashboard frontends | Browser to Cloudflare, and Cloudflare to origin where applicable | ❌ | ❌ |
| Dashboard backends | Client to VM-based PostgreSQL | ❌ | ❌ |

Track each deployed TLS hop separately in the evidence log. Record the component that terminates TLS and who controls its policy, including any load balancer, reverse proxy, or API gateway.
