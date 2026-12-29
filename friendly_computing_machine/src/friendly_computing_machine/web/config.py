"""Configuration for fcm's web endpoints (OIDC link + Slack OAuth install)."""

import dataclasses
import os


@dataclasses.dataclass(frozen=True)
class WebConfig:
    """Everything the web app needs, read once from the environment.

    The OIDC redirect URI is derived from the public URL so a deployment only
    has to get the Keycloak client's registered redirect right in one place.
    The Slack OAuth redirect URI defaults to ``${public_url}/slack/oauth_redirect``
    when ``SLACK_OAUTH_REDIRECT_URI`` is unset.
    """

    public_url: str
    oidc_issuer_url: str
    oidc_client_id: str
    oidc_client_secret: str
    session_secret: str
    slack_client_id: str = ""
    slack_client_secret: str = ""
    slack_oauth_scopes: str = ""
    slack_oauth_redirect_uri: str = ""
    slack_token_encryption_key: str = ""

    @property
    def callback_url(self) -> str:
        return f"{self.public_url.rstrip('/')}/link/callback"

    @property
    def effective_slack_redirect_uri(self) -> str:
        if self.slack_oauth_redirect_uri:
            return self.slack_oauth_redirect_uri
        if self.public_url:
            return f"{self.public_url.rstrip('/')}/slack/oauth_redirect"
        return ""

    @property
    def slack_oauth_configured(self) -> bool:
        return bool(
            self.slack_client_id
            and self.slack_client_secret
            and self.slack_oauth_scopes
            and self.effective_slack_redirect_uri
        )

    @classmethod
    def from_env(cls) -> "WebConfig":
        return cls(
            public_url=os.environ.get("FCM_WEB_PUBLIC_URL", ""),
            oidc_issuer_url=os.environ.get("FCM_OIDC_ISSUER_URL", ""),
            oidc_client_id=os.environ.get("FCM_OIDC_CLIENT_ID", ""),
            oidc_client_secret=os.environ.get("FCM_OIDC_CLIENT_SECRET", ""),
            session_secret=os.environ.get("FCM_WEB_SESSION_SECRET", ""),
            slack_client_id=os.environ.get("SLACK_CLIENT_ID", ""),
            slack_client_secret=os.environ.get("SLACK_CLIENT_SECRET", ""),
            slack_oauth_scopes=os.environ.get("SLACK_OAUTH_SCOPES", ""),
            slack_oauth_redirect_uri=os.environ.get("SLACK_OAUTH_REDIRECT_URI", ""),
            slack_token_encryption_key=os.environ.get(
                "FCM_SLACK_TOKEN_ENCRYPTION_KEY", ""
            ),
        )
