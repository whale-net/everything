# LeafLab agent and export login client (owner applies)

> Read this to turn agent and export access on in dev or prod. **Owner applies.**
> Nothing here has been applied; the argok8s change below is not in argok8s.

Agent and export grants must use a Keycloak login client separate from
`leaflab-ui` that `leaflab-api` does not let write. Until it exists, releases
with that rule keep agent and export access unavailable.

## The client

| | dev | prod |
|---|---|---|
| Client ID | `leaflab-agent-dev` | `leaflab-agent-prod` |
| Type | confidential, authorization code with PKCE (S256) only; no service account | same |
| Redirect URI | `https://dev-ui.leaflab.whalenet.dev/agents/consent/callback` | `https://leaflab.whalenet.app/agents/consent/callback` |
| Audience mapper (access token) | `leaflab-api-dev` | `leaflab-api-prod` |
| Scopes | `offline_access` (a default optional client scope) plus the realm defaults | same |
| In `GRPC_WRITE_CLIENT_IDS` | **no** | **no** |

This one redirect URI serves both agent and export grants. An agent's own
redirect URI registers with `leaflab-ui`'s `/register`, not with Keycloak.

## The patch

It changes four files in argok8s, and was checked against `origin/main` at
`fe542a4` (`git apply --check`, `tofu validate`).

- `opentofu/keycloak/{dev,prod}/main.tf`: adds the client and its audience
  mapper, points the `shared/delegated-grant` OpenBao secret at it (same
  encryption key), and removes the consent callback from `leaflab-ui`.
- `{dev,prod}/values.yaml`: sets the variables below.

| App | Variable | Value |
|-----|----------|-------|
| `leaflab-api` | `GRPC_GRANT_CLIENT_ID` | `leaflab-agent-{env}` |
| `leaflab-mcp` | `UI_OIDC_CLIENT_ID` | `leaflab-ui-{env}` |
| `leaflab-ui` (dev only; prod has it) | `GRPC_OIDC_CLIENT_ID` | `leaflab-api-dev` |
| `leaflab-ui`, `leaflab-mcp` | `GRANT_OIDC_CLIENT_ID`, `GRANT_OIDC_CLIENT_SECRET` | unchanged in values: read from the `leaflab-grant` secret, which the OpenTofu change repoints |

## Apply

Do dev first, verify, then prod. To apply one environment at a time, make one
PR per environment and include only that environment's two files
(`git apply --include='leaflab/leaflab-leaflab/opentofu/keycloak/dev/*' --include='leaflab/leaflab-leaflab/dev/*'`).

1. In an argok8s checkout, on a new branch from `main`, save the patch below as
   `leaflab-agent-client.patch` and run `git apply leaflab-agent-client.patch`
   (with the `--include` flags above for one environment).
2. Open a PR. In the Atlantis plan expect, per environment: 2 resources added
   (client, mapper) and 2 changed (`ui` client redirect URIs, `grant` secret).
   Anything destroyed or replaced means stop.
3. Comment `atlantis apply` for the Keycloak project, **before** merging.
4. Refresh the Kubernetes secret, which otherwise lags by up to an hour:
   `kubectl -n leaf-lab-dev annotate externalsecret leaflab-grant force-sync=$(date +%s) --overwrite`
5. Merge the PR. ArgoCD applies the values.
6. Restart both apps so they read the new secret:
   `kubectl -n leaf-lab-dev rollout restart deployment` for the `leaflab-ui`
   and `leaflab-mcp` deployments.

For prod use namespace `leaf-lab-prod`. The new variables are ignored by
releases that predate them, and the client is not a write client on any
release, so this can be applied before or after the code release.

Grants consented before the change belong to `leaflab-ui` and stop working.
Each user consents again by connecting their agent. A user who only exports
from notebooks can open `https://<ui host>/authorize` while signed in: it runs
consent, then shows an error for the missing OAuth parameters, which is expected.

## Verify (dev)

These need a `leaflab-dev` release that includes the separate-client rule.

1. **Client.** In Keycloak, `leaflab-agent-dev` exists with the settings above,
   and `leaflab-ui-dev` no longer lists the consent callback.
2. **Configured.** The `leaflab-ui` and `leaflab-mcp` logs have no
   `access disabled` warning, and `leaflab-api` started (it refuses to
   start if the grant client is also a write client).
3. **Agent reads.** Connect an agent to `https://dev-mcp.leaflab.whalenet.dev`
   (see [mcp/README.md](mcp/README.md)). `find_sensors` returns data,
   and Keycloak shows your offline session under `leaflab-agent-dev`.
4. **Export.** `GET /api/v1/export` with a notebook credential succeeds (see
   [EXPORT.md](EXPORT.md)).
