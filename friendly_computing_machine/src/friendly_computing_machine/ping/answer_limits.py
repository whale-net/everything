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

# Every line break Python recognizes, including Unicode separators.
_LINE_BREAKS = frozenset("\n\r\v\f\x1c\x1d\x1e\x85\u2028\u2029")


def _is_whole_minutes(minutes: object) -> bool:
    return (
        isinstance(minutes, int)
        and not isinstance(minutes, bool)
        and MIN_ARRIVAL_MINUTES <= minutes <= MAX_ARRIVAL_MINUTES
    )


def validate_arrival(minutes: object, note: object) -> ArrivalCheck:
    """Return the cleaned arrival and note, or the limit that was broken."""
    if minutes is not None and not _is_whole_minutes(minutes):
        return ArrivalRefused(
            code=ArrivalLimit.MINUTES,
            text=(
                f"Enter a whole number from {MIN_ARRIVAL_MINUTES} "
                f"to {MAX_ARRIVAL_MINUTES}."
            ),
        )
    if note is None:
        return Arrival(minutes=minutes, note=None)
    if not isinstance(note, str):
        return ArrivalRefused(
            code=ArrivalLimit.NOTE_LINE_BREAK,
            text="A note must be a single line.",
        )
    trimmed = note.strip()
    if not trimmed:
        return Arrival(minutes=minutes, note=None)
    if minutes is None:
        return ArrivalRefused(
            code=ArrivalLimit.NOTE_NEEDS_ARRIVAL,
            text="A note needs an arrival time in minutes.",
        )
    if any(char in _LINE_BREAKS for char in note):
        return ArrivalRefused(
            code=ArrivalLimit.NOTE_LINE_BREAK,
            text="A note must be a single line.",
        )
    if len(trimmed) > MAX_NOTE_LENGTH:
        return ArrivalRefused(
            code=ArrivalLimit.NOTE_TOO_LONG,
            text=f"A note must be at most {MAX_NOTE_LENGTH} characters.",
        )
    return Arrival(minutes=minutes, note=trimmed)
