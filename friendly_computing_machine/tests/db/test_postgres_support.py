"""Wiring of the real-Postgres test helpers: env contract and exports."""

from friendly_computing_machine.tests import postgres_support


def test_postgres_env_contract_names_are_fixed():
    assert postgres_support.POSTGRES_URL_ENV == "FCM_TEST_POSTGRES_URL"
    assert postgres_support.POSTGRES_REQUIRED_ENV == "FCM_TEST_POSTGRES_REQUIRED"