5. **Writes refused.** Get a token from the new client by hand, using your own
   (ideally admin) account. Sign in to the dev web UI first.

   ```bash
   VERIFIER=$(openssl rand -hex 32)
   CHALLENGE=$(printf %s "$VERIFIER" | openssl dgst -sha256 -binary | basenc --base64url | tr -d =)
   REDIRECT=https://dev-ui.leaflab.whalenet.dev/agents/consent/callback
   KC=https://auth.whalenet.dev/realms/whalenet/protocol/openid-connect
   echo "$KC/auth?client_id=leaflab-agent-dev&response_type=code&redirect_uri=$REDIRECT&code_challenge=$CHALLENGE&code_challenge_method=S256"
   ```

   Open the printed URL. The callback page reports an expired consent link; copy
   the `code` parameter from the address bar. Then, within a minute:

   ```bash
   read -r CODE; read -rs SECRET   # paste the code, then the client secret
   TOKEN=$(curl -s "$KC/token" -d grant_type=authorization_code -d client_id=leaflab-agent-dev \
     -d client_secret="$SECRET" -d code="$CODE" -d redirect_uri="$REDIRECT" \
     -d code_verifier="$VERIFIER" | jq -r .access_token)
   grpcurl -rpc-header "authorization: Bearer $TOKEN" -d '{}' dev-api.leaflab.whalenet.dev:443 leaflab.api.v1.LeafLabAPI/PushDeviceConfig
   ```

   Expected: `PermissionDenied`. `Unauthenticated` means the token or its
   audience is wrong, so the check proved nothing. The same token on
   `leaflab.api.v1.LeafLabAPI/ListBoards` succeeds.

## Patch

