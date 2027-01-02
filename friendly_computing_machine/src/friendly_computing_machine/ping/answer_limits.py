"""Limits on an agent's arrival time and note for joining a queue.

Minutes are a whole number from 1 to 180. A note needs an arrival time, is a
single line, and is at most 120 characters after trimming. A refused call
reports which limit was broken and never shortens or alters the note.
"""

from dataclasses import dataclass
from enum import Enum

MIN_ARRIVAL_MINUTES = 1
MAX_ARRIVAL_MINUTES = 180
MAX_NOTE_LENGTH = 120


class ArrivalLimit(str, Enum):
    """Which limit a refused arrival/note pair broke."""

    MINUTES = "arrival_minutes"
    NOTE_NEEDS_ARRIVAL = "note_requires_arrival"
    NOTE_LINE_BREAK = "note_line_break"
    NOTE_TOO_LONG = "note_too_long"


@dataclass(frozen=True)
class Arrival:
    """A validated arrival time in minutes and its optional trimmed note."""

    minutes: int | None
    note: str | None


@dataclass(frozen=True)
class ArrivalRefused:
    """The limit that was broken, with the sentence naming it."""

    code: ArrivalLimit
    text: str


ArrivalCheck = Arrival | ArrivalRefused


def validate_arrival(minutes: object, note: object) -> ArrivalCheck:
    """Return the cleaned arrival and note, or the limit that was broken."""
    raise NotImplementedError(
        "validate_arrival: implemented in the Implementation lane"
    )
