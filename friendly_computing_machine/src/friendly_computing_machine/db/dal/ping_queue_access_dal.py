"""Row checks for who may see a ping queue."""

from collections.abc import Iterable

from sqlmodel import Session


def answered_or_mentioned_user_ids(
    queue_id: int,
    slack_team_id: str,
    slack_user_ids: Iterable[str],
    session: Session | None = None,
) -> set[str]:
    """Return the candidate users who have a mention row, or any answer row.

    Mention rows count whatever `reached` says. Answers are any signup
    (withdrawn or not), decline, or late interest on this queue.
    """
    raise NotImplementedError
