"""FastAPI app for fcm's Slack -> Keycloak identity link and Slack OAuth flows.

The identity-link flow is: ``GET /link/{token}`` validates the one-time link
token and redirects to Keycloak; ``GET /link/callback`` completes the OIDC code
exchange and writes the Slack -> Keycloak mapping. Neither an access, refresh,
nor ID token is ever persisted or logged.

The Slack install flow is: ``GET /slack/install`` issues a single-use OAuth
state token in Postgres and redirects to Slack's authorize URL;
``GET /slack/oauth_redirect`` consumes that state, exchanges ``code`` via
``oauth.v2.access``, encrypts the bot token, and persists the installation.
Tokens and client secrets are never logged.
"""

import html
import logging
from typing import Callable, ContextManager, Iterator, Optional
from urllib.parse import urlencode

import httpx
from authlib.integrations.starlette_client import OAuth
from fastapi import Depends, FastAPI
from fastapi.responses import HTMLResponse, RedirectResponse
from slack_sdk.oauth.installation_store import Installation, InstallationStore
from slack_sdk.oauth.state_store import OAuthStateStore
from sqlmodel import Session
from starlette.middleware.sessions import SessionMiddleware
from starlette.requests import Request

from friendly_computing_machine.src.friendly_computing_machine.bot.app import (
    get_slack_web_client,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.installation_store import (
    PostgresInstallationStore,
    PostgresOAuthStateStore,
)
from friendly_computing_machine.src.friendly_computing_machine.bot.token_crypto import (
    TokenCryptoError,
)
from friendly_computing_machine.src.friendly_computing_machine.db.dal.identity_dal import (
    complete_link,
    peek_link_token,
)
from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.config import (
    QueueApiConfig,
)
from friendly_computing_machine.src.friendly_computing_machine.queue_api.routes import (
    mount_queue_api,
)
from friendly_computing_machine.src.friendly_computing_machine.web.config import (
    WebConfig,
)

logger = logging.getLogger(__name__)

OAUTH_CLIENT_NAME = "keycloak"
SLACK_AUTHORIZE_URL = "https://slack.com/oauth/v2/authorize"
SLACK_OAUTH_TOKEN_URL = "https://slack.com/api/oauth.v2.access"

# session key carrying the one-time link token across the Keycloak redirect.
# Authlib keeps its own OIDC state under separate keys in the same session.
LINK_TOKEN_SESSION_KEY = "fcm_link_token"


def _default_session_provider() -> ContextManager[Session]:
    """Yield a DB session backed by the process-wide engine."""
    return SessionManager()


SessionProvider = Callable[[], ContextManager[Session]]


def _html(title: str, body: str, status_code: int = 200) -> HTMLResponse:
    return HTMLResponse(
        f"<!doctype html><html><head><title>{title}</title></head>"
        f"<body><h1>{title}</h1><p>{body}</p></body></html>",
        status_code=status_code,
    )


def _error_page(title: str, body: str, status_code: int = 400) -> HTMLResponse:
    logger.info("identity link failed: %s (%s)", title, body)
    return _html(title, body, status_code)


def _slack_error_page(title: str, body: str, status_code: int = 400) -> HTMLResponse:
    logger.info("slack oauth failed: %s (%s)", title, body)
    return _html(title, body, status_code)


async def _exchange_slack_oauth_code(
    client_id: str,
    client_secret: str,
    code: str,
    redirect_uri: str,
) -> dict:
    """Exchange a Slack OAuth code via oauth.v2.access without logging secrets."""
    async with httpx.AsyncClient(timeout=15.0) as client:
        response = await client.post(
            SLACK_OAUTH_TOKEN_URL,
            data={
                "client_id": client_id,
                "client_secret": client_secret,
                "code": code,
                "redirect_uri": redirect_uri,
            },
        )
        response.raise_for_status()
        return response.json()


def create_app(
    config: Optional[WebConfig] = None,
    session_provider: SessionProvider = _default_session_provider,
    installation_store: Optional[InstallationStore] = None,
    state_store: Optional[OAuthStateStore] = None,
    queue_api_config: Optional[QueueApiConfig] = None,
) -> FastAPI:
    """Build the FastAPI app.

    ``config`` overrides env sourcing; ``session_provider`` yields the DB
    session each request uses (defaults to the process-wide engine). Tests
    inject a SQLite-backed provider and/or custom Slack OAuth stores.
    ``queue_api_config`` mounts the tool server's queue API when given.
    """
    config = config or WebConfig.from_env()
    slack_installation_store = installation_store or PostgresInstallationStore(
        encryption_key=config.slack_token_encryption_key or None
    )
    slack_state_store = state_store or PostgresOAuthStateStore()

    app = FastAPI(title="FCM Identity Link")
    app.add_middleware(
        SessionMiddleware, secret_key=config.session_secret or "insecure-dev-secret"
    )

    oauth = OAuth()
    oauth.register(
        name=OAUTH_CLIENT_NAME,
        client_id=config.oidc_client_id,
        client_secret=config.oidc_client_secret,
        server_metadata_url=f"{config.oidc_issuer_url.rstrip('/')}"
        "/.well-known/openid-configuration",
        client_kwargs={"scope": "openid email profile"},
    )
    # stash the config + client the route handlers need without a second read
    app.state.config = config
    app.state.oauth = oauth
    app.state.slack_installation_store = slack_installation_store
    app.state.slack_state_store = slack_state_store

    # plain generator (not @contextmanager) so FastAPI runs it as a yield
    # dependency and resolves the Session, not the context-manager object.
    def _db_session() -> Iterator[Session]:
        with session_provider() as session:
            yield session

    @app.get("/health")
    async def health() -> HTMLResponse:
        return _html("ok", "healthy")

    @app.get("/slack/install")
    async def slack_install():
        if not config.slack_oauth_configured:
            return _slack_error_page(
                "Install unavailable",
                "Slack OAuth is not configured on this server.",
                status_code=503,
            )

        state = slack_state_store.issue()
        params = urlencode(
            {
                "client_id": config.slack_client_id,
                "scope": config.slack_oauth_scopes,
                "state": state,
                "redirect_uri": config.effective_slack_redirect_uri,
            }
        )
        logger.info("redirecting to Slack OAuth authorize endpoint")
        return RedirectResponse(url=f"{SLACK_AUTHORIZE_URL}?{params}", status_code=302)

    @app.get("/slack/oauth_redirect")
    async def slack_oauth_redirect(
        code: Optional[str] = None,
        state: Optional[str] = None,
        error: Optional[str] = None,
    ) -> HTMLResponse:
        if error:
            logger.info("slack oauth redirect returned error=%s", error)
            return _slack_error_page(
                "Install failed",
                "Slack authorization was cancelled or denied. Nothing was installed.",
                status_code=400,
            )

        if not code or not state:
            return _slack_error_page(
                "Install failed",
                "Missing authorization code or state parameter. Start again from the install link.",
                status_code=400,
            )

        if not config.slack_oauth_configured:
            return _slack_error_page(
                "Install unavailable",
                "Slack OAuth is not configured on this server.",
                status_code=503,
            )

        if not slack_state_store.consume(state):
            return _slack_error_page(
                "Install failed",
                "This install link is invalid or has expired. Start again from the install link.",
                status_code=400,
            )

        try:
            data = await _exchange_slack_oauth_code(
                client_id=config.slack_client_id,
                client_secret=config.slack_client_secret,
                code=code,
                redirect_uri=config.effective_slack_redirect_uri,
            )
        except Exception:
            logger.error("slack oauth.v2.access request failed")
            return _slack_error_page(
                "Install failed",
                "Could not complete token exchange with Slack. Nothing was installed.",
                status_code=502,
            )

        if not data.get("ok"):
            logger.info(
                "slack oauth.v2.access rejected: error=%s",
                data.get("error", "unknown_error"),
            )
            return _slack_error_page(
                "Install failed",
                "Slack rejected the authorization code. Nothing was installed.",
                status_code=400,
            )

        team = data.get("team") or {}
        team_id = team.get("id") if isinstance(team, dict) else None
        team_name = team.get("name") if isinstance(team, dict) else None
        enterprise = data.get("enterprise") or {}
        enterprise_id = (
            enterprise.get("id") if isinstance(enterprise, dict) else None
        )
        authed_user = data.get("authed_user") or {}
        user_id = authed_user.get("id") if isinstance(authed_user, dict) else None
        bot_token = data.get("access_token")
        bot_user_id = data.get("bot_user_id")
        raw_scopes = data.get("scope") or ""
        bot_scopes = [s.strip() for s in raw_scopes.split(",") if s.strip()]

        if not team_id or not bot_token or not bot_user_id:
            return _slack_error_page(
                "Install failed",
                "Slack did not return a complete workspace installation. Nothing was installed.",
                status_code=400,
            )

        installation = Installation(
            enterprise_id=enterprise_id,
            team_id=team_id,
            user_id=user_id or bot_user_id,
            bot_token=bot_token,
            bot_user_id=bot_user_id,
            bot_scopes=bot_scopes,
        )
        try:
            slack_installation_store.save(installation)
        except TokenCryptoError:
            logger.error("failed to encrypt Slack bot token for team_id=%s", team_id)
            return _slack_error_page(
                "Install failed",
                "Could not store the Slack installation. Contact the administrator.",
                status_code=500,
            )
        except Exception:
            logger.error("failed to save Slack installation for team_id=%s", team_id)
            return _slack_error_page(
                "Install failed",
                "Could not store the Slack installation. Contact the administrator.",
                status_code=500,
            )

        label = html.escape(team_name or team_id)
        logger.info(
            "installed Slack app for team_id=%s bot_user_id=%s", team_id, bot_user_id
        )
        return _html(
            "Installed",
            f"Friendly Computing Machine has been installed to {label}. Return to Slack.",
            status_code=200,
        )

    @app.get("/link/callback")
    async def link_callback(
        request: Request, session: Session = Depends(_db_session)
    ) -> HTMLResponse:
        link_token = request.session.get(LINK_TOKEN_SESSION_KEY)
        if not link_token:
            return _error_page(
                "Link failed",
                "No pending link request found in this session. Start again from Slack.",
                status_code=400,
            )

        client = oauth.keycloak
        try:
            # Authlib verifies the ID token; we never hand-roll verification.
            token = await client.authorize_access_token(request)
        except Exception:
            logger.info("OIDC code exchange failed for link callback", exc_info=True)
            return _error_page(
                "Link failed",
                "Sign-in could not be completed. Nothing was linked. Start again from Slack.",
                status_code=400,
            )

        # iss/sub come from Authlib's verified ID-token claims.
        claims = token.get("userinfo") or {}
        keycloak_iss = claims.get("iss")
        keycloak_sub = claims.get("sub")
        if not keycloak_iss or not keycloak_sub:
            return _error_page(
                "Link failed",
                "Sign-in did not return a verified identity. Nothing was linked.",
                status_code=400,
            )

        identity = complete_link(link_token, keycloak_iss, keycloak_sub, session=session)
        if identity is None:
            # token unknown/expired/already consumed - a replay writes nothing.
            return _error_page(
                "Link failed",
                "This link request is no longer valid. Start again from Slack.",
                status_code=410,
            )

        # drop the link token + Authlib's OIDC state; the link is spent.
        request.session.clear()
        logger.info(
            "linked slack team=%s user=%s to keycloak iss=%s sub=%s",
            identity.slack_team_id,
            identity.slack_user_id,
            identity.keycloak_iss,
            identity.keycloak_sub,
        )
        return _html("Linked", "Your Slack account is now linked. Return to Slack.")

    if queue_api_config is not None:
        mount_queue_api(
            app, queue_api_config, client_for_team=get_slack_web_client
        )

    @app.get("/link/{token}")
    async def link(
        token: str, request: Request, session: Session = Depends(_db_session)
    ):
        # peek only: the DB row stays the authority for the binding and the
        # token is consumed atomically in complete_link at the callback.
        if peek_link_token(token, session=session) is None:
            return _error_page(
                "Link failed",
                "This link is invalid or has expired. Start again from Slack.",
                status_code=400,
            )
        request.session[LINK_TOKEN_SESSION_KEY] = token
        return await oauth.keycloak.authorize_redirect(request, config.callback_url)

    return app


app = create_app()
