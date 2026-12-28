# Running stackql

## Local development

Run `stackql exec 'SELECT whoami(), groups()' --local-reader` or
`stackql mcp --local-reader`. The latter uses stdio and exposes only the select tool.
The OS principal is `os-<effective UID or SID>`. The private file
`<approot>/local-reader/policy.json` grants SQL reads only. No provider operation or write
is initially granted. The flag refuses conflicting caller settings and network transports.
Keep the application root private. Invalid local policy blocks new statements.

## Server

Build the existing [non-root image](../mcpb/oci/Dockerfile) with the target Linux binary.
Use the chart in this directory with a pinned image digest, a CSI storage class supporting
ReadWriteOncePod and a Secret holding `tls.crt`, `tls.key` and `access.json`. The certificate needs
the service DNS name. Mount the entire Secret so policy rotation is visible.
Use a fresh application volume or restore an offline backup. Never mount a developer home.
One process listens on internal ports 5432 and 8443. The MCP endpoint is `/`.

Render from the repository root with `helm template stackql packaging/server -f values-site.yaml`
using the image, storageClass and secretName values.
Use the rendered manifest for change review. Set the service DNS name in clients and require
full server certificate verification. Both protocols require a certificate from the client CA.
A minimal access.json takes this form.

```json
{
  "type":"mtls", "issuer":"workloads", "certificate_identity":"uri_san",
  "client_ca_pem":"<PEM-encoded client CA>", "enforce_session_deadline":true,
  "directory":{"groups":["readers"],"principals":[
    {"id":"reader","groups":["readers"],"attributes":{"tenant":"demo"},
     "identities":[{"issuer":"workloads","subject":"spiffe://example.org/reader"}]}]},
  "rules":[{"subject":"group:readers","resource":"host/sql/read","action":"execute"}]
}
```

Use `--governance.config` with the JSON representation of the governance map in values.yaml.
Host, tenant and principal limits apply independently to active statement execution, bind
workers and HTTP attempts within one factory. Queue bounds pending reservations. Provider
limits concurrent attempts per resolved quota domain. ProviderInterval spaces their starts.
Requests and timeout apply per call. Bytes accounts for charged replay data and planning
estimates. The pod memory limit also covers other allocations. Protect names additional fields
for output masking. Avoid sending secrets as SQL text or relying on column names to sanitise
arbitrary string values. Use the [permission guide](../../docs/access_management.md) for grants.

Set collector to the HTTPS base URL of an OTLP/HTTP receiver. The equivalent CLI setting
is `--otel.config` with the `statement_collector` field. The statement exporter emits duration,
span, log and audit metadata without SQL or result bodies. Outcomes distinguish execution failures, end of stream and early closure. The exporter is best effort and bounded to two seconds per statement.
MCP additionally writes a rotating audit file under `/state/audit`. Restrict volume access and
forward records to a separately controlled, retention-locked sink.

## Hardened profile

Layer hardened.yaml over values.yaml in a dedicated namespace enforcing Restricted Pod Security.
Set clientNamespace and label allowed clients `stackql-client=true`. Set collectorNamespace and
label the collector `stackql-collector=true`. Use HTTPS on port 4318. Set secretProviderClass to
the managed CSI provider exposing the same three files to UID 10001. Require provider-managed
volume encryption and independently verify the actual volume key. Apply on a network policy
enforcing cluster. The supplied policy permits DNS and collector egress only. Review additional
provider egress individually. No Kubernetes API token or role binding is needed.
Verify the image with the signed-image workflow and the repository variable SERVER_PUBLIC_KEY.
Require a signed SPDX JSON attestation for the same digest. Verify namespace admission, blocked
traffic, encrypted volume metadata and audit retention separately on the destination cluster.

## Sandbox expiry

Use a dedicated tenant, state and collection with the same unique name. Set both directory
attributes `tenant` and `sandbox` to that name. In the access file set `sandboxes.<name>.expires`
to an RFC 3339 deadline, `requests` to a positive per-call attempt budget, `protect` to additional
field names and `allow` to exact resource/action pairs. The sandbox intersects the base grants.
Use provider-native credentials scoped to the same resources. Do not grant arbitrary direct
mutation or file access. Only ledger-managed resources are reclaimed.

Schedule `python3 packaging/sandbox/reap.py lab --binary /usr/local/bin/stackql --approot /state --policy /credentials/access.json --operator /operator/cleanup.json`
once per minute on a trusted host with the same state, registry and default latch directory.
Use a separate local_os policy with a sole operator mapped to the same tenant and no sandbox
attribute. Grant `execute` on `host/sql/delete` and `host/iac/destroy`, `destroy` on `collection/lab`
and the required credential and delete operations. Protect this file and the registry from
sandbox writers. Keep expiry definitions until cleanup has succeeded. Never reuse a sandbox name.
On failure inspect the journal and reconcile uncertainty. The Helm chart does not install a scheduler.

## Upgrade and rollback

Drain and stop all writers before changing the latch location or binary. Snapshot the entire
application volume, including journals, ledger, outstanding transactions and the previous lock
registry. Resolve pending effects before enabling writers. Keep the same application root,
tenant IDs and collection names. Existing state files stay in place. New shared leases default
to the locks subdirectory of the application root. Set latchDir consistently for every writer.
Mixing older in-ledger writers with a separate lease directory is unsupported.
Start one replica, verify both identities, read and deny probes and restart persistence.
For rollback drain again and reconcile remote changes before restoring the previous version
and a consistent snapshot. Restoring files cannot undo remote effects.
