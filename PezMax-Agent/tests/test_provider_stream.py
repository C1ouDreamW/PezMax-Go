"""The final text answer must use real provider SSE deltas, not replay chunks."""
import json
import unittest

import httpx

from pezmax_agent.contracts import ProviderConfig
from pezmax_agent.errors import AgentError
from pezmax_agent.provider import ChatCompletionsModel


def sse(*chunks):
    return "".join("data: " + (c if isinstance(c, str) else json.dumps(c)) + "\n\n" for c in chunks).encode()


class ProviderStreamTests(unittest.IsolatedAsyncioTestCase):
    async def run_stream(self, body, on_text=None):
        seen = []

        def handler(request):
            seen.append(request)
            return httpx.Response(200, headers={"Content-Type": "text/event-stream"}, content=body)

        async with httpx.AsyncClient(transport=httpx.MockTransport(handler), trust_env=False) as client:
            model = ChatCompletionsModel(client, ProviderConfig.parse({
                "baseUrl": "http://127.0.0.1:9/v1", "model": "mock-tool-model", "apiKey": "sk-test-secret-123"
            }))
            result = await model.complete([{"role": "user", "content": "hello"}], allow_tools=False, on_text=on_text or (lambda _: None))
        return result, seen

    async def test_real_deltas_arrive_in_order_with_finish_reason(self):
        body = sse(
            {"choices": [{"delta": {"role": "assistant", "content": "第一段"}, "finish_reason": None}]},
            {"choices": [{"delta": {"content": "，第二段"}, "finish_reason": None}]},
            {"choices": [{"delta": {}, "finish_reason": "stop"}]}, "[DONE]",
        )
        live = []
        result, seen = await self.run_stream(body, live.append)
        self.assertEqual("".join(live), "第一段，第二段")
        self.assertEqual(result, {"role": "assistant", "content": "第一段，第二段"})
        self.assertEqual(len(seen), 1)
        self.assertEqual(json.loads(seen[0].content)["stream"], True)
        self.assertEqual(json.loads(seen[0].content)["model"], "mock-tool-model")
        sent = json.loads(seen[0].content)
        self.assertEqual(sent["tool_choice"], "none")
        self.assertTrue(isinstance(sent.get("tools"), list))

    async def test_streamed_tool_call_fragments_assemble_into_message(self):
        body = sse(
            {"choices": [{"delta": {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_1", "type": "function", "function": {"name": "search_resources", "arguments": "{\"kinds\":"}}]}, "finish_reason": None}]},
            {"choices": [{"delta": {"tool_calls": [{"index": 0, "function": {"arguments": "[\"file\"],\"keyword\":\"高数\"}"}}]}, "finish_reason": None}]},
            {"choices": [{"delta": {}, "finish_reason": "tool_calls"}]}, "[DONE]",
        )
        live = []
        result, _ = await self.run_stream(body, live.append)
        self.assertEqual(live, [])
        self.assertEqual(result["content"], "")
        self.assertEqual(result["tool_calls"][0]["id"], "call_1")
        self.assertEqual(result["tool_calls"][0]["function"]["name"], "search_resources")
        self.assertEqual(json.loads(result["tool_calls"][0]["function"]["arguments"]), {"kinds": ["file"], "keyword": "高数"})

    async def test_secret_split_across_deltas_never_leaves_process(self):
        raw = "prefix sk-test-secret-123 suffix"
        chunks = [raw[i:i + 5] for i in range(0, len(raw), 5)]
        body = sse(
            *[{"choices": [{"delta": {"content": part}, "finish_reason": None}]} for part in chunks],
            {"choices": [{"delta": {}, "finish_reason": "stop"}]}, "[DONE]",
        )
        live = []
        result, _ = await self.run_stream(body, live.append)
        joined = "".join(live)
        self.assertNotIn("sk-test-secret-123", joined)
        self.assertNotIn("sk-test-secret-123", result["content"])
        self.assertIn("prefix", joined)
        self.assertIn("suffix", joined)

    async def test_incomplete_stream_and_tool_call_deltas_are_rejected(self):
        tool_call = sse(
            {"choices": [{"delta": {"tool_calls": [{"index": 0}]}, "finish_reason": None}]},
            {"choices": [{"delta": {}, "finish_reason": "tool_calls"}]}, "[DONE]",
        )
        with self.assertRaises(AgentError):
            await self.run_stream(tool_call)
        incomplete = sse({"choices": [{"delta": {"content": "partial"}, "finish_reason": "length"}]}, "[DONE]")
        with self.assertRaises(AgentError):
            await self.run_stream(incomplete)
        cutoff = sse({"choices": [{"delta": {"content": "partial"}, "finish_reason": "stop"}]})
        with self.assertRaises(AgentError):
            await self.run_stream(cutoff)


if __name__ == "__main__":
    unittest.main()