```diff
diff --git a/leaflab/leaflab-leaflab/dev/values.yaml b/leaflab/leaflab-leaflab/dev/values.yaml
index 40e6a1c..3a7bd13 100644
--- a/leaflab/leaflab-leaflab/dev/values.yaml
+++ b/leaflab/leaflab-leaflab/dev/values.yaml
@@ -72,2 +72,4 @@ apps:
       GRPC_WRITE_CLIENT_IDS: "leaflab-ui-dev,leaflab-firmware-publisher-dev"
+      # Agent/export login client: never add it to the list above.
+      GRPC_GRANT_CLIENT_ID: "leaflab-agent-dev"
 
@@ -179,2 +181,5 @@ apps:
       OIDC_CLIENT_ID: "leaflab-ui-dev"
+      # Audience of the token GET /api/v1/export exchanges for; defaults to
+      # the grant client's own ID, which the token does not name.
+      GRPC_OIDC_CLIENT_ID: "leaflab-api-dev"
       OIDC_REDIRECT_URI: "https://dev-ui.leaflab.whalenet.dev/auth/callback"
@@ -237,2 +242,4 @@ apps:
       OIDC_ISSUER: "https://auth.whalenet.dev/realms/whalenet"
+      # leaflab-ui's client; the grant client must differ from it.
+      UI_OIDC_CLIENT_ID: "leaflab-ui-dev"
       GRANT_REDIRECT_URI: "https://dev-ui.leaflab.whalenet.dev/agents/consent/callback"
diff --git a/leaflab/leaflab-leaflab/opentofu/keycloak/dev/main.tf b/leaflab/leaflab-leaflab/opentofu/keycloak/dev/main.tf
index 24eb6aa..3784277 100644
--- a/leaflab/leaflab-leaflab/opentofu/keycloak/dev/main.tf
+++ b/leaflab/leaflab-leaflab/opentofu/keycloak/dev/main.tf
@@ -106,3 +106,2 @@ resource "keycloak_openid_client" "ui" {
     "https://dev-ui.leaflab.whalenet.dev/auth/callback",
-    "https://dev-ui.leaflab.whalenet.dev/agents/consent/callback",
   ]
@@ -230,4 +229,31 @@ resource "vault_kv_secret_v2" "registry_reader" {
 
+# --- Agent and export grant login client -------------------------------
+# Separate from leaflab-ui-dev so grant tokens can never write: keep it out of
+# leaflab-api's GRPC_WRITE_CLIENT_IDS and name it in GRPC_GRANT_CLIENT_ID.
+resource "keycloak_openid_client" "agent" {
+  realm_id    = data.keycloak_realm.whalenet.id
+  client_id   = "leaflab-agent-dev"
+  name        = "LeafLab agent and export grants (Development)"
+  access_type = "CONFIDENTIAL"
+
+  standard_flow_enabled        = true
+  implicit_flow_enabled        = false
+  direct_access_grants_enabled = false
+  service_accounts_enabled     = false
+  pkce_code_challenge_method   = "S256"
+
+  # MCP clients' own redirect URIs register with leaflab-ui, not here.
+  valid_redirect_uris = ["https://dev-ui.leaflab.whalenet.dev/agents/consent/callback"]
+}
+
+resource "keycloak_openid_audience_protocol_mapper" "agent_api_audience" {
+  realm_id  = data.keycloak_realm.whalenet.id
+  client_id = keycloak_openid_client.agent.id
+
+  name                     = "${keycloak_openid_client.api.client_id}-audience"
+  included_client_audience = keycloak_openid_client.api.client_id
+  add_to_id_token          = false
+}
+
 # --- MCP delegated grant (grantflow) -----------------------------------
-# Reuses leaflab-ui-dev with /agents/consent/callback in valid_redirect_uris.
 # GRANT_ENCRYPTION_KEY must be byte-identical on leaflab-ui and leaflab-mcp.
@@ -242,4 +268,4 @@ resource "vault_kv_secret_v2" "grant" {
   data_json = jsonencode({
-    client_id      = keycloak_openid_client.ui.client_id
-    client_secret  = keycloak_openid_client.ui.client_secret
+    client_id      = keycloak_openid_client.agent.client_id
+    client_secret  = keycloak_openid_client.agent.client_secret
     encryption_key = random_id.grant_encryption_key.hex
diff --git a/leaflab/leaflab-leaflab/opentofu/keycloak/prod/main.tf b/leaflab/leaflab-leaflab/opentofu/keycloak/prod/main.tf
index 9e89578..9cee4c5 100644
--- a/leaflab/leaflab-leaflab/opentofu/keycloak/prod/main.tf
+++ b/leaflab/leaflab-leaflab/opentofu/keycloak/prod/main.tf
@@ -100,3 +100,2 @@ resource "keycloak_openid_client" "ui" {
     "https://leaflab.whalenet.app/auth/callback",
-    "https://leaflab.whalenet.app/agents/consent/callback",
   ]
@@ -223,4 +222,31 @@ resource "vault_kv_secret_v2" "firmware_publisher" {
 
+# --- Agent and export grant login client -------------------------------
+# Separate from leaflab-ui-prod so grant tokens can never write: keep it out of
+# leaflab-api's GRPC_WRITE_CLIENT_IDS and name it in GRPC_GRANT_CLIENT_ID.
+resource "keycloak_openid_client" "agent" {
+  realm_id    = data.keycloak_realm.whalenet.id
+  client_id   = "leaflab-agent-prod"
+  name        = "LeafLab agent and export grants (Production)"
+  access_type = "CONFIDENTIAL"
+
+  standard_flow_enabled        = true
+  implicit_flow_enabled        = false
+  direct_access_grants_enabled = false
+  service_accounts_enabled     = false
+  pkce_code_challenge_method   = "S256"
+
+  # MCP clients' own redirect URIs register with leaflab-ui, not here.
+  valid_redirect_uris = ["https://leaflab.whalenet.app/agents/consent/callback"]
+}
+
+resource "keycloak_openid_audience_protocol_mapper" "agent_api_audience" {
+  realm_id  = data.keycloak_realm.whalenet.id
+  client_id = keycloak_openid_client.agent.id
+
+  name                     = "${keycloak_openid_client.api.client_id}-audience"
+  included_client_audience = keycloak_openid_client.api.client_id
+  add_to_id_token          = false
+}
+
 # --- MCP delegated grant (grantflow) -----------------------------------
-# Reuses leaflab-ui-prod with /agents/consent/callback in valid_redirect_uris.
 # GRANT_ENCRYPTION_KEY must be byte-identical on leaflab-ui and leaflab-mcp.
@@ -235,4 +261,4 @@ resource "vault_kv_secret_v2" "grant" {
   data_json = jsonencode({
-    client_id      = keycloak_openid_client.ui.client_id
-    client_secret  = keycloak_openid_client.ui.client_secret
+    client_id      = keycloak_openid_client.agent.client_id
+    client_secret  = keycloak_openid_client.agent.client_secret
     encryption_key = random_id.grant_encryption_key.hex
diff --git a/leaflab/leaflab-leaflab/prod/values.yaml b/leaflab/leaflab-leaflab/prod/values.yaml
index f3f9f4a..cf8086f 100644
--- a/leaflab/leaflab-leaflab/prod/values.yaml
+++ b/leaflab/leaflab-leaflab/prod/values.yaml
@@ -72,2 +72,4 @@ apps:
       GRPC_WRITE_CLIENT_IDS: "leaflab-ui-prod,leaflab-firmware-publisher-prod"
+      # Agent/export login client: never add it to the list above.
+      GRPC_GRANT_CLIENT_ID: "leaflab-agent-prod"
 
@@ -240,2 +242,4 @@ apps:
       OIDC_ISSUER: "https://auth.whalenet.dev/realms/whalenet"
+      # leaflab-ui's client; the grant client must differ from it.
+      UI_OIDC_CLIENT_ID: "leaflab-ui-prod"
       GRANT_REDIRECT_URI: "https://leaflab.whalenet.app/agents/consent/callback"
```
