# Audited admin support access (M16)

An admin can deliberately open another user's boards, sensors and locations
view-only through a timed support access. Every viewed item is recorded for
the owner, who sees it at `/support-trail` and on a notice shown on every
signed-in page until they open the trail. The admin cannot change anything
through a support view, and no API token, agent credential, notebook or export
credential, grant-client sign-in or service account can start, end or use
support access. Agent tools offer none of it (see
[`mcp/README.md`](mcp/README.md#support-access)).

The single access rule lives in `leaflab/api/access.go`; support access is one
more view-only grant kind with a start and end. A support grant is honoured
only for a request whose claims come from the web UI's own login client
(`GRPC_WEB_CLIENT_ID`), and the support-view pages under `/support/{access_id}`
are the only requests that attach the `x-leaflab-support-access` metadata.

## Local Tilt verification path

`leaflab/Tiltfile` keeps `GRPC_AUTH_MODE=none` and declares the local dev web
login client `leaflab-ui-local` for both `GRPC_WEB_CLIENT_ID` and
`LEAFLAB_DEV_WEB_CLIENT_ID` (and in `GRPC_WRITE_CLIENT_IDS`). The new
`LEAFLAB_DEV_WEB_CLIENT_ID` knob is empty by default, opt-in, and only applied
under `GRPC_AUTH_MODE=none`: AuthModeNone dev claims then carry that client id
as their `azp`, so `IsWebUISignIn` recognises the local web UI while OIDC,
production, API-token, grant, service-account and agent callers stay
refused. Startup validates the knob the same way as `GRPC_WEB_CLIENT_ID`: it
must be listed in `GRPC_WRITE_CLIENT_IDS` and must not equal
`GRPC_GRANT_CLIENT_ID`. Set `LEAFLAB_DEV_WEB_CLIENT_ID=` (empty) in the Tilt
environment to turn the local dev path off.

1. **Grant the admin role to the dev user** (Tilt seeds `dev-user` and
   `dev-friend` in `leaflab_user` but no role):

   ```bash
   kubectl exec -n leaflab-local-dev postgres-dev-0 -- \
     psql -U postgres -d leaflab -c "
       INSERT INTO leaflab_user_role (leaflab_user_id, role)
       SELECT leaflab_user_id, 'admin' FROM leaflab_user
       WHERE oidc_sub = 'dev-user'
       ON CONFLICT DO NOTHING;"
   ```

2. **Pick the dev user in the UI** under `AUTH_MODE=none`: `dev-user` is the
   default, and the `htmxauth_dev_user` cookie or `?dev_user=` selects a
   seeded dev identity (`dev-user` or `friend`, whose `oidc_sub` is
   `dev-friend`). In curl, send `-H 'Cookie: htmxauth_dev_user=dev-user'` for
   the admin and `-H 'Cookie: htmxauth_dev_user=friend'` for the unentitled
   dev user.

3. **Start a support access** at <http://localhost:8080/admin/support>:
   search for the target user, enter a reason, tick the confirmation and
   submit. The active access shows an **End support access** control.

4. **Use the support view** from the banner on `/admin/support`: the target's
   pages render under `/support/{access_id}` (`/support/{access_id}/boards`
   and `/support/{access_id}/boards/{boardId}`). Every page shows the support
   banner (whose content, view-only, recorded, when it ends) and links back to
   `/admin/support/{access_id}/end`.

5. **Read the owner's trail and notice**: in a `dev-user` / `friend` cookie
   session, any signed-in page shows the new-visit notice until
   `/support-trail` is opened; the trail lists the admin name, reason, local
   start and end times, and the boards, sensors and locations viewed.

6. **End it**: POST `/admin/support/{access_id}/end`, or use the banner's end
   control. The ended access's `/support/{access_id}/...` pages then answer
   `404`.

The same walkthrough can be re-run automatically against the Tilt deployment:

```bash
./leaflab/scripts/support-access-smoke.sh
```

The script grants `dev-user` the admin role via `kubectl exec`/`psql`, starts
a support access through the UI forms, checks `/admin/support`,
`/support/{id}/boards` and `/support/{id}/boards/{boardId}` render with the
view-only banner, checks the owner notice and `/support-trail`, ends the
access and confirms the ended view answers `404`, and checks an unentitled dev
user (`htmxauth_dev_user=friend`) is refused `404` on `/admin/support`. On a
fresh Tilt deploy the emulator's boards are owned by `dev-user`, so the script
defaults its target to `dev-user`; set `TARGET_SUB=dev-friend` (after that
user owns a board) or `BOARD_ID=<id>` to check another user's board.

Non-web callers stay refused in every environment: API tokens, agent/notebook
credentials, grant-client sign-ins, service accounts and the MCP dev identity
all get `PermissionDenied` ("support access requires a web UI sign-in") on
`StartSupportAccess`, `EndSupportAccess`, `GetActiveSupportAccess`,
`FindSupportUsers`, `ListSupportTrail`, `GetSupportNotice` and
`MarkSupportTrailOpened`. The caller-matrix tests
(`//leaflab/api:api_integration_test`, `//leaflab/ui:ui_test`,
`//leaflab/mcp:mcp_test`) cover every access path.
