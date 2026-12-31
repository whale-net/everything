# Deploying the App Registry — setup checklist

What to create, where, and in what order, to run `app-registry-api` with real
authentication and let CI talk to it.

Companion to [`libs/go/grpcauth/KEYCLOAK.md`](../../libs/go/grpcauth/KEYCLOAK.md),
which is the *how* — click-by-click Keycloak configuration and the gotchas.
This document is the *what for this service*: the exact objects, names, and
secrets.

> **Status: AR-3d.** The role model, `PromotionRegistry`, its CLI commands, and
> `promote.yml` are all merged. Promoter clients (marked ⏳ below) are safe to
> create now and are load-bearing the moment `promote.yml` runs against a
> `oidc`-mode server. See [PLAN-HISTORY.md](PLAN-HISTORY.md)'s "AR-3d" section.

---

## Order of operations

Each step assumes the previous one. Step 4 is the one that changes behaviour;
everything before it is inert.

1. [Keycloak objects](#1-keycloak-objects)
2. [Verify a token by hand](#2-verify-a-token-by-hand) ← before touching the deployment
3. [Server configuration](#3-server-configuration)
4. [CI credentials](#4-ci-credentials)
5. [Turn CI recording on](#5-turn-ci-recording-on)
6. [Promote via `promote.yml`](#6-promote-via-promoteyml)

---

## 1. Keycloak objects

Create these in one realm. The realm URL (`https://<host>/realms/<realm>`) is
your issuer. Follow
[KEYCLOAK.md §3–4](../../libs/go/grpcauth/KEYCLOAK.md#3-create-the-api-client-the-audience)
for the console steps — in particular the **audience mapper**, without which
every call returns `Unauthenticated`.

### Clients

| Client ID | Purpose | Config | Needed |
|---|---|---|---|
| `app-registry-api` | Names the audience. Never obtains a token. | Client authentication **On**, **all** flows unchecked, no roles | **now** |
| `app-registry-builder-dev` / `app-registry-builder-prod` | CI recording (`ReconcileApps`, `RecordBuild`, `RecordArtifact`) | Confidential, **Service accounts roles** only, both assigned the single `app-registry-builder` realm role, audience mapper → `app-registry-api` | **now** |
| `app-registry-firmware-publisher-dev` / `-prod` | CI firmware publishing (`RecordFirmwareArtifact` plus `RequestBlobUpload`/`CommitBlobUpload`; cannot record other kinds, `RecordBuild` or promote) | Confidential, **Service accounts roles** only, assigned the single `app-registry-firmware-publisher` realm role, audience mapper → `app-registry-api`, short-lived tokens | **now** |

> **Builder clients are environment-scoped, like the promoter clients below**
> (issue #539). `release.yml`'s recording steps set
> `GRPC_AUTH_CLIENT_ID: app-registry-builder-${{ vars.APP_REGISTRY_BUILDER_ENV || 'dev' }}`
> — `APP_REGISTRY_BUILDER_ENV` is a repository variable selecting which
> builder identity CI authenticates as. Only `dev` is wired up in CI today
> (hence the fallback); set the repository variable and provision the
> matching realm role/client before pointing `APP_REGISTRY_ADDRESS` at a prod
> registry.
| `app-registry-admin` | `EnvironmentRegistry`, `SetAppStatus` | Same shape, realm role `app-registry-admin` | **now** |
| `app-registry-promoter-dev` | Promote to `dev` (via `promote.yml`) | Same shape, realm role `app-registry-promoter-dev` | **now** — needed before `promote.yml` can run against `dev` |
| `app-registry-promoter-stage` | Promote to `stage` (via `promote.yml`) | Same shape, realm role `app-registry-promoter-stage` | **now** — needed before `promote.yml` can run against `stage` |
| `app-registry-promoter-prod` | Promote to `prod` (via `promote.yml`) | Same shape, realm role `app-registry-promoter-prod` | **now** — needed before `promote.yml` can run against `prod` |
| `app-registry-worker` | The writeback worker's own calls back into the API (`GetEnvironmentState`) | Confidential, **Service accounts roles** only, audience mapper → `app-registry-api`. **No realm role** — those reads only require an authenticated caller | **now, if you run the worker** |
| `app-registry-ui` | The admin UI (FR-47/48/49) — the only client a human logs into interactively | Confidential, **Standard flow (authorization code)** checked, **Direct access grants** and **Service accounts roles** unchecked, redirect URIs below, two protocol mappers below | **now, if you deploy the UI** |
| `app-registry-mcp-dev` / `-prod` | The MCP server (`//tools/app_registry/mcp`): Claude Code logs the human in and the MCP forwards that token to the API | Public, **Standard flow** + PKCE only, redirect `http://localhost:8766/callback`, two audience mappers below | **only if you deploy the MCP** |

#### The interactive UI client (`app-registry-ui`)

Unlike every other client in this table, `app-registry-ui` is not a machine
identity — it's the client a human's browser authenticates through. Create it
separately from the audience client (`app-registry-api`) and the
service-account clients above:

1. **Clients** → **Create client** → Client ID `app-registry-ui` → Next
2. **Client authentication**: **On** (confidential — the UI's backend holds
   the secret, exchanges the code server-side, and never exposes it to the
   browser)
3. Authentication flow: check **Standard flow** only. Uncheck **Direct access
   grants** and **Service accounts roles** — this client logs a human in via
   the browser redirect and does nothing else.
4. **Valid redirect URIs** — one entry per deployment that runs the UI:
   - Local/Tilt: `http://localhost:8000/*` (the UI's default `PORT` is
     `8000`; see [ENV.md](ENV.md) "UI (`app-registry-ui`)")
   - Each deployed environment: `https://<ui-ingress-host>/*` for that
     environment (e.g. `https://dev-app-registry-ui.whalenet.dev/*` for
     `dev`, and the equivalent for `stage`/`prod`) — match the actual
     `ingress_host` set in that environment's values override, not a
     placeholder
5. **Save**, then copy the **Client secret** from the **Credentials** tab —
   this is `OIDC_CLIENT_SECRET` (see ENV.md)

**Two protocol mappers, both required** — **Client scopes** tab → the
`app-registry-ui-dedicated` scope → **Add mapper** → **By configuration**:

1. **Audience mapper** — same reason and same shape as every other client in
   this file (KEYCLOAK.md §3–4): the UI forwards the logged-in user's own
   access token to `app-registry-api` over gRPC (`libs/go/grpcauth`), and
   `grpcauth`'s verifier checks `aud == GRPC_OIDC_CLIENT_ID` (i.e.
   `app-registry-api`). Configure:
   - Mapper type: **Audience**
   - **Included Client Audience**: `app-registry-api`
   - **Add to access token**: **On**
   - **Failure mode if omitted**: every gRPC call the UI forwards on the
     user's behalf comes back `Unauthenticated`, and the UI is dead on
     arrival — no page that reads registry data will render.
2. **Realm roles mapper, "Add to ID token" enabled** — this is the one gotcha
   specific to this client and not covered by KEYCLOAK.md, because
   `libs/go/htmxauth` (unlike `grpcauth`) reads role claims from the **ID
   token**, not the access token. `SetUserInfo` (`libs/go/htmxauth/auth.go`,
   `db_session.go`) calls `idToken.Claims(&claims)` and then
   `parseRealmRoles` extracts `realm_access.roles` from *that* claim set.
   Keycloak's built-in "realm roles" mapper (from the `roles` client scope)
   defaults to **access token only** — it does not add `realm_access` to the
   ID token unless you turn that on explicitly. Configure:
   - Mapper type: **User Realm Role** (or edit the built-in `realm roles`
     mapper already present in the `roles` client scope, if `app-registry-ui`
     has that scope assigned)
   - **Multivalued**: On
   - **Token Claim Name**: `realm_access.roles`
   - **Add to ID token**: **On**
   - **Add to access token**: leave as-is (not required for this client —
     the UI never presents its own access token to anything that checks
     roles; it forwards the *user's* token, and role checks happen server-side
     in `app-registry-api`)
   - **Failure mode if omitted**: `realm_access` is simply absent from the ID
     token. `parseRealmRoles` returns `(nil, nil)` — not an error — so every
     signed-in principal silently resolves to zero roles. No error, no log
     line by default; every role-gated control in the UI just disappears as
     if the user held no roles at all (see `auth.go`'s doc comment on
     `parseRealmRoles`).

#### The MCP client (`app-registry-mcp-<env>`)

Claude Code does the OAuth login itself (authorization code + PKCE against
the realm); the MCP never holds a secret. The MCP advertises the realm as its
authorization server via RFC 9728 metadata at
`<MCP_PUBLIC_URL>/.well-known/oauth-protected-resource` (`OIDC_ISSUER`, see
[ENV.md](ENV.md) "MCP"), and `.mcp.json` pins
`oauth.clientId: app-registry-mcp-<env>`, `oauth.callbackPort: 8766`.

One client per environment (`app-registry-mcp-dev`, `app-registry-mcp-prod`),
matching the API's own `app-registry-api-<env>` clients: dev and prod share the
`whalenet` realm, so a single MCP client would mint tokens both APIs accept.

The MCP forwards the caller's token unchanged, so that one token must pass
two audience checks: the MCP's own verifier (`aud` contains `OIDC_CLIENT_ID`
= `app-registry-mcp-<env>`) and `app-registry-api`'s `grpcauth` verifier (`aud`
contains `GRPC_OIDC_CLIENT_ID` = `app-registry-api-<env>`). Both are satisfied by
audience mappers, so **no server change is needed**: `grpcauth` never gates
on `azp`, and roles still come from `realm_access.roles` exactly as for a UI
or CLI caller.

Steps (realm `whalenet`, once per environment; in argok8s these belong in
`app-registry/opentofu/keycloak/<env>/main.tf` beside `app-registry-cli-<env>`):

1. **Clients** → **Create client** → Client ID `app-registry-mcp-<env>` → Next
2. **Client authentication**: **Off** (public — Claude Code runs on the
   user's machine and cannot keep a secret)
3. Authentication flow: check **Standard flow** only. Uncheck **Direct
   access grants**, **Implicit flow**, **OAuth 2.0 Device Authorization
   Grant** and (greyed out for public clients) **Service accounts roles**.
4. **Valid redirect URIs**: `http://localhost:8766/callback` — Claude Code's
   loopback listener, pinned by `oauth.callbackPort` in `.mcp.json` (8765 is
   already used by `media-upload-claude-code`). **Web origins**: leave empty.
5. **Save**, then **Advanced** tab → **Advanced settings** → **Proof Key for
   Code Exchange Code Challenge Method**: `S256` → **Save**.
6. **Client scopes** tab → confirm the default `roles` scope is assigned
   (it puts `realm_access.roles` into the access token, which is where
   `grpcauth` reads roles).
7. **Client scopes** tab → `app-registry-mcp-<env>-dedicated` → **Add mapper** →
   **By configuration** → **Audience**, twice:
   - Name `aud-app-registry-mcp`, **Included Client Audience**
     `app-registry-mcp-<env>`, **Add to access token** On.
     *Failure mode if omitted:* the MCP itself answers every request `401`
     (`invalid_token`); no tool call ever reaches the registry.
   - Name `aud-app-registry-api`, **Included Client Audience**
     `app-registry-api-<env>`, **Add to access token** On.
     *Failure mode if omitted:* the MCP accepts the token but every tool call
     comes back `Unauthenticated` from `app-registry-api` (`whoami` included).
8. No realm role on the client: the MCP acts only as the logged-in human, so
   what a caller can do is exactly the roles assigned to that human (see
   "Humans" below). A caller lacking e.g. `app-registry-promoter-prod` gets
   the same `PermissionDenied` through the MCP as through the UI.

Check a token by hand after login: decode it and confirm
`"aud": ["app-registry-mcp-<env>", "app-registry-api-<env>"]`, `"azp": "app-registry-mcp-<env>"`
and the expected `realm_access.roles`.

Each MCP deployment also needs `OIDC_ISSUER=https://<keycloak>/realms/whalenet`,
`OIDC_CLIENT_ID=app-registry-mcp-<env>` and `MCP_PUBLIC_URL` set to its ingress URL
(ENV.md "MCP") — without `MCP_PUBLIC_URL`, Claude Code cannot discover the
realm and the OAuth login never starts.

### Realm roles

Create all six as **realm** roles, not client roles — `grpcauth` reads
`realm_access.roles` and never looks at `resource_access`. Names must match
`tools/app_registry/server/auth/auth.go` character for character:
```
app-registry-firmware-publisher
app-registry-builder
app-registry-promoter-dev
app-registry-promoter-stage
app-registry-promoter-prod
app-registry-admin
```

The `app-registry-worker` client deliberately gets **no** realm role: it only
reads (`GetEnvironmentState`), and the read RPCs require an authenticated
caller rather than a specific role. Give it a role only if you later have it
write.

**Roles are flat — no role implies another.** `app-registry-admin` does *not*
grant builder. A principal that needs to both record and administer holds both
roles. This is deliberate and pinned by a test.

### Humans

All five realm roles above are assignable to **human users**, not only to the
service-account clients in the table above — a human logging in through the
`app-registry-ui` client (above) needs one or more of them to see anything
past read-only pages. Assignment mechanics are the same for a human as for a
service account (KEYCLOAK.md §5):

- **One person:** Users → select user → **Role mapping** tab → **Assign
  role** → filter dropdown to **Filter by realm roles** (easy to miss; it
  defaults to client roles, which `grpcauth`/`htmxauth` both ignore) → tick
  the role(s) → **Assign**.
- **A team (preferred):** assign roles via a **group** instead of to
  individuals — e.g. a `registry-admins` group holding `app-registry-admin`,
  or `prod-promoters` holding `app-registry-promoter-prod`. Membership then
  becomes the thing you audit and change, not a role edit per person.

**Full-access humans use the `app-registry-admin-group` + composite bundle
role**, provisioned in argok8s (whale-net/argok8s#45) rather than by hand:

- `app-registry-admin-bundle` is a **composite realm role** wrapping
  `app-registry-admin` + `app-registry-promoter-dev` +
  `app-registry-promoter-prod` — a human holding it gets full admin plus
  promotion rights to every seeded environment in one grant.
- `app-registry-admin-group` is a group with that one composite role mapped
  to it. OpenTofu owns the group and role definitions only; **group
  membership is added by hand in the Keycloak console** — put trusted humans
  in this group rather than assigning `app-registry-admin-bundle` to
  individuals.
- **Keycloak group nesting inherits parent→child, not the reverse** — a
  subgroup's members inherit the parent's roles, the parent does not inherit
  a subgroup's roles. Groups are also single-parent, not a DAG. This is why
  `app-registry-admin-bundle` is a *composite role* bundling several roles
  onto one group, rather than nesting several single-role groups — nesting
  groups can't combine roles the way a composite role can, and it's easy to
  get this backwards from "normal" hierarchy intuition.

Role names must match `tools/app_registry/server/auth/auth.go` **character
for character** — the five names in the block above are copied verbatim from
that file's `Role*` constants. A typo (`App-Registry-Admin`, trailing
whitespace, etc.) creates a role that assigns cleanly in the Keycloak console
but that no server-side check ever matches.

**The promoter role for an environment is derived, not free-standing:** it is
always `app-registry-promoter-<environment_key>`, where `<environment_key>`
is the environment's key in the registry (`dev`, `stage`, `prod`, or any
environment an admin later creates via `EnvironmentRegistry`). This file only
lists `-dev`/`-stage`/`-prod` because those are the three environments seeded
today — **an admin-created environment has no promoter role until one is
created in Keycloak with the matching derived name.** Creating the
environment in the registry does not create its Keycloak role; that's a
separate manual step, and until it's done nobody (human or CI) can promote to
that environment regardless of what other roles they hold.

---

## 2. Verify a token by hand

Do this **before** changing the deployment. It separates a Keycloak
misconfiguration from an application problem, and the two most common
mistakes are both invisible until you look at a decoded token.

```bash
TOKEN=$(curl -s -X POST \
  https://<host>/realms/<realm>/protocol/openid-connect/token \
  -d grant_type=client_credentials \
  -d client_id=app-registry-builder-dev \
  -d client_secret=<secret> | jq -r .access_token)

echo "$TOKEN" | cut -d. -f2 | base64 -d 2>/dev/null | jq '{sub, aud, realm_access}'
```

Expected:

```json
{
  "sub": "…",
  "aud": ["app-registry-api", "account"],
  "realm_access": { "roles": ["app-registry-builder", "default-roles-…"] }
}
```

- `aud` missing `app-registry-api` → the audience mapper is missing. Every call
  will fail. See KEYCLOAK.md §4d.
- The role appears under `resource_access` instead of `realm_access` → you
  created a client role. Re-assign it as a realm role.
- The role is absent from both → it was never assigned to this client's
  service account.

All three of the above surface identically at call time — `rpc error: code =
PermissionDenied desc = requires role "<role>"` — so decoding the token is
what tells you which one you're looking at (see issue #602).

The three promoter clients (`app-registry-promoter-dev/-stage/-prod`) are
provisioned independently, so a fix to one says nothing about the others.
Check all of them in one pass:

```bash
for env in dev stage prod; do
  echo "=== app-registry-promoter-$env ==="
  TOKEN=$(curl -s -X POST \
    https://<host>/realms/<realm>/protocol/openid-connect/token \
    -d grant_type=client_credentials \
    -d client_id=app-registry-promoter-$env \
    -d client_secret=<that environment's secret> | jq -r .access_token)
  echo "$TOKEN" | cut -d. -f2 | base64 -d 2>/dev/null | jq '{realm_access, resource_access}'
done
```

Expect `realm_access.roles` to contain `app-registry-promoter-<env>` for each.

---

## 3. Server configuration

Set on the `app-registry-api` deployment (see [ENV.md](ENV.md)):

| Variable | Value |
|---|---|
| `GRPC_AUTH_MODE` | `oidc` |
| `GRPC_OIDC_ISSUER` | `https://<host>/realms/<realm>` — no trailing slash |
| `GRPC_OIDC_CLIENT_ID` | `app-registry-api` |

> ### ⚠️ `none` mode is wide open
>
> `GRPC_AUTH_MODE` defaults to `none`, and in `none` mode the server injects a
> fake principal holding **every app-registry role**. That is required for Tilt
> and local development to work at all, but it means **a deployed server that
> does not explicitly set `oidc` grants every caller full access, including
> `SetAppStatus`.**
>
> Treat setting `GRPC_AUTH_MODE=oidc` as part of deploying, not as a later
> hardening step.

The server resolves the issuer's discovery and JWKS endpoints **at startup**;
if Keycloak is unreachable then, the process exits. Confirm network policy
allows the pod to reach Keycloak before flipping the mode.

`app-registry-api` is an `external-api`, so it needs an ingress host set per
environment in a values override — no `ingress_host` is baked into the
manifest, deliberately.

### GitHub Actions read credential (optional)

Lets the server show a failed release build's failing job, step and log
tail. Optional: without it the server boots and records releases normally,
and the failure-log read reports the credential as missing. Variables are
in [ENV.md](ENV.md) "GitHub Actions read credential".

1. **Create the App.** GitHub → org Settings → Developer settings → GitHub
   Apps → New GitHub App. Untick Webhook. Under *Repository permissions*
   set **Actions: Read-only** and nothing else (Metadata: Read-only is
   added automatically). Do not reuse the worker's dispatch or writeback
   App — those hold write permissions this server must not have.
2. **Note the App ID** from the App's General page →
   `SERVER_GITHUB_ACTIONS_APP_ID`.
3. **Generate a private key** (General → Private keys → Generate). Keep the
   downloaded `.pem`; it is the only copy.
4. **Install the App** (Install App → the org → *Only select repositories* →
   the repo named by `RELEASE_GITHUB_REPO_OWNER`/`RELEASE_GITHUB_REPO_NAME`,
   default `whale-net/everything`). The installation ID is the number at the
   end of the installation's settings URL
   (`.../settings/installations/<id>`) →
   `SERVER_GITHUB_ACTIONS_APP_INSTALLATION_ID`.
5. **Store the key in OpenBao** (mount `app`) at
   `app-registry/<env>/app-registry-api/github-actions-read`, property
   `private_key`. In argok8s, add an `ExternalSecret` (target
   `app-registry-github-actions-read`, `secretKey: private-key`) to
   `app-registry/app-registry-app-registry/<env>/manual-secrets/openbao-secretstore.yaml`,
   beside the existing ones; the `app-registry-<env>` Bao role must be able
   to read the path.
6. **Deliver it via chart `secretEnv`** on `app-registry-api` in argok8s's
   own `<env>/values.yaml` — the PEM itself never appears in any values file
   or in this repo:

   ```yaml
   apps:
     app-registry-api:
       env:
         SERVER_GITHUB_ACTIONS_APP_ID: "<app id>"
         SERVER_GITHUB_ACTIONS_APP_INSTALLATION_ID: "<installation id>"
       secretEnv:
         - name: SERVER_GITHUB_ACTIONS_APP_PRIVATE_KEY
           secretName: app-registry-github-actions-read
           key: private-key
   ```

   `RELEASE_GITHUB_REPO_OWNER`/`RELEASE_GITHUB_REPO_NAME` default to
   `whale-net`/`everything`; set them only if the release repo differs.
7. **Check it.** On startup the server logs `github actions read credential
   configured` with the owner/repo. A wrong ID or key does not stop the
   server — it shows up only as "credential invalid or expired" on the
   failure-log read. To rotate, generate a new key, update the Secret,
   restart the pod, then delete the old key in GitHub.

---

## 4. CI credentials

> ### Resolved in AR-3d
>
> Earlier versions of this doc warned that `.github/workflows/release.yml` set
> no `GRPC_AUTH_*` variables, so the moment the server ran `oidc` the AR-2c
> recording steps would fail `Unauthenticated` while `continue-on-error` hid
> it — a release staying green while recording silently went stale.
>
> The `Record build and artifact in App Registry` and `Record chart artifacts
> in App Registry` steps now set `GRPC_AUTH_MODE: oidc` and read the builder
> client's credentials from the repository secret/variable named below. Their
> `continue-on-error` and `APP_REGISTRY_CICD_OPT_IN` gating are unchanged —
> recording is still best-effort and still off by default. What changed is
> that when it *is* on, it can now actually authenticate once the server runs
> `oidc`.
>
> `promote.yml` (§5 below) exists as of AR-3d too, reading each environment's
> promoter secret the same way.

These five env vars, and the reconcile/record-build/record-artifact call
shapes themselves, are duplicated across `release.yml`, `ci.yml`, and
`promote.yml`. Rather than keep them in sync by hand, they're wired through
composite actions in `.github/actions/`:

| Action | Wraps |
|---|---|
| `app-registry-auth` | Exports the five `APP_REGISTRY_ADDRESS`/`GRPC_AUTH_*` vars from typed inputs. Used directly by `promote.yml`; used internally by the other three below. |
| `app-registry-reconcile` | `release_helper_go manifest-set` piped into `app-registry apps reconcile`. |
| `app-registry-record-build` | `app-registry builds record`, outputting `build-id`. |
| `app-registry-record-image` | Digest resolution (`docker buildx imagetools inspect`) + `app-registry artifacts record --kind image`. |

Any future workflow that needs to record into the App Registry should call
these instead of re-copying the `env:` block or the bash.

`release_helper_go manifest-set` (and every other `release_helper_go` discovery command) also
accepts a `--fast` flag that statically parses `BUILD.bazel` files instead of shelling out to
`bazel query`/`cquery` — see
[`../../docs/RELEASE_HELPER_FAST_MODE.md`](../../docs/RELEASE_HELPER_FAST_MODE.md).
`app-registry-reconcile`'s `manifest-set` call takes a `fast-mode` input wired to the repo
variable `RELEASE_HELPER_FAST_MODE` (default/unset = off); no other composite action passes it
through today.

**`app-registry-reconcile` runs from `ci.yml`, not `release.yml`.** It's a
`build-release-tools` → `reconcile-app-registry` job pair gated
`if: github.event_name == 'push' && github.ref == 'refs/heads/main'`, so it
only ever fires once per merge to `main`, against that merge's exact tree.
It deliberately does **not** run as part of a release: `release.yml` is a
`workflow_dispatch` that can target any ref, including an old tag for a
hotfix, and `ReconcileApps` treats whatever manifest set it's given as the
complete truth -- reconciling an old commit would flag every app added
since as `MISSING`. See ARCHITECTURE.md "Rejected alternatives" for the
scoped-registration alternative this ruled out.

Client-side variables the CLI reads (see [ENV.md](ENV.md)):

| Variable | Value |
|---|---|
| `GRPC_AUTH_MODE` | `oidc` — must match the server |
| `GRPC_AUTH_TOKEN_URL` | `https://<host>/realms/<realm>/protocol/openid-connect/token` |
| `GRPC_AUTH_CLIENT_ID` | `app-registry-builder-<APP_REGISTRY_BUILDER_ENV, default dev>` (recording) or `app-registry-promoter-<environment>` (promotion) |
| `GRPC_AUTH_CLIENT_SECRET` | that client's secret |

### Where each secret goes

This placement **is** the security control — it is what stops a build job from
promoting. Getting it wrong defeats the entire credential model.

| Secret | Location | Why |
|---|---|---|
| builder client secret (`APP_REGISTRY_BUILDER_CLIENT_SECRET`) | **Repository** secret | Every release job needs it; it grants recording only — wired into `release.yml`'s reconcile/build/artifact recording steps, each a call to one of the `.github/actions/app-registry-*` composite actions (see below) |
| `app-registry-promoter-prod` secret (`APP_REGISTRY_PROMOTER_CLIENT_SECRET`) | **Environment** secret on the `prod` GitHub Environment | Only a job declaring `environment: prod` can read it, and that declaration triggers the environment's required reviewers — `promote.yml` declares `environment: ${{ inputs.environment }}` for exactly this reason |
| `app-registry-promoter-stage` / `-dev` (`APP_REGISTRY_PROMOTER_CLIENT_SECRET`) | Environment secret on the matching Environment, same secret name, different Environment | Same, per environment — the Environment scoping is what selects the right client, not the secret name |
| admin client secret | Not in GitHub | Human-operated; keep it out of CI entirely |

**Never put a promoter secret in a repository secret.** A repository secret is
readable by any workflow, which removes the boundary between building and
promoting — the one property the whole model exists to provide.

Configure **required reviewers** on the `prod` Environment (and `stage` if
desired). That approval, not anything in the registry, is the human gate on
promotion. Create three GitHub Environments named exactly `dev`, `stage`,
`prod` — matching the `environment` keys seeded by AR-3b and the promoter
client names above — each holding its own
`APP_REGISTRY_PROMOTER_CLIENT_SECRET`.

Repository *variables* (not secrets):

| Variable | Value |
|---|---|
| `APP_REGISTRY_ADDRESS` | the API's ingress host:port — **must include the port** (e.g. `dev-app-registry.whalenet.dev:443`); `libs/go/grpcclient`'s TLS auto-detect only fires on `:443` or an `https://` prefix, so a bare hostname dials plaintext against a TLS-only ingress and hangs (issue #539) |
| `APP_REGISTRY_AUTH_TOKEN_URL` | the Keycloak token endpoint, e.g. `https://<host>/realms/<realm>/protocol/openid-connect/token` — same for every client, so it is a variable, not a secret |
| `APP_REGISTRY_CICD_OPT_IN` | `true` to enable recording — see below |
| `APP_REGISTRY_BUILDER_ENV` | which builder client `release.yml` authenticates as: `dev` or `prod`, matching a provisioned `app-registry-builder-<env>` client. Falls back to `dev` when unset — only `dev` is wired up in CI today. |

---

## 5. Turn CI recording on

Set `APP_REGISTRY_CICD_OPT_IN=true` as a repository variable. With it unset —
the default, and how the repo ships — CI makes **no registry calls whatever**,
which is what lets the pipeline that builds and releases the registry run before
the registry exists.

Turn it on only once §4's warning is resolved, or recording will silently no-op.

Verify with a real release: the `Record build and artifact in App Registry` step
should run and succeed, and

```bash
app-registry apps list
```

should show the app. Recording steps are `continue-on-error`, so **check the
step's log rather than the job's status** — a failed recording still shows a
green job.

---

## 6. Promote via `promote.yml`

`.github/workflows/promote.yml` is a `workflow_dispatch` job with inputs
`environment`, `registry_environment`, `action` (`promote`/`rollback`),
`owner_full_name`, `version`, `reason`, `allow_override`, `dry_run`. Its job
declares `environment: ${{ inputs.environment }}`, which is what scopes it to
that GitHub Environment's `APP_REGISTRY_PROMOTER_CLIENT_SECRET` and triggers
that Environment's required reviewers — see §4's secret table. Unlike the
AR-2c recording steps it is **not** `continue-on-error`: a failed promotion
fails the run.

`environment` and `registry_environment` are deliberately two separate
inputs, not one string doing double duty:

- `environment` is the **GitHub Environment name**, whatever this repo's
  Environments actually happen to be called (e.g. `promotion-dev`,
  `promotion-prod`). It only has to match a real GitHub Environment.
- `registry_environment` is the **App Registry environment key** — it drives
  both `GRPC_AUTH_CLIENT_ID: app-registry-promoter-${{
  inputs.registry_environment }}` and the CLI's `--env` flag, and must match
  one of `dev`/`stage`/`prod` per §1's client table, independent of what the
  GitHub Environment is named.

Pick both correctly for the target: e.g. `environment: promotion-prod`,
`registry_environment: prod`. A mismatch (say `registry_environment: dev`
under `environment: promotion-prod`) doesn't bypass anything — it just fails
Keycloak authentication, because that GitHub Environment's secret is the
`prod` client's secret, which does not pair with the `dev` client id.

To promote to `prod`: create the corresponding GitHub Environment (§1's
client table and §4's secret table), configure required reviewers on it, run
the workflow with that `environment` and `registry_environment: prod`, and
approve the run when prompted.

---

## 7. Artifact archive worker credentials (worker-only)

Artifact retention evaluation and approved deletion run only in
`app-registry-worker` through Temporal workflows (`worker/archive/`,
`worker/archivedelete/`). The API server and admin UI read plans/runs,
preserve/unpreserve artifacts, and start the execution workflow, but never
hold a backend delete credential (NFR-1). Do not place any credential below
in GitHub Actions secrets, repository variables, or on the `app-registry-api`,
`app-registry-ui`, or `app-registry-mcp` deployments.

### GHCR (`ARCHIVE_GHCR_TOKEN`)

1. Create or use a dedicated bot account with access to the packages to be
   archived, and mint a static token with `delete:packages` scope (plus
   package read access so the adapter can list versions). Do not use a GitHub
   App installation token — installation tokens cannot delete organization
   packages outside GitHub Actions (issue #996).
2. Store the token in OpenBao and deliver it to `app-registry-worker` via
   chart `secretEnv` as `ARCHIVE_GHCR_TOKEN`:

   ```yaml
   apps:
     app-registry-worker:
       secretEnv:
         - name: ARCHIVE_GHCR_TOKEN
           secretName: app-registry-archive-delete
           key: ghcr-token
   ```

   Optionally set `ARCHIVE_GHCR_API_BASE_URL` (default
   `https://api.github.com`) in `env:` for GitHub Enterprise. When
   `ARCHIVE_GHCR_TOKEN` is unset the GHCR adapter is not registered and GHCR
   candidates fail their run item with a clear configuration error.

### ChartMuseum (`ARCHIVE_CHARTMUSEUM_*`)

Set worker-only `ARCHIVE_CHARTMUSEUM_URL`, `ARCHIVE_CHARTMUSEUM_USER`, and
`ARCHIVE_CHARTMUSEUM_PASS` with delete access to the ChartMuseum repository.
If unset they fall back to the worker's existing `RELEASE_CHART_REPO_URL` /
`RELEASE_CHART_REPO_USER` / `RELEASE_CHART_REPO_PASS`; all three must be
present to register the ChartMuseum adapter. Deliver user/password via chart
`secretEnv`, never literal `env:` values.

### S3/CAS (existing `RELEASE_TOOLS_S3_*` credential)

There are no separate `ARCHIVE_S3_*` variables. S3/CAS deletion uses the
worker's release-tools S3 configuration (`RELEASE_TOOLS_S3_BUCKET`,
`RELEASE_TOOLS_S3_ENDPOINT`, `RELEASE_TOOLS_S3_REGION`,
`RELEASE_TOOLS_S3_ACCESS_KEY`, `RELEASE_TOOLS_S3_SECRET_KEY`) and requires
`s3:DeleteObject` on that bucket. Keep this credential on the worker only.
The adapter checks `artifact_version_blob` and
`firmware_provenance.storage_key` references before deleting and skips shared
blobs, so it never removes a blob still used by another artifact (FR-8).

### Retention policy and daily schedule

Set these on the worker deployment (not the server/UI):

| Variable | Default | Purpose |
|----------|---------|---------|
| `ARCHIVE_LOOKBACK_WEEKS` | `12` | Retention evaluation lookback in weeks. |
| `ARCHIVE_NON_LATEST_GRACE_DAYS` | `7` | Grace window for superseded patches on non-latest minor lines. |
| `ARCHIVE_LATEST_GRACE_DAYS` | `14` | Grace window for superseded patches on the latest minor line. |
| `ARCHIVE_EXCLUDED_KINDS` | *(unset)* | Comma-separated artifact kinds excluded from evaluation. |
| `ARCHIVE_EXCLUDED_APPS` | *(unset)* | Comma-separated app/chart IDs or full names excluded from evaluation. |
| `ARCHIVE_EVALUATION_INTERVAL` | `24h` | Go duration for the daily schedule; invalid values fail worker startup. |

On startup the worker idempotently upserts Temporal schedule
`app-registry-archive-evaluation` (`UpsertSchedule`, overlap policy `SKIP`)
with the retention config embedded in its input and the shared
`app-registry-writeback` task queue. Scheduled runs only load a snapshot,
evaluate policy, and accumulate candidate plans — they never delete backing
storage (FR-9). Manual/backfill evaluation runs use the same
`ArchiveEvaluationWorkflow` with a non-schedule trigger and optional
historical evaluation time. Approved deletions are started from the admin
Archive Queue (`/archive-queue`, `app-registry-admin` gated) via
`ExecuteArchivePlan`, which rejects a new request with `AlreadyExists` while
`app-registry-archive-execution` is active (FR-15) and starts the pure
Temporal fan-out workflow (`app-registry-archive-resource-*` children) on the
same task queue. Restart the worker after changing retention or schedule
settings.

### Legacy `cleanup-releases.yml` CI workflow

`.github/workflows/cleanup-releases.yml` is retired: it has no delete path,
no repository-write permissions, and only prints a pointer to the Temporal
archive queue and the admin Archive Queue. Do not re-add CI-driven
`cleanup-releases` deletion; the `release_helper_go cleanup-releases` command
remains available for manual/offline operations only.

---

## Not settled yet

- **`allowed_principals`** — ARCHITECTURE.md describes a per-environment
  narrowing beyond the role check. It lands alongside `EnvironmentRegistry`
  admin tooling and may add a second condition the prod promoter must
  satisfy.
- **GitHub Actions OIDC** was considered and rejected for now in favour of
  Keycloak service accounts — see PLAN-HISTORY.md → AR-3 → "Credential
  model". Worth revisiting for secretless CI once this is proven.

## Related

- [`libs/go/grpcauth/KEYCLOAK.md`](../../libs/go/grpcauth/KEYCLOAK.md) — Keycloak configuration, step by step, and the reusable pattern
- [ENV.md](ENV.md) — every environment variable for the server, CLI, and migration
- [ARCHITECTURE.md](ARCHITECTURE.md) — the authorization model and why it splits where it does
- [PLAN-HISTORY.md](PLAN-HISTORY.md) — as-built phase status
- [PRODUCT.md](PRODUCT.md) — what is still to come
- [TESTING.md](TESTING.md) — running the registry locally in Tilt

## Firmware release: REQUIRED SETUP (unverified)

`.github/workflows/release-firmware.yml` signs in a protected Environment,
then uploads and records. None of the names below exist until created, and
live behaviour (approval gate, real signing, registry calls) is **unverified**;
only YAML validity and CLI invocations are tested.

| Placeholder | Kind | Meaning |
|---|---|---|
| `firmware-signing` | GitHub Environment | Protected, required reviewers; holds signing secrets |
| `FIRMWARE_SIGN_COMMAND` | Environment variable | Set to `tools/firmware/ci_sign.py`. Run as `$CMD unsigned/image.bin signed/image.bin signed/provenance.json`; writes `{signature_digest, key_slot_id, trust_anchor_marker?}` |
| `APP_REGISTRY_FIRMWARE_BUCKET` | Repo variable | CAS bucket release-v2 passes to the firmware workflow as `storage_bucket`. Must be set by a human: **Must equal the registry's `RELEASE_TOOLS_S3_BUCKET`**: `RecordFirmwareArtifact` rejects a differing `storage_bucket` with InvalidArgument (an empty one is derived from `RELEASE_TOOLS_S3_BUCKET`). Until it exists the firmware workflow's validate job fails early with `storage_bucket is empty: set the repo variable APP_REGISTRY_FIRMWARE_BUCKET` |
| `FIRMWARE_KEY_SLOT` | Repo variable | Prod key slot the next release is signed with (`0` or `1`, default `0`). Read before approval, so it must not differ on the Environment |
| `FIRMWARE_SIGNING_KEY` | Environment secret | Private key of slot 0 (`firmware/network/keys/prod_slot_0.pem`), read only by the sign job |
| `FIRMWARE_SIGNING_KEY_SLOT_1` | Environment secret | Private key of slot 1; only needed once releases are signed with it. The sign job receives only the selected slot's key, and `ci_sign.py` refuses a key that does not match the slot's public key |
| `APP_REGISTRY_FIRMWARE_PUBLISHER_CLIENT_SECRET` | Repo/org secret | Secret of Keycloak client `app-registry-firmware-publisher-<dev\|prod>` |
| `app-registry-firmware-publisher-<env>` | Keycloak client | See Clients table; short-lived tokens, no S3 keys |

**Triggering a firmware release.** The only supported flow is the registry's
`TriggerRelease` (start `ReleaseWorkflow` for the firmware app with a plain
`vMAJOR.MINOR.PATCH` version), which dispatches `release-v2.yml`.
There is no separate firmware workflow to dispatch by hand, and signing happens
nowhere else. For a prod release the run pauses at the `firmware-signing`
Environment's approval step: a required reviewer approves (or rejects) the sign
job in GitHub; the registry shows the target as awaiting approval until then.
Every run is prod-signed and recorded unpromoted; local dev-key builds stay
outside the registry.

**Promoting firmware.** `release-firmware` has no `channel` input: every
recorded build is prod-signed and starts unpromoted. Nothing reaches a device
until an operator promotes it, dev first and then prod, from the `/firmware`
grid in the UI or the CLI:

```
app-registry firmware promote <domain/name> --env dev  --build <N>
app-registry firmware promote <domain/name> --env prod --build <N> --reason "..."
app-registry firmware rollback <domain/name> --env <env> [--acknowledge-anti-rollback]
app-registry firmware list <domain/name>
```

Moving prod below the anti-rollback ratchet is refused unless acknowledged
explicitly (`acknowledge_anti_rollback` on `Rollback`, `--acknowledge-anti-rollback`
on the CLI, or the matching UI confirmation).

**Anti-rollback ratchet.** The ratchet for a firmware app is the highest build
ever promoted to prod, including builds later rolled back from. Prod promotion
or rollback to a lower build fails with FailedPrecondition unless acknowledged;
dev only returns a warning naming the ratchet build. Re-promoting the build that
is already current is a no-op. A dev promotion below the ratchet is allowed but
can strand dev devices: a board that already took a higher build refuses to
install a lower one.

**Device-facing lookup.** A device (or the CLI's `firmware latest`) calls
`ResolvePromotedFirmware` with `domain=leaflab`, `name=sensorboard` and its own
environment (`dev` or `prod`). The response carries `build_number`, `version`,
`sha256`, `size_bytes`, a presigned `url` and `expires_at`. Rules for clients:

- The URL lives 15 minutes; call again for a fresh one after `expires_at`.
- Verify the SHA-256 and the build number on every download.
- Compare build numbers before installing. A registry rollback only moves the
  environment pointer; it does not force a downgrade, so a device on a higher
  build stays put.
- `NotFound` means nothing is promoted to that environment: stay on the current
  build. Dev never falls back to prod.
- `DownloadFirmware` is not anonymous, so devices follow the environment pointer
  through `ResolvePromotedFirmware` only.
- Build 4 resolves `NotFound` in both environments until its first promotion.

**Trigger UI.** The release trigger page has no channel control: every new
firmware release is prod-signed and recorded. The page only emits a hidden
`channel=dev` when retrying a legacy dev run, which preserves the original
request's channel. Legacy dev runs are built but never signed or recorded.

**Operator bootstrap order.** First-time setup, in order:

1. Deploy the registry and UI images.
2. Run the pre-M4 and CAS backfills.
3. Apply the argok8s Keycloak clients and the GitHub secrets, variables and the
   `firmware-signing` Environment listed above.
4. Set repo variable `RELEASE_TOOLS_FORCE_SOURCE=true`, then release
   `tools-release_helper_go` and `tools-app-registry` (they build from source,
   because the published tools predate the current metadata).
5. Promote those two releases.
6. Unset `RELEASE_TOOLS_FORCE_SOURCE` so runs use published tools again.
7. Confirm the `ci.yml` reconcile registered `leaflab-sensorboard` with its
   `hardware_target`.
8. Trigger the firmware release.

**`RELEASE_TOOLS_FORCE_SOURCE`.** A GitHub repo variable read by
`release-v2.yml`'s `build-release-tools` job. When `true`, the job skips the
published-tools download and builds `release_helper_go` and `app-registry` from
source via Bazel, as `use_source_tools` does. Registry-dispatched runs cannot
pass `use_source_tools`, so set it only while the published tools lag the repo
(the bootstrap above), then unset it: it costs a Bazel build on every run.

**Version to build number.** The planner derives the u32 build number, not the
operator: prod `MAJOR*1,000,000 + MINOR*1,000 + PATCH`, from a plain
`vMAJOR.MINOR.PATCH` only (no pre-release or build suffix). MINOR and PATCH must
be below 1000 and the result must fit u32 (max 4294967295), so MAJOR is at most
4294. A prod number must strictly exceed the highest recorded or planned number
for the app; otherwise planning fails naming that maximum. Dev uses Unix
seconds at plan time, accepts any version string, and is never recorded.

release-v2.yml calls `release-firmware.yml` as a job of the same run (no
separate dispatch) after `build-firmware` succeeds; `notify-temporal` needs it.
The workflow reports AWAITING_APPROVAL before the sign job waits, BUILDING once
approved, and PUSHED after record.

**Environment wait limit.** The repository administrator configures the
`firmware-signing` Environment's wait limit in GitHub (Settings, Environments).
The default in effect is assumed to be GitHub's 30-day approval expiry (to be
confirmed live). `ReleaseWorkflow` sets no wait timeout of its own; a rejection
or expiry fails the target with the reason `rejected` or `timed out`.

The sign job exports `BUILD_NUMBER`, `HARDWARE_TARGET`, `CHANNEL=prod`, `KEY_SLOT`
and `SIGNING_KEY` to `tools/firmware/ci_sign.py`, which refuses non-prod, signs,
and takes `trust_anchor_marker` from the sidecar next to the image. Prod images
only install on boards already carrying the prod public keys (USB or dev-OTA).

**USB flash set on release.** For `leaflab/sensorboard` the sign job carries
`unsigned/flash_set` into `signed/flash_set` and copies the unsigned app image
to `signed/flash_set/app.bin` (the manifest's `app` digest is of the unsigned
payload, not the signed envelope). The publish job validates the complete set
(manifest plus `bootloader.bin`, `partitions.bin`, `otadata.bin`, `app.bin`)
before uploading anything, then passes `--flash-set` to `firmware record`. A
missing or incomplete set fails publish without recording the build. The
publish job also probes the `release-tools` app-registry CLI for
`firmware record --flash-set` and fails with a message naming
`RELEASE_TOOLS_FORCE_SOURCE` when the published binary predates the flag;
release and promote a current `tools-app-registry` (or build tools from source)
and re-run the failed publish job. App Registry must be deployed with the
flash-set API before the first release that carries a set.

**Signed artifact retention and re-runs.** The sign job uploads
`signed-firmware-<domain>-<app>-<build_number>` (per app, so two firmware apps sharing a build number do not collide) with `retention-days: 14`. The publish job only
downloads it, so after a publish failure, "Re-run failed jobs" on that run in
GitHub reuses the signed artifact: no re-sign and no new Environment approval.
If the artifact has expired (after 14 days) publish fails with a message saying
it expired and that a new release run is required.

**Signed but never recorded.** An image that was signed but not recorded is
cleared by re-running that run's failed jobs in GitHub (not through the
registry). No database edit is needed; the re-run records it under the same
build number. Live GitHub re-run and expiry behaviour is unverified.

### Firmware release: live-only checks (unverified)

Automated tests cover plan output, build-number derivation, workflow YAML and
needs-graph validity, CLI invocations, idempotent recording and the
firmware-awareness grep test. None of the following has been verified; each is
a manual check against a live cluster and GitHub:

- [ ] `firmware-signing` Environment approval prompt appears for a prod run
- [ ] Real signing with the prod key via `ci_sign.py`
- [ ] Brokered CAS upload from the publish job
- [ ] AWAITING_APPROVAL callback reaches the registry before the sign job waits
- [ ] Temporal wait behavior while approval is pending
- [ ] A board accepts the signed prod image
- [ ] The esp32 Bazel config builds inside the release-v2 runner setup
- [ ] The skipped-build-number bump after a failed or abandoned run
- [ ] An approval that outlasts the Environment wait limit fails as `timed out`
- [ ] A dev board accepts a Unix-time dev image as newer
