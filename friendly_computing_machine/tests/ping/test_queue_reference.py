"""Queue references: round trip, damaged or digit-only text, and a fixed sample that must keep parsing."""

import pytest

from friendly_computing_machine.src.friendly_computing_machine.ping.queue_reference import (
    QueueReference,
    make_queue_reference,
    parse_queue_reference,
)

# made once from the format; these must keep parsing as the same queue and user
FIXED_USER_REFERENCE = "qr1-gqzhyvbqkbeu4r34kuyectcjincq-353118"
FIXED_QUEUE_REFERENCE = "qr1-gqzhy7a-f444a6"


def test_round_trip_queue_only():
    text = make_queue_reference(42)
    assert parse_queue_reference(text) == QueueReference(42)


def test_round_trip_queue_and_slack_user():
    text = make_queue_reference(42, "T0PING", "U0ALICE")
    assert parse_queue_reference(text) == QueueReference(42, "T0PING", "U0ALICE")


def test_reference_always_contains_letters_even_for_digit_only_queue_ids():
    for queue_id in (1, 7, 1234567890):
        text = make_queue_reference(queue_id)
        assert any(c.isalpha() for c in text)
        assert text.isdigit() is False


def test_reference_is_case_insensitive_on_parse():
    text = make_queue_reference(42, "T0PING", "U0ALICE")
    assert parse_queue_reference(text.upper()) == QueueReference(42, "T0PING", "U0ALICE")


def test_reference_is_safe_in_json_and_urls():
    text = make_queue_reference(42, "T0PING", "U0ALICE")
    assert all(c.isalnum() or c == "-" for c in text)


def test_fixed_user_sample_keeps_parsing():
    assert parse_queue_reference(FIXED_USER_REFERENCE) == QueueReference(42, "T0PING", "U0ALICE")
    assert make_queue_reference(42, "T0PING", "U0ALICE") == FIXED_USER_REFERENCE


def test_fixed_queue_sample_keeps_parsing():
    assert parse_queue_reference(FIXED_QUEUE_REFERENCE) == QueueReference(42)
    assert make_queue_reference(42) == FIXED_QUEUE_REFERENCE


def test_digit_only_text_does_not_parse():
    assert parse_queue_reference("42") is None
    assert parse_queue_reference("353118") is None


@pytest.mark.parametrize(
    "damaged",
    [
        "",
        "   ",
        "qr1",
        "not a reference",
        "qr2-" + FIXED_USER_REFERENCE[4:],
        FIXED_USER_REFERENCE[:-1] + ("0" if FIXED_USER_REFERENCE[-1] != "0" else "1"),
        FIXED_USER_REFERENCE[:-6] + "zzzzzz",
        FIXED_USER_REFERENCE[:10] + "Q" + FIXED_USER_REFERENCE[11:],
        FIXED_USER_REFERENCE + "x",
        FIXED_USER_REFERENCE[:-7],
    ],
)
def test_damaged_text_parses_to_none(damaged):
    assert parse_queue_reference(damaged) is None


def test_non_string_input_parses_to_none():
    assert parse_queue_reference(None) is None  # type: ignore[arg-type]
    assert parse_queue_reference(42) is None  # type: ignore[arg-type]


def test_surrounding_whitespace_is_tolerated():
    assert parse_queue_reference(f"  {FIXED_QUEUE_REFERENCE}\n") == QueueReference(42)


def test_make_rejects_bad_queue_ids():
    for bad in (0, -1, True, "42"):
        with pytest.raises(ValueError):
            make_queue_reference(bad)  # type: ignore[arg-type]


def test_make_rejects_half_a_slack_user():
    with pytest.raises(ValueError):
        make_queue_reference(42, "T0PING", None)
    with pytest.raises(ValueError):
        make_queue_reference(42, None, "U0ALICE")


def test_make_rejects_values_that_are_not_slack_ids():
    with pytest.raises(ValueError):
        make_queue_reference(42, "T0 PING", "U0ALICE")
