import pytest


@pytest.fixture
def queue_api_client():
    """Return a factory: queue_api_client(person_headers=..., credential=...)."""

    def _make(person_headers=None, credential=None):
        raise NotImplementedError("queue_api_client: implemented in the Implementation lane")

    return _make
