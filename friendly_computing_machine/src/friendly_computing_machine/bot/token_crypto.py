"""Symmetric encryption helpers for Slack bot tokens at rest.

Uses Fernet (AES-128-CBC + HMAC-SHA256) keyed from
``FCM_SLACK_TOKEN_ENCRYPTION_KEY``. Plaintext tokens and encryption keys
are never logged or included in exception messages.
"""

import os

from cryptography.fernet import Fernet, InvalidToken

TOKEN_ENCRYPTION_KEY_ENV = "FCM_SLACK_TOKEN_ENCRYPTION_KEY"


class TokenCryptoError(RuntimeError):
    """Raised when the encryption key is missing/invalid or decryption fails."""


def _coerce_fernet(key: bytes | str | None) -> Fernet:
    if key is None:
        key_bytes = load_encryption_key()
    elif isinstance(key, str):
        key_bytes = key.encode("utf-8")
    else:
        key_bytes = key

    try:
        return Fernet(key_bytes)
    except (TypeError, ValueError) as exc:
        raise TokenCryptoError(
            f"Invalid Fernet key configured in {TOKEN_ENCRYPTION_KEY_ENV}"
        ) from exc


def load_encryption_key(env_var: str = TOKEN_ENCRYPTION_KEY_ENV) -> bytes:
    """Load the Fernet key bytes from the environment."""
    raw = os.environ.get(env_var, "").strip()
    if not raw:
        raise TokenCryptoError(f"Environment variable {env_var} is not set")
    return raw.encode("utf-8")


def encrypt_token(plaintext: str, key: bytes | str | None = None) -> str:
    """Encrypt a plaintext Slack bot token to a UTF-8 Fernet token string."""
    if not plaintext:
        raise TokenCryptoError("Cannot encrypt an empty token")
    fernet = _coerce_fernet(key)
    return fernet.encrypt(plaintext.encode("utf-8")).decode("utf-8")


def decrypt_token(ciphertext: str, key: bytes | str | None = None) -> str:
    """Decrypt a Fernet-encrypted Slack bot token back to plaintext."""
    if not ciphertext:
        raise TokenCryptoError("Cannot decrypt an empty ciphertext")
    fernet = _coerce_fernet(key)
    try:
        return fernet.decrypt(ciphertext.encode("utf-8")).decode("utf-8")
    except InvalidToken as exc:
        raise TokenCryptoError("Failed to decrypt Slack bot token") from exc
