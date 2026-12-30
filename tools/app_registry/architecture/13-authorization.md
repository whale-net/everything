# Authorization

Enforced with `libs/go/grpcauth` (Keycloak-issued OIDC service accounts, per
[`KEYCLOAK.md`](../../libs/go/grpcauth/KEYCLOAK.md)), split along the service
boundary. Role names are realm roles in Keycloak, service-prefixed, enforced
in `server/auth`:

| Role | Services | Credential |
|---|---|---|
| `app-registry-builder` | `AppRegistry` (writes), `ArtifactRegistry` (writes except `AdoptArtifact`) | Keycloak service account, CI/all workflows |
| `app-registry-firmware-publisher` | `ArtifactRegistry.RecordFirmwareArtifact`; also `RequestBlobUpload`/`CommitBlobUpload` (kind-agnostic CAS upload allow-list: builder or firmware-publisher) | Keycloak service account `app-registry-firmware-publisher-<env>` for `release-firmware.yml`; cannot promote, `RecordBuild`, `SetArtifactVersionBlobs` or record other kinds; the registry never signs |
| `app-registry-promoter-dev` | `PromotionRegistry` (writes), `dev` only | Keycloak service account scoped to the `dev` GitHub Environment; humans |
| `app-registry-promoter-stage` | `PromotionRegistry` (writes), `stage` only | Keycloak service account scoped to the `stage` GitHub Environment; humans |
| `app-registry-promoter-prod` | `PromotionRegistry` (writes), `prod` only | Keycloak service account scoped to the `prod` GitHub Environment; a small human group |
| `app-registry-promoter-dev` | `ReleaseRegistry.TriggerRelease` (issue #888) | Same credential as above -- triggering a release builds/publishes artifacts rather than deploying to an environment, so it is checked against the `dev` promoter role rather than a per-environment one; see `server/handlers/release.go`'s `releaseTriggerEnv` doc comment |
| `app-registry-builder` | `ReleaseRegistry.NotifyBuildComplete` | Same builder credential CI already holds -- the build job reports its own terminal state onto the release run's Temporal workflow (the notify half of the notify-vs-poll split, see `architecture/08-release-lifecycle/04-run-log.md`); see `server/handlers/release.go`'s `NotifyBuildComplete` doc comment |
| `app-registry-builder` | `ReleaseRegistry.ReportTargetProgress` | Same builder credential -- `release_helper_go` reports one target's intra-build progress (building/built/pushed), ahead of `NotifyBuildComplete`'s batch-wide terminal signal; `building` is accepted for any target kind, `built`/`pushed` are image-only; see `server/handlers/release.go`'s `ReportTargetProgress` doc comment |
| `app-registry-admin` | `EnvironmentRegistry` (writes), `SetAppStatus`, `AdoptArtifact` (AR-7e) | Human only |
| *(any authenticated principal)* | `EnvironmentRegistry.GetCallerAccess` (read) | Any valid token; anonymous calls get `Unauthenticated`. Returns the caller's subject, its roles filtered to those `server/auth.AllRoles` defines plus `auth.PromoterRole(key)` for each non-archived environment, and per non-archived environment `can_promote` -- computed by calling `auth.RequirePromoter` itself, so it always matches `Promote`'s check (including AuthModeNone's dev claims) |
| *(public / anonymous)* | All read RPCs (`GetApp`, `ListApps`, `ListCharts`, `GetArtifact`, `ListArtifacts`, `ResolveArtifact`, `ListArtifactPins`, `ResolveBinaryURL`, `ListBinaries`, `ResolveBinary`, `ResolvePromotedBinary`, `ResolvePromotedFirmware`, `CheckChartHermeticity`, `GetEnvironmentState`, `ListPromotions`, `ListPromotionEvents`, `GetPromotionDetails`, `GetEnvironment`, `ListEnvironments`, `GetReleaseRun`, `ListBuilds`, `GetBuild`, `ListReconcileRuns`, `GetRelease`, `ListReleases`, `ListReleaseAttempts`, `GetReleaseFailureLogs`, `GetFirmwareArtifact`, `ListFirmwareArtifacts`) | None (anonymous access permitted) |

Roles are flat and explicit — `app-registry-admin` does not imply
`app-registry-builder` or any promoter role, and a promoter role for one
environment does not imply another. A principal must hold literally every
role a call requires; see `server/auth.Require`'s doc comment.

**Firmware reads:** `GetFirmwareArtifact` (by owner + build number, or by
image SHA-256) and `ListFirmwareArtifacts` (every record of an app numbered above
`after_build_number`, ascending, paged by `page_token` = last build returned) are
public reads like the rest; only `RecordFirmwareArtifact` is role-gated
(`app-registry-firmware-publisher`). The list returns every recorded build, including legacy `dev` records. Responses
carry bucket + key + SHA-256, never a presigned URL.

**Public Read Paths (#853):**
Similar to container registries and Helm chart repositories, read-only discovery
and environment state queries are unauthenticated. CI runners (e.g. `download-release-tools`),
local developer CLI commands, and deployment tools can query active versions,
metadata, and promotion history without provisioning Keycloak credentials. Mutation,
lifecycle state transitions, and promotion remain strictly authenticated and role-gated.

**The critical constraint:** the credential every build job already holds must
not be able to promote. Each identity is a *different Keycloak client*, so the
builder token simply does not carry a promoter role — no matter what a
compromised build job does with the secret it holds. **Environment scoping
comes from GitHub, not Keycloak:** the `app-registry-promoter-prod` client
secret lives on the GitHub Environment named `prod`, so only a workflow job
declaring `environment: prod` can read it, and that declaration is what
triggers required reviewers. Per-environment `allowed_principals` narrows this
further.

`reason` is required on promotions to any environment above rank 0.

