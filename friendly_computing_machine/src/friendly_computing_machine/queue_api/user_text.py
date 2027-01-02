"""Marks text written by other people in queue tool results.

Titles, channel names, display names and notes are wrapped so the agent can
tell they were written by a person, never by the system. JSON serialization
escapes the value, so nothing inside it can end or imitate the marking.
"""

USER_TEXT_KEY = "user_text"


def user_text(value: str | None) -> dict[str, str] | None:
    """Return value marked as text written by users, or None unchanged."""
    if value is None:
        return None
    return {USER_TEXT_KEY: value}
