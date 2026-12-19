import asyncio
import base64
import io
import json
import unittest
import zipfile

from pezmax_agent.contracts import redact
from pezmax_agent.document_skill import (
    DOCUMENT_TOOL, MAX_DOCUMENTS_PER_TURN, TOOL_NAME, generate_document, parse_request,
    public_document, safe_filename,
)
from pezmax_agent.errors import AgentError
from pezmax_agent.graph import run_assistant


def sample(format):
    return {
        "format": format,
        "title": "离散数学期末复习讲义",
        "subtitle": "图论与组合计数",
        "author": "学习小组",
        "date": "2026-12-19",
        "sections": [
            {
                "heading": "欧拉图判定",
                "body": "### 基本概念\n无向连通图中，欧拉回路经过每条边恰好一次。\n\n**核心定理**：连通图存在欧拉回路的充要条件是每个顶点的度数均为偶数。",
                "bullets": ["欧拉通路恰有两个奇度顶点", "构造算法：Hierholzer 算法", "注意连通性前提"],
                "table": {"headers": ["条件", "结论", "备注"], "rows": [
                    ["全为偶度顶点", "欧拉回路", "连通"], ["恰有两个奇度顶点", "欧拉通路", "从一个奇点出发"]]},
                "callout": "先检查连通性，再统计奇度顶点个数。", "notes": "强调连通性",
            },
            {"heading": "组合计数方法", "body": "排列与组合的区别在于是否考虑顺序。",
             "bullets": ["加法原理", "乘法原理", "容斥原理"]},
        ],
        "references": ["Discrete Mathematics and Its Applications, Kenneth H. Rosen."],
    }


def payload(doc):
    return base64.b64decode(doc["base64"])


