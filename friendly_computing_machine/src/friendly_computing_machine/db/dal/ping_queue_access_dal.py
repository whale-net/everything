"""Row checks for who may see a ping queue."""

from collections.abc import Iterable

from sqlmodel import Session, select

from friendly_computing_machine.src.friendly_computing_machine.db.util import (
    SessionManager,
)
from friendly_computing_machine.src.friendly_computing_machine.models.ping import (
    PingQueueDecline,
    PingQueueLateInterest,
    PingQueueMention,
    PingQueueSignup,
)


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
    candidates = sorted(set(slack_user_ids))
    if not candidates:
        return set()
    found: set[str] = set()
    with SessionManager(session) as owned:
        for model in (PingQueueMention, PingQueueSignup, PingQueueDecline, PingQueueLateInterest):
            found.update(
                owned.exec(
                    select(model.slack_user_id).where(
                        model.queue_id == queue_id,
                        model.slack_team_id == slack_team_id,
                        model.slack_user_id.in_(candidates),
                    )
                ).all()
            )
    return found
