import json

import httpx

from .contracts import ProviderConfig, assistant_message, redact
from .errors import AgentError
from .http import read_json
from .prompts import system_prompt
from .tools import SEARCH_TOOL


def provider_status(status):
    labels = {
        400: "请求被模型服务拒绝，请确认模型支持工具调用和 Chat Completions",
        401: "API Key 无效，请检查模型设置",
        403: "API Key 没有访问该模型的权限",
        404: "模型或接口路径不存在，请检查接口地址和模型 ID",
        429: "模型服务额度不足或请求过于频繁，请稍后重试",
    }
    return AgentError(labels.get(status, f"模型服务暂不可用（HTTP {status}），请稍后重试"))


class ChatCompletionsModel:
    """Provider adapter; graph and catalog never depend on a vendor SDK."""

    def __init__(self, client: httpx.AsyncClient, config: ProviderConfig):
        self.client, self.config = client, config

    async def complete(self, messages: list[dict], *, allow_tools=True, system=None, tools=None, on_text=None) -> dict:
        config = self.config
        available_tools = [SEARCH_TOOL] if tools is None else tools
        body = {"model": config.model,
                "messages": [{"role": "system", "content": system if system is not None else system_prompt()}, *messages],
                "stream": False}
        # Every graph model call streams when the caller supplies on_text.
        # Text content is forwarded live; tool-call fragments are assembled
        # into a complete assistant message before the graph runs searches.
        if on_text is not None:
            body["stream"] = True
            if available_tools:
                body.update(tools=available_tools, tool_choice="auto" if allow_tools else "none")
            return await self._complete_stream(body, on_text)
        if available_tools:
            body.update(tools=available_tools, tool_choice="auto" if allow_tools else "none")
        try:
            data = await read_json(
                self.client, "POST", f"{config.base_url}/chat/completions",
                headers={"Authorization": f"Bearer {config.api_key}"},
                json=body,
                timeout=60, limit=512 * 1024, status_error=provider_status,
            )
        except httpx.TimeoutException:
            raise AgentError("模型响应超时，请稍后重试") from None
        except httpx.HTTPError:
            raise AgentError("无法连接模型服务，请检查接口地址、网络或系统代理") from None
        choices = data.get("choices")
        choice = choices[0] if isinstance(choices, list) and choices else None
        if not isinstance(choice, dict) or choice.get("finish_reason") in ("length", "content_filter"):
            raise AgentError("模型未返回完整结果，请简化需求后重试")
        # Neither provider exception text nor arbitrary response fields escape.
        return redact(assistant_message(choice.get("message")), [config.api_key])

    async def _complete_stream(self, body: dict, on_text) -> dict:
        config = self.config
        parts, pending, done = [], "", False
        calls, finish = {}, None
        key = config.api_key

        def emit(text):
            safe = redact(text, [key])
            if safe:
                parts.append(safe)
                on_text(safe)

        def release(text, *, final=False):
            # Streaming replacement: keep only a suffix that could still grow
            # into the key. A complete key is replaced before any following
            # character is emitted, so a key split across deltas cannot leak.
            nonlocal pending
            pending += text
            while True:
                position = pending.find(key) if key else -1
                if position >= 0:
                    emit(pending[:position])
                    emit(key)
                    pending = pending[position + len(key):]
                    continue
                keep = 0
                if key and not final:
                    for size in range(min(len(key) - 1, len(pending)), 0, -1):
                        if pending.endswith(key[:size]):
                            keep = size
                            break
                cut = len(pending) - keep
                emit(pending[:cut])
                pending = pending[cut:]
                break

        try:
            async with self.client.stream(
                "POST", f"{config.base_url}/chat/completions",
                headers={"Authorization": f"Bearer {config.api_key}", "Accept": "text/event-stream"},
                json=body, timeout=60,
            ) as response:
                if response.status_code != 200:
                    raise provider_status(response.status_code)
                async for line in response.aiter_lines():
                    line = line.strip()
                    if not line or line.startswith(":"):
                        continue
                    if not line.startswith("data:"):
                        continue
                    data = line[5:].strip()
                    if data == "[DONE]":
                        done = True
                        break
                    try:
                        chunk = json.loads(data)
                    except ValueError:
                        raise AgentError("模型返回格式不正确") from None
                    if not isinstance(chunk, dict):
                        raise AgentError("模型返回格式不正确")
                    if chunk.get("error"):
                        raise AgentError("模型服务暂不可用，请稍后重试")
                    choices = chunk.get("choices")
                    choice = choices[0] if isinstance(choices, list) and choices else None
                    if not isinstance(choice, dict):
                        raise AgentError("模型返回格式不正确")
                    delta = choice.get("delta")
                    if not isinstance(delta, dict) or "function_call" in delta:
                        raise AgentError("模型返回格式不正确")
                    if choice.get("finish_reason") in ("length", "content_filter"):
                        raise AgentError("模型未返回完整结果，请简化需求后重试")
                    if choice.get("finish_reason"):
                        finish = choice.get("finish_reason")
                    for fragment in delta.get("tool_calls") or []:
                        if not isinstance(fragment, dict) or not isinstance(fragment.get("index"), int):
                            raise AgentError("模型工具调用格式不正确")
                        slot = calls.setdefault(fragment["index"], {"id": "", "type": "function",
                            "function": {"name": "", "arguments": ""}})
                        if isinstance(fragment.get("id"), str):
                            slot["id"] += fragment["id"]
                        function = fragment.get("function")
                        if isinstance(function, dict):
                            if isinstance(function.get("name"), str):
                                slot["function"]["name"] += function["name"]
                            if isinstance(function.get("arguments"), str):
                                slot["function"]["arguments"] += function["arguments"]
                    text = delta.get("content")
                    if text is None:
                        continue
                    if not isinstance(text, str):
                        raise AgentError("模型文字格式不正确")
                    if text:
                        release(text)
        except httpx.TimeoutException:
            raise AgentError("模型响应超时，请稍后重试") from None
        except httpx.HTTPError:
            raise AgentError("无法连接模型服务，请检查接口地址、网络或系统代理") from None
        if not done:
            raise AgentError("模型未返回完整结果，请简化需求后重试")
        release("", final=True)
        content = "".join(parts)
        if calls:
            if finish not in ("tool_calls", "stop"):
                raise AgentError("模型未返回完整结果，请简化需求后重试")
            raw = {"role": "assistant", "content": content,
                   "tool_calls": [calls[index] for index in sorted(calls)]}
            return redact(assistant_message(raw), [key])
        if finish not in ("stop", None) or not content:
            raise AgentError("模型未返回完整结果，请简化需求后重试")
        return {"role": "assistant", "content": content}