class DocumentSkillTest(unittest.TestCase):
    def test_fixed_skill_manifest(self):
        self.assertEqual(TOOL_NAME, "create_document")
        function = DOCUMENT_TOOL["function"]
        self.assertEqual(function["name"], "create_document")
        self.assertEqual(set(function["parameters"]["properties"]["format"]["enum"]), {"docx", "pptx", "xlsx", "md"})
        self.assertIn("学术", function["description"])

    def test_docx_academic_structure_and_style(self):
        from docx import Document
        from docx.oxml.ns import qn
        doc = generate_document(sample("docx"))
        data = payload(doc)
        self.assertEqual(doc["skill"], "academic-documents")
        self.assertEqual(doc["theme"], "academic-clear")
        self.assertEqual(doc["filename"], "离散数学期末复习讲义.docx")
        self.assertEqual(doc["size"], len(data))
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            self.assertIn("word/document.xml", z.namelist())
            self.assertIsNone(z.testzip())
            docxml = z.read("word/document.xml").decode("utf-8")
            self.assertIn("1F365C", docxml.upper())
        d = Document(io.BytesIO(data))
        self.assertAlmostEqual(d.sections[0].page_width.cm, 21.0, places=2)
        self.assertEqual(d.styles["Normal"].font.name, "Cambria")
        self.assertEqual(round(d.sections[0].left_margin.cm, 1), 2.5)
        self.assertIn("离散数学期末复习讲义", [p.text for p in d.paragraphs])
        self.assertIn("1. 欧拉图判定", [p.text for p in d.paragraphs])
        self.assertEqual(len(d.tables), 1)
        self.assertEqual([c.text for c in d.tables[0].rows[0].cells], ["条件", "结论", "备注"])
        self.assertEqual([c.text for c in d.tables[0].rows[1].cells], ["全为偶度顶点", "欧拉回路", "连通"])
        normal_rpr = d.styles["Normal"].element.get_or_add_rPr()
        self.assertEqual(normal_rpr.rFonts.get(qn("w:eastAsia")), "SimSun")
        self.assertEqual(d.core_properties.author, "学习小组")
        self.assertIn("PAGE", d.sections[0].footer._element.xml)

    def test_pptx_academic_theme_and_notes(self):
        from pptx import Presentation
        from pptx.util import Inches
        doc = generate_document(sample("pptx"))
        self.assertEqual(doc["filename"], "离散数学期末复习讲义.pptx")
        prs = Presentation(io.BytesIO(payload(doc)))
        self.assertEqual(prs.slide_width, Inches(13.333))
        self.assertEqual(prs.slide_height, Inches(7.5))
        self.assertEqual(len(prs.slides), 3)
        cover = "\n".join(sh.text for sh in prs.slides[0].shapes if sh.has_text_frame)
        self.assertIn("离散数学期末复习讲义", cover)
        self.assertIn("图论与组合计数", cover)
        slide = prs.slides[1]
        text = "\n".join(sh.text for sh in slide.shapes if sh.has_text_frame)
        self.assertNotIn("###", text)
        self.assertIn("核心定理", text)
        self.assertIn("欧拉通路恰有两个奇度顶点", text)
        self.assertEqual(slide.notes_slide.notes_text_frame.text, "强调连通性")
        tables = [sh.table for sh in slide.shapes if sh.has_table]
        self.assertEqual(len(tables), 1)
        self.assertEqual(tables[0].cell(0, 0).text, "条件")
        self.assertEqual(tables[0].cell(1, 1).text, "欧拉回路")
        self.assertEqual(tables[0].cell(0, 0).fill.fore_color.rgb.__str__(), "1F365C")
        self.assertEqual(tables[0].cell(0, 0).text_frame.paragraphs[0].runs[0].font.color.rgb.__str__(), "FFFFFF")
        self.assertEqual(prs.core_properties.title, "离散数学期末复习讲义")

    def test_pptx_splits_long_bullets_and_tables_and_sanitizes_markdown(self):
        spec = sample("pptx")
        spec["sections"] = [{"heading": "长节", "bullets": [f"要点 {i}" for i in range(12)],
            "table": {"headers": ["A", "B"], "rows": [[str(i), f"值 {i}"] for i in range(17)]}}]
        doc = generate_document(spec)
        prs = __import__("pptx").Presentation(io.BytesIO(payload(doc)))
        # 12 bullets -> 2 bullet chunks, 17 rows -> 3 table slides; paired as continuation slides.
        self.assertEqual(len(prs.slides), 4)
        slides = list(prs.slides)
        for slide in slides[1:]:
            self.assertTrue(any(sh.has_table for sh in slide.shapes))
        titles = ["\n".join(sh.text for sh in s.shapes if sh.has_text_frame) for s in slides[1:]]
        self.assertIn("长节（续）", titles[1])

    def test_markdown_frontmatter_math_tables_and_no_html_injection(self):
        spec = sample("md")
        spec["sections"][0]["body"] = "$x^2+y^2=z^2$\n\n<script>alert(1)</script>\n\n| a | b |"
        spec["sections"][0]["table"]["rows"] = [["a|b", "line break"]]
        doc = generate_document(spec)
        text = payload(doc).decode("utf-8")
        self.assertTrue(text.startswith("---\n"))
        self.assertIn('title: "离散数学期末复习讲义"', text)
        self.assertIn("format: academic-document", text)
        self.assertIn("$x^2+y^2=z^2$", text)
        self.assertIn("<script>alert(1)</script>", text)  # markdown is plain text, not HTML output
        self.assertIn("| a\\|b | line break |", text)
        self.assertIn("## 参考文献", text)
        self.assertEqual(doc["mediaType"], "text/markdown")

    def test_xlsx_sheets_freeze_filter_academic_style_and_formula_injection(self):
        from openpyxl import load_workbook
        spec = sample("xlsx")
        spec["sections"][1]["bullets"] = ["=HYPERLINK(\"http://evil\",\"click\")", "+1+1", "@SUM(A1:A2)", "-2"]
        spec["sections"][1]["table"] = {"headers": ["标签", "值"], "rows": [["=1+1", "正常"], ["文本", "@cmd"]]}
        doc = generate_document(spec)
        wb = load_workbook(io.BytesIO(payload(doc)), data_only=False)
        self.assertEqual(wb.sheetnames[0], "目录")
        self.assertIn("组合计数方法", wb.sheetnames)
        self.assertIn("参考文献", wb.sheetnames)
        cover = wb["目录"]
        self.assertFalse(cover.sheet_view.showGridLines)
        self.assertEqual(cover.freeze_panes, "A5")
        self.assertEqual(cover["A4"].value, "序号")
        self.assertEqual(cover["A1"].value, "离散数学期末复习讲义")
        sec = wb["组合计数方法"]
        self.assertFalse(sec.sheet_view.showGridLines)
        self.assertEqual(sec.freeze_panes, "A5")
        self.assertEqual(sec.auto_filter.ref, "A4:B6")
        self.assertIsNotNone(sec["A4"].fill.fgColor.rgb)
        cells = {str(cell.value): cell for row in sec.iter_rows() for cell in row if cell.value is not None}
        danger = [cell for cell in cells.values() if isinstance(cell.value, str) and cell.value[:1] in "=+-@"]
        self.assertGreaterEqual(len(danger), 2)
        for cell in danger:
            self.assertEqual(cell.data_type, "s", cell.value)
        self.assertTrue(any(str(value).endswith("=HYPERLINK(\"http://evil\",\"click\")") for value in cells))
        self.assertTrue(any(str(value).startswith("•  =HYPERLINK") for value in cells))
        self.assertEqual(wb.properties.title, "离散数学期末复习讲义")

    def test_validation_limits_and_sanitized_filename(self):
        spec = sample("docx")
        spec["filename"] = "../../con:秘/密?.docx"
        doc = generate_document(spec)
        self.assertEqual(doc["filename"], "con_秘_密.docx")
        self.assertTrue(doc["filename"].endswith(".docx"))
        self.assertEqual(safe_filename(parse_request({**sample("md"), "filename": "CON"})), "_CON.md")
        invalid = [
            {**sample("docx"), "format": "exe"}, {**sample("docx"), "title": ""},
            {**sample("docx"), "title": "x\nnewline"}, {**sample("docx"), "sections": []},
            {**sample("docx"), "subtitle": "x" * 301},
            {**sample("docx"), "sections": [{"heading": "x", "bullets": ["a"] * 13}]},
            {**sample("docx"), "sections": [{"heading": "x", "table": {"headers": [],
                "rows": []}}]},
            {**sample("docx"), "sections": [{"heading": "x", "table": {"headers": ["a", "b"],
                "rows": [["1", "2", "3"]]}}]},
            {**sample("docx"), "unexpected": True},
            {**sample("docx"), "title": "hidden\x00byte"},
            {**sample("docx"), "references": ["r"] * 51},
        ]
        for value in invalid:
            with self.subTest(value=str(value)[:90]):
                with self.assertRaises(AgentError) as ctx:
                    generate_document(value)
                self.assertEqual(ctx.exception.code, "invalid_document")
                self.assertNotIn("http", str(ctx.exception))
        limit = {**sample("md"), "references": []}
        limit["sections"] = [{"heading": "a", "body": "x" * 6000} for _ in range(14)]
        with self.assertRaises(AgentError):
            generate_document(limit)
        with self.assertRaises(AgentError):
            generate_document(sample("docx"), existing=MAX_DOCUMENTS_PER_TURN)

    def test_public_metadata_never_exposes_bytes_and_redaction_preserves_bytes(self):
        doc = generate_document(sample("md"))
        meta = public_document(doc)
        self.assertNotIn("base64", meta)
        self.assertEqual(meta["id"], doc["id"])
        fake = {**doc, "base64": doc["base64"]}
        out = redact({"content": "key secret-token", "documents": [fake]}, ["secret-token"])
        self.assertEqual(out["content"], "key [已隐藏密钥]")
        self.assertEqual(out["documents"][0]["base64"], doc["base64"])
        self.assertEqual(payload(out["documents"][0]), payload(doc))

    def test_graph_exposes_fixed_tool_and_returns_generated_document(self):
        class FakeModel:
            def __init__(self):
                self.tools = None
                self.calls = 0

            async def complete(self, messages, *, allow_tools=True, tools=None):
                self.calls += 1
                self.tools = tools
                if self.calls == 1:
                    self.assert_tools(tools)
                    return {"role": "assistant", "content": "", "tool_calls": [{
                        "id": "call_doc", "type": "function",
                        "function": {"name": "create_document", "arguments": json.dumps(sample("md"))}}]}
                # Follow-up messages contain only safe filename metadata from the tool.
                tool_message = next(m for m in reversed(messages) if m["role"] == "tool")
                tool_result = json.loads(tool_message["content"])
                self.assert_result(tool_result)
                return {"role": "assistant", "content": "已生成《离散数学期末复习讲义.md》。"}

            def assert_tools(self, tools):
                if [t["function"]["name"] for t in tools] != ["search_resources", "create_document"]:
                    raise AssertionError("unexpected fixed tool set")

            def assert_result(self, result):
                if not result["ok"] or result["document"]["filename"] != "离散数学期末复习讲义.md" or "base64" in result["document"]:
                    raise AssertionError("unsafe document metadata returned to model")

        class NoCatalog:
            async def search(self, arguments):
                raise AssertionError("document request must not search catalog")

        model = FakeModel()
        progress = []
        result = asyncio.run(run_assistant(model, NoCatalog(), history=[], question="帮我做一份离散数学复习笔记",
                                          on_progress=progress.append))
        self.assertEqual(result["content"], "已生成《离散数学期末复习讲义.md》。")
        self.assertEqual(len(result["documents"]), 1)
        self.assertTrue(payload(result["documents"][0]).decode("utf-8").startswith("---\n"))
        self.assertIn("正在生成本机学术文档", json.dumps(progress, ensure_ascii=False))
        self.assertEqual(model.calls, 2)

    def test_invalid_model_document_arguments_return_safe_error_to_model(self):
        bad = {**sample("pptx"), "filename": "/etc/passwd"}
        bad["format"] = "exe"

        class FakeModel:
            def __init__(self):
                self.calls = 0
                self.tool_result = None

            async def complete(self, messages, *, allow_tools=True, tools=None):
                self.calls += 1
                if self.calls == 1:
                    return {"role": "assistant", "content": "", "tool_calls": [{
                        "id": "call_bad", "type": "function",
                        "function": {"name": "create_document", "arguments": json.dumps(bad)}}]}
                self.tool_result = json.loads(next(m for m in reversed(messages) if m["role"] == "tool")["content"])
                return {"role": "assistant", "content": "未能生成文档，请检查参数。"}

        model = FakeModel()
        result = asyncio.run(run_assistant(model, None, history=[], question="生成文档"))
        self.assertIn("无效", model.tool_result["error"])
        self.assertEqual(result["documents"], [])
        self.assertNotIn("passwd", json.dumps(model.tool_result, ensure_ascii=False))


if __name__ == "__main__":
    unittest.main()
