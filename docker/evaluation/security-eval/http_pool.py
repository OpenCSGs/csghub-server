"""Shared HTTP session setup for the security evaluation clients."""

import logging
import os

import requests
from requests.adapters import HTTPAdapter

logger = logging.getLogger(__name__)

# requests' HTTPAdapter default; keep it as the floor so jobs that run with the
# default parallelism behave exactly as before.
DEFAULT_POOL_SIZE = 10
PARALLEL_ENV = "SECURITY_EVAL_PARALLEL"


def _env_pool_size() -> int:
    """Idle connections the session keeps for the job's parallel workers.

    requests' default adapter holds 10; urllib3 discards (and warns about) the
    connections above that. Only grow the pool, so a job running narrower than
    the default keeps the stock behaviour.
    """
    raw = (os.environ.get(PARALLEL_ENV) or "").strip()
    if not raw:
        return DEFAULT_POOL_SIZE
    try:
        parallel = int(raw)
    except ValueError:
        logger.warning("invalid %s=%s, using %d", PARALLEL_ENV, raw, DEFAULT_POOL_SIZE)
        return DEFAULT_POOL_SIZE
    return max(DEFAULT_POOL_SIZE, parallel)


def build_session() -> requests.Session:
    """Session whose pool fits one connection per parallel worker."""
    session = requests.Session()
    pool_size = _env_pool_size()
    adapter = HTTPAdapter(pool_connections=pool_size, pool_maxsize=pool_size)
    session.mount("http://", adapter)
    session.mount("https://", adapter)
    return session
