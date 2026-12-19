import json
import os

import httpx

from .errors import AgentError


def is_unsupported_ipv6_no_proxy(entry):
    """httpx 0.28.1 cannot parse IPv6 entries from NO_PROXY as proxy bypasses."""
    value = entry.strip()
    return bool(value) and (value.startswith("[") or value.count(":") >= 2)


def normalize_no_proxy_value(value):
    return ",".join(entry.strip() for entry in value.split(",")
                    if entry.strip() and not is_unsupported_ipv6_no_proxy(entry))


def normalize_no_proxy_environment(environment=None):
    """Drop only IPv6 NO_PROXY exceptions; keep valid proxy hosts intact.

    A malformed IPv6 exception makes httpx fail while constructing a client,
    before any request. This function intentionally does not disable proxies.
    """
    env = os.environ if environment is None else environment
    changed = False
    for key in list(env.keys()):
        if key.lower() == "no_proxy":
            cleaned = normalize_no_proxy_value(env.get(key, ""))
            if cleaned != env.get(key):
                env[key] = cleaned
                changed = True
    return changed


async def read_json(client: httpx.AsyncClient, method, url, *, limit, status_error, **kwargs):
    # Streaming enforces the decoded byte cap even with a false Content-Length
    # or compressed responses. Redirects must never forward a bearer credential.
    async with client.stream(method, url, follow_redirects=False, **kwargs) as response:
        if response.status_code != 200:
            raise status_error(response.status_code)
        data = bytearray()
        async for chunk in response.aiter_bytes():
            data.extend(chunk)
            if len(data) > limit:
                raise AgentError("接口返回内容过大，请缩小搜索范围")
        try:
            result = json.loads(data)
        except (ValueError, UnicodeError):
            raise AgentError("接口返回格式不正确") from None
        if not isinstance(result, dict):
            raise AgentError("接口返回格式不正确")
        return result
