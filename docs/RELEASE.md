# Releasing

How apps and Helm charts get versioned and published. For how an app becomes
releasable in the first place (`release_app`), see
[ARCHITECTURE.md](../ARCHITECTURE.md). Chart-specific details are in
[HELM.md](HELM.md).

Releases go through the [App Registry](../tools/app_registry/TOC.md). The
registry UI starts a Temporal `ReleaseWorkflow`, which dispatches
`release-v2.yml` (machine-only — the `authorize-trigger` job rejects any
dispatch whose triggering actor isn't a bot). The legacy v1 workflow
(`release.yml`), cleanup workflow (`cleanup-releases.yml`), and disabled
promote workflow (`promote.yml`) have been removed.

## Run a release

Use the **App Registry UI** (`TriggerRelease`) — there is no manual workflow
dispatch entry point. The Temporal workflow:

1. resolves the plan once and dispatches `release-v2.yml` with it;
2. `release-v2.yml` builds every artifact in one Bazel session
   (`release_helper_go build-release`), pushing images by digest only;
3. the App Registry worker then runs `finalize-app` (retag the image to its
   version) and `finalize-chart` (package and upload to ChartMuseum) and
   records the results.

Firmware releases are signed and published in the same run via
`release-firmware.yml`, called as a reusable workflow from `release-v2.yml`.

If an app or chart rebuilds to the same digest as an existing version (no real
change), no new version is minted. The existing version is reused and the run
prints a `No-op rebuild` notice.

### Tags and names

| Artifact | Version tag | Published as |
|----------|-------------|--------------|
| App | `<domain>-<app>.vX.Y.Z` | `ghcr.io/whale-net/<domain>-<app>:vX.Y.Z` (also `:latest` and `:<git-sha>`) |
| Chart | `helm-<domain>-<chart>.vX.Y.Z` | `<domain>-<chart>` version `vX.Y.Z` in ChartMuseum |

## Versions and the App Registry

`APP_REGISTRY_CICD_OPT_IN` (a repository variable, currently `true`) decides
whether release tooling talks to the [App Registry](../tools/app_registry/TOC.md):

- **`true`:** increments are allocated by the registry's `AllocateVersion`
  RPC, and every published image and chart is recorded there. A registry
  error fails the release instead of falling back to git tags.
- **Anything else:** no registry calls at all (`--skip-registry`), and
  increments are computed from git tags.

An explicit `version` is used as given either way. Check the current
setting with `gh variable list`. The registry's own docs cover the rest:
[OPERATIONS.md](../tools/app_registry/OPERATIONS.md) for running it, and
[architecture/16-availability-and-bootstrap.md](../tools/app_registry/architecture/16-availability-and-bootstrap.md)
for what the opt-in changes.

## Running `release_helper_go` locally

`//tools:release` is an alias for `//tools/release_helper_go`. Run
`bazel run //tools:release -- <command> --help` for flags.

```bash
bazel run //tools:release -- list                          # every releasable app
bazel run //tools:release -- build demo-hello-python --platform amd64
docker run --rm demo-hello-python:latest

# Preview a plan without touching the registry
bazel run //tools:release -- plan --event-type workflow_dispatch \
  --apps demo --increment-patch --skip-registry --dry-run

bazel run //tools:release -- release-notes demo-hello-python \
  --current-tag demo-hello-python.v1.2.3
```

Discovery commands accept `--fast`, which reads `BUILD.bazel` files directly
instead of running `bazel query`. See
[RELEASE_HELPER_FAST_MODE.md](RELEASE_HELPER_FAST_MODE.md).

### Change detection

Releases don't detect changes; they release exactly what is named.
Change detection is available as two commands:

```bash
# Which release_app targets changed since a commit
bazel run //tools:release -- changes --base-commit origin/main

# Which targets in an arbitrary pool changed (used by ci.yml to gate slow tests)
bazel run //tools:release -- changed-targets \
  --base-commit origin/main \
  --candidates 'tests(//libs/...) intersect rdeps(//libs/..., //libs/go/dbtest:dbtest)'
```

`changes` is conservative: any edit to `MODULE.bazel`, `.bazelrc`,
`.bazelversion`, a `WORKSPACE` file, a `.bzl`, or a `.lock` file marks every
app changed. `changed-targets` scopes `.bzl` and `.lock` edits through `rdeps`
and only treats `MODULE.bazel`, `WORKSPACE*`, `.bazelrc`, and
`.bazelversion` as global. When it can't scope (no `--base-commit`, or one of
those files changed), it prints every candidate, which callers should read as
"run everything". `ci.yml`'s `test-database` job is a worked example.

### Native image push

`release-app` pushes images through the rules_oci `_image_push` script, which
shells out to `crane` and `jq`. Setting `RELEASE_NATIVE_IMAGE_PUSH=true` makes
it push the same OCI layout with go-containerregistry instead. It is opt-in
and not set in any workflow yet.

## Cleaning up old releases

The legacy `cleanup-releases.yml` workflow has been removed. Artifact
retention is handled by the App Registry's Temporal archive workflows
(`app-registry-archive-evaluation` / `app-registry-archive-execution`), with
approved deletions run from the admin Archive Queue (`/archive-queue`). See
[`tools/app_registry/architecture/24-artifact-archive-lifecycle.md`](../tools/app_registry/architecture/24-artifact-archive-lifecycle.md).
`release_helper_go cleanup-releases` remains available manually (see
[CLEANUP.md](CLEANUP.md)).
