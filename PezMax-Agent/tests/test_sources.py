import json
import unittest

from pezmax_agent.graph import run_assistant
from pezmax_agent.knowledge import run_rag
from pezmax_agent.knowledge_schema import SearchInput
from pezmax_agent.platform_knowledge import PlatformKnowledge
from pezmax_agent.sources import append_sources_markdown, sources_from_catalog, sources_from_rag, web_source


def answer(content="完成", calls=None):
    result = {"role": "assistant", "content": content}
    if calls:
        result["tool_calls"] = calls
    return result


def tool(identifier="c1", kind="file", keyword="数学"):
    return {"id": identifier, "type": "function", "function": {
        "name": "search_resources", "arguments": json.dumps({"kinds": [kind], "keyword": keyword})}}


class Model:
    def __init__(self, responses):
        self.responses, self.calls = iter(responses), []

    async def complete(self, messages, *, allow_tools):
        self.calls.append((list(messages), allow_tools))
        return next(self.responses)


class Catalog:
    def __init__(self, resources):
        self.resources = resources

    async def search(self, _arguments):
        metadata = [{key: value for key, value in item.items() if key != 'node'} for item in self.resources]
        return {"resources": self.resources,
                "modelResult": {"resources": metadata, "reports": [{"kind": "file", "shown": len(metadata)}]}}


class SourcesTests(unittest.IsolatedAsyncioTestCase):
    def test_catalog_sources_use_business_identity_and_never_private_node(self):
        resources = [
            {"id": "file-1007", "kind": "file", "title": "高等数学 A 期末试卷",
             "node": {"url": "https://storage.example/presigned?token=secret", "fileInfo": {"remark": "private"}}},
            {"id": "ebook-42", "kind": "ebook", "title": "高数复习资料",
             "node": {"originalData": {"ebookUrl": "https://storage.example/expiring"}}},
            {"id": "bookmark-90", "kind": "bookmark", "title": "卷积神经网络结构",
             "node": {"url": "https://external.example/paper", "description": "private preview"}},
            {"id": "file-1007", "kind": "file", "title": "duplicate resource id"},
            {"id": "file-not-a-number", "kind": "file", "title": "unsafe resource id"},
        ]
        sources = sources_from_catalog(resources)
        self.assertEqual([item['id'] for item in sources], ['s1', 's2', 's3'])
        self.assertEqual(sources[0], {"id": "s1", "kind": "catalog_file", "title": "高等数学 A 期末试卷", "resourceId": "1007"})
        self.assertEqual(sources[1]['kind'], 'catalog_ebook')
        self.assertEqual(sources[1]['resourceId'], '42')
        self.assertEqual(sources[2]['kind'], 'web')
        self.assertEqual(sources[2]['href'], 'https://external.example/paper')
        serialized = json.dumps(sources)
        self.assertNotIn('presigned', serialized)
        self.assertNotIn('private', serialized)
        self.assertNotIn('expiring', serialized)
        self.assertEqual(sources_from_catalog([]), [])

    def test_rag_sources_come_only_from_verified_citations_and_platform_metadata(self):
        platform = {"kind": "file", "id": "1007", "title": "2025高数期末考试", "revision": "a" * 64,
                    "format": "pdf", "subject": "高等数学", "school": "示例大学", "year": 2025}
        local_chunk = {"documentId": "b" * 32, "chunkId": "c" * 32, "location": 3, "title": "个人笔记",
                       "text": "private excerpt"}
        platform_chunk = {"documentId": "d" * 32, "chunkId": "e" * 32, "location": 2,
                          "title": "本地标题", "source": platform, "text": "private excerpt"}
        result = {"answers": [
            {"text": "结构稳定", "citations": [
                {"documentId": "d" * 32, "chunkId": "e" * 32, "location": 2, "quote": "题目"},
                {"documentId": "b" * 32, "chunkId": "c" * 32, "location": 3, "quote": "笔记"},
                {"documentId": "d" * 32, "chunkId": "e" * 32, "location": 2, "quote": "另一处"},
            ]},
        ], "retrieval": {"chunks": [platform_chunk, local_chunk]}}
        sources = sources_from_rag(result)
        self.assertEqual(sources[0], {"id": "s1", "kind": "catalog_file", "title": "2025高数期末考试",
                                      "resourceId": "1007", "revision": "a" * 64, "location": 2})
        self.assertEqual(sources[1], {"id": "s2", "kind": "knowledge", "title": "个人笔记",
                                      "documentId": "b" * 32, "location": 3})
        self.assertNotIn('private excerpt', json.dumps(sources))
        self.assertNotIn('school', json.dumps(sources))
        # No verified answers means no evidence list; no model-supplied source.
        self.assertEqual(sources_from_rag({"answers": [], "retrieval": result["retrieval"]}), [])
        self.assertEqual(sources_from_rag({"answers": [], "retrieval": {}, "sources": [{"title": "made up"}]}), [])

    async def test_catalog_agent_result_has_sources_and_no_false_sources_without_lookup(self):
        resource = {"id": "file-1007", "kind": "file", "title": "高等数学试题结构",
                    "node": {"url": "https://private.example/download", "fileInfo": {"remark": "private"}}}
        model = Model([answer("", [tool()]), answer("高数试卷通常包含计算、证明和应用题。")])
        result = await run_assistant(model, Catalog([resource]), history=[], question="最近几年高数试卷结构")
        self.assertEqual(result['sources'], [{"id": "s1", "kind": "catalog_file",
                                              "title": "高等数学试题结构", "resourceId": "1007"}])
        self.assertNotIn('private.example', json.dumps(result['sources']))
        rendered = append_sources_markdown(result['content'], result['sources'])
        self.assertTrue(rendered.startswith(result['content']))
        self.assertTrue(rendered.rstrip().endswith('- 高等数学试题结构'))
        self.assertIn('**Sources**', rendered)

        no_lookup = await run_assistant(Model([answer("直接回答")]), Catalog([resource]), history=[], question="你好")
        self.assertEqual(no_lookup['sources'], [])
        self.assertEqual(append_sources_markdown(no_lookup['content'], no_lookup['sources']), no_lookup['content'])

    def test_web_source_rejects_unsafe_urls_and_sanitizes_markdown(self):
        self.assertIsNone(web_source('bad', 'javascript:alert(1)'))
        self.assertIsNone(web_source('bad', 'https://user:pass@example.test/private'))
        self.assertIsNone(web_source('bad', 'data:text/html,secret'))
        self.assertIsNone(web_source('bad', 'https://example.test/path?token=secret'))
        self.assertIsNone(web_source('bad', 'https://example.test/path?API_KEY=secret'))
        self.assertIsNone(web_source('', 'https://example.test'))
        source = web_source('A[title]', 'https://example.test/a?q=1')
        self.assertEqual(source, {"id": "s1", "kind": "web", "title": "A[title]",
                                  "href": "https://example.test/a?q=1"})
        rendered = append_sources_markdown('正文', [source])
        self.assertIn('- [A\\[title\\]](<https://example.test/a?q=1>)', rendered)
        self.assertTrue(rendered.rstrip().endswith('https://example.test/a?q=1>)'))

    async def test_verified_rag_run_and_platform_recheck_return_clickable_source_identity(self):
        chunk = {"documentId": "b" * 32, "chunkId": "c" * 32, "location": 4,
                 "title": "个人笔记", "text": "高等数学包含极限、导数、积分与级数。"}

        class Service:
            async def search(self, _query):
                return {"chunks": [chunk], "mode": "keyword", "scannedChunks": 1, "vectorChunks": 0,
                        "partial": False, "fusion": "bm25"}

        class RagModel:
            async def complete(self, *_args, **_kwargs):
                return {"content": json.dumps({"answers": [{"text": "涵盖极限、导数、积分与级数。",
                    "citations": [{"documentId": "b" * 32, "chunkId": "c" * 32, "location": 4,
                                   "quote": "极限、导数、积分与级数"}]}]})}

        result = await run_rag(RagModel(), Service(), SearchInput(question="高数考什么"))
        self.assertEqual(result["sources"], [{"id": "s1", "kind": "knowledge", "title": "个人笔记",
                                              "documentId": "b" * 32, "location": 4}])

        class Store:
            def list_documents(self, _owner):
                return [{"documentId": "b" * 32, "source": {
                    "kind": "file", "id": "1007", "title": "高等数学试卷", "revision": "a" * 64}}]

        enriched = await PlatformKnowledge(None, None, Store(), 'owner').enrich(result)
        self.assertEqual(enriched["sources"], [{"id": "s1", "kind": "catalog_file", "title": "高等数学试卷",
                                                "resourceId": "1007", "revision": "a" * 64, "location": 4}])


if __name__ == '__main__':
    unittest.main()
