"""Fixed academic-documents skill for the study assistant.

The model can only submit a bounded document specification. This local skill
validates it and generates native, editable Office files or plain Markdown; it
never accepts paths, URLs, templates, macros, images or credentials. Output is
returned as metadata plus base64 bytes for the trusted desktop host to stage.
"""
from __future__ import annotations

import base64
import hashlib
import io
import json
import re
import unicodedata
from dataclasses import dataclass
from datetime import date
from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, StrictStr, field_validator

from .errors import AgentError

SKILL_NAME = "academic-documents"
SKILL_VERSION = "1.0.0"
TOOL_NAME = "create_document"
# Keeps one result line (generated base64 + JSON metadata) below the desktop
# process's 8 MiB NDJSON line limit; three documents still fit its 32 MiB total.
MAX_DOCUMENT_BYTES = 4 * 1024 * 1024
MAX_DOCUMENTS_PER_TURN = 3
MAX_TOTAL_CHARS = 80000

# Shared restrained academic palette. No external theme/font files are fetched.
NAVY = "1F365C"
TEAL = "2B6F73"
INK = "233247"
MUTED = "5D6D80"
LINE = "C9D5E2"
PALE = "EEF3F8"
PALE_TEAL = "E9F3F2"
PAPER = "FBFCFE"

MIME = {
    "docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    "pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    "xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    "md": "text/markdown",
}
EXT = {"docx": ".docx", "pptx": ".pptx", "xlsx": ".xlsx", "md": ".md"}


@dataclass(frozen=True)
class FixedSkill:
    name: str
    version: str
    tool: str
    formats: tuple[str, ...]
    theme: str
    local_only: bool = True


ACADEMIC_DOCUMENT_SKILL = FixedSkill(
    name=SKILL_NAME, version=SKILL_VERSION, tool=TOOL_NAME,
    formats=("docx", "pptx", "xlsx", "md"), theme="academic-clear",
)

# JSON Schema subset used by the existing OpenAI-compatible function tool.
DOCUMENT_TOOL = {
    "type": "function",
    "function": {
        "name": TOOL_NAME,
        "description": (
            "在用户本机创建并返回可下载的原生学术文档（docx 报告/讲义、pptx 演示、md 笔记/提纲、xlsx 表格）。"
            "仅在用户明确要求制作、导出或保存一份文档时调用；普通问答不要调用。"
            "必须一次提交完整内容。默认学术风格：清晰、简约、易读，深海军蓝标题、克制青灰强调、"
            "无衬线标题、衬线正文、规范表格与页脚。不要编造参考文献；没有真实来源时省略 references。"
            "不要承诺未生成的文件；调用后根据返回的 filename/大小如实报告。"
            "正文可包含 Markdown 行内 **加粗**、`代码`、$数学公式$；body 中另起一行的 '- ' 为项目符号，'### ' 为子标题。"
            "PPTX 每个 section 是一页，建议 1 句引导 body + 3~6 条 bullets，可选 table（≤8 行）和 notes；"
            "DOCX 每个 section 是一节，body 可较长；XLSX 每节生成一个工作表，table 为表格、无 table 时 bullets/body 写成要点表；"
            "MD 输出带元数据的学术 Markdown，保留公式与表格。一次调用只生成一个文件；需要多个文件时分多次调用。"
        ),
        "parameters": {
            "type": "object",
            "additionalProperties": False,
            "required": ["format", "title", "sections"],
            "properties": {
                "format": {"type": "string", "enum": ["docx", "pptx", "xlsx", "md"]},
                "title": {"type": "string", "description": "文档标题，单行≤200字"},
                "subtitle": {"type": "string", "description": "可选副标题，单行≤300字"},
                "author": {"type": "string", "description": "可选作者/整理者，单行≤120字"},
                "date": {"type": "string", "description": "可选日期文本，单行≤40字，如 2026-12-19"},
                "language": {"type": "string", "enum": ["zh", "en"], "description": "默认 zh"},
                "filename": {"type": "string", "description": "可选文件名（无路径，工具会清理非法字符并加扩展名）"},
                "sections": {
                    "type": "array", "minItems": 1, "maxItems": 30,
                    "items": {
                        "type": "object", "additionalProperties": False, "required": ["heading"],
                        "properties": {
                            "heading": {"type": "string", "description": "节标题/幻灯片标题，单行≤160字"},
                            "body": {"type": "string", "description": "段落正文；可用空行分段、### 子标题、- 列表行、**粗体**、$公式$。"},
                            "bullets": {"type": "array", "maxItems": 12, "items": {"type": "string"}},
                            "callout": {"type": "string", "description": "可选提示/结论框，≤500字"},
                            "table": {
                                "type": "object", "additionalProperties": False, "required": ["headers"],
                                "properties": {
                                    "headers": {"type": "array", "minItems": 1, "maxItems": 8, "items": {"type": "string"}},
                                    "rows": {"type": "array", "maxItems": 40, "items": {"type": "array", "items": {"type": "string"}}},
                                },
                            },
                            "notes": {"type": "string", "description": "PPTX 演讲者备注，≤1500字；其他格式忽略"},
                        },
                    },
                },
                "references": {"type": "array", "maxItems": 50, "items": {"type": "string"}},
                "callout": {"type": "string", "description": "可选全文总结/关键词框，≤500字"},
            },
        },
    },
}


def _clean(value: str) -> str:
    return value.replace("\r\n", "\n").replace("\r", "\n").strip()


def _line(value: str, name: str, max_chars: int, *, required=False) -> str:
    value = _clean(value)
    if (required and not value) or len(value) > max_chars or "\n" in value or _control(value):
        raise ValueError(f"{name} invalid")
    return value


def _control(value: str) -> bool:
    return any((ord(ch) < 32 and ch not in "\n\t") or ord(ch) == 127 for ch in value)


def _block(value: str, name: str, max_chars: int) -> str:
    value = _clean(value)
    if len(value) > max_chars or _control(value):
        raise ValueError(f"{name} invalid")
    return value


class DocumentTable(BaseModel):
    model_config = ConfigDict(extra="forbid")
    headers: list[StrictStr] = Field(min_length=1, max_length=8)
    rows: list[list[StrictStr]] = Field(default_factory=list, max_length=40)

    @field_validator("headers")
    @classmethod
    def _headers(cls, value):
        out = [_line(v, "table header", 120, required=True) for v in value]
        if len(out) > 8:
            raise ValueError("too many columns")
        return out

    @field_validator("rows")
    @classmethod
    def _rows(cls, value):
        out = []
        for row in value:
            out.append([_line(cell, "table cell", 400) for cell in row])
        return out

    def normalized_rows(self):
        width = len(self.headers)
        result = []
        for row in self.rows:
            if len(row) > width:
                raise ValueError("table row has too many cells")
            result.append([*row, *([""] * (width - len(row)))])
        return result


class DocumentSection(BaseModel):
    model_config = ConfigDict(extra="forbid")
    heading: StrictStr = Field(min_length=1, max_length=160)
    body: StrictStr = Field(default="", max_length=6000)
    bullets: list[StrictStr] = Field(default_factory=list, max_length=12)
    callout: StrictStr = Field(default="", max_length=500)
    table: DocumentTable | None = None
    notes: StrictStr = Field(default="", max_length=1500)

    @field_validator("heading")
    @classmethod
    def _heading(cls, value):
        return _line(value, "heading", 160, required=True)

    @field_validator("body")
    @classmethod
    def _body(cls, value):
        return _block(value, "body", 6000)

    @field_validator("bullets")
    @classmethod
    def _bullets(cls, value):
        return [_block(v, "bullet", 500) for v in value if _block(v, "bullet", 500)]

    @field_validator("callout")
    @classmethod
    def _callout(cls, value):
        return _block(value, "callout", 500)

    @field_validator("notes")
    @classmethod
    def _notes(cls, value):
        return _block(value, "notes", 1500)


class DocumentSpec(BaseModel):
    model_config = ConfigDict(extra="forbid")
    format: Literal["docx", "pptx", "xlsx", "md"]
    title: StrictStr = Field(min_length=1, max_length=200)
    subtitle: StrictStr = Field(default="", max_length=300)
    author: StrictStr = Field(default="", max_length=120)
    date: StrictStr = Field(default="", max_length=40)
    language: Literal["zh", "en"] = "zh"
    filename: StrictStr = Field(default="", max_length=120)
    sections: list[DocumentSection] = Field(min_length=1, max_length=30)
    references: list[StrictStr] = Field(default_factory=list, max_length=50)
    callout: StrictStr = Field(default="", max_length=500)

    @field_validator("title")
    @classmethod
    def _title(cls, value):
        return _line(value, "title", 200, required=True)

    @field_validator("subtitle")
    @classmethod
    def _subtitle(cls, value):
        return _line(value, "subtitle", 300)

    @field_validator("author")
    @classmethod
    def _author(cls, value):
        return _line(value, "author", 120)

    @field_validator("date")
    @classmethod
    def _date(cls, value):
        return _line(value, "date", 40)

    @field_validator("filename")
    @classmethod
    def _filename(cls, value):
        return _line(value, "filename", 120)

    @field_validator("references")
    @classmethod
    def _references(cls, value):
        return [_block(v, "reference", 500) for v in value if _block(v, "reference", 500)]

    @field_validator("callout")
    @classmethod
    def _callout(cls, value):
        return _block(value, "callout", 500)


def parse_request(value) -> DocumentSpec:
    if not isinstance(value, dict):
        raise AgentError("文档生成参数无效，请提供格式、标题和章节内容", "invalid_document")
    try:
        spec = DocumentSpec.model_validate(value)
        for section in spec.sections:
            if section.table is not None:
                section.table.normalized_rows()
        total = (
            len(spec.title) + len(spec.subtitle) + len(spec.author) + len(spec.callout)
            + sum(len(s.body) + len(s.callout) + len(s.notes)
                  + sum(len(b) for b in s.bullets)
                  + (sum(len(h) for h in s.table.headers) + sum(len(c) for row in (s.table.normalized_rows() if s.table else []) for c in row) if s.table else 0)
                  for s in spec.sections)
            + sum(len(r) for r in spec.references)
        )
        if total > MAX_TOTAL_CHARS:
            raise ValueError("document content too large")
    except (ValueError, TypeError):
        raise AgentError("文档生成参数无效，请检查格式、标题、内容长度或表格列数", "invalid_document") from None
    return spec


def safe_filename(spec: DocumentSpec) -> str:
    base = spec.filename.strip()
    ext = EXT[spec.format]
    if base.lower().endswith(ext):
        base = base[:-len(ext)]
    base = unicodedata.normalize("NFC", base or spec.title)
    base = re.sub(r"[^\w\u3400-\u9fff .()\-]+", "_", base)
    base = re.sub(r"\s+", " ", base).strip(" ._-")[:90].strip(" ._-") or "academic-document"
    if base.upper() in {"CON", "PRN", "AUX", "NUL", *(f"COM{i}" for i in range(1, 10)), *(f"LPT{i}" for i in range(1, 10))}:
        base = "_" + base
    try:
        base.encode("utf-8")
    except UnicodeEncodeError:
        base = "academic-document"
    return base + ext


def _meta(spec: DocumentSpec) -> tuple[str, str]:
    when = spec.date or date.today().isoformat()
    return when, spec.author


# ------------------------------- DOCX -------------------------------
def _docx_font(run, *, latin="Cambria", east="SimSun", size=10.5, bold=False, italic=False, color=INK):
    from docx.oxml.ns import qn
    from docx.shared import Pt, RGBColor

    run.font.name = latin
    run.font.size = Pt(size)
    run.font.bold = bold
    run.font.italic = italic
    run.font.color.rgb = RGBColor.from_string(color)
    rpr = run._element.get_or_add_rPr()
    fonts = rpr.rFonts
    if fonts is None:
        fonts = rpr.get_or_add_rFonts()
    fonts.set(qn("w:ascii"), latin)
    fonts.set(qn("w:hAnsi"), latin)
    fonts.set(qn("w:eastAsia"), east)
    fonts.set(qn("w:cs"), latin)


def _docx_style_font(style, *, latin, east, size, bold=False, color=INK):
    from docx.oxml.ns import qn
    from docx.shared import Pt, RGBColor

    style.font.name = latin
    style.font.size = Pt(size)
    style.font.bold = bold
    style.font.color.rgb = RGBColor.from_string(color)
    rpr = style.element.get_or_add_rPr()
    fonts = rpr.rFonts
    if fonts is None:
        fonts = rpr.get_or_add_rFonts()
    fonts.set(qn("w:ascii"), latin)
    fonts.set(qn("w:hAnsi"), latin)
    fonts.set(qn("w:eastAsia"), east)
    fonts.set(qn("w:cs"), latin)


def _docx_shading(element, fill):
    from docx.oxml import OxmlElement
    from docx.oxml.ns import qn

    shd = OxmlElement("w:shd")
    shd.set(qn("w:val"), "clear")
    shd.set(qn("w:color"), "auto")
    shd.set(qn("w:fill"), fill)
    element.append(shd)


def _docx_border(paragraph, *, side="bottom", color=LINE, size=8, space=4):
    from docx.oxml import OxmlElement
    from docx.oxml.ns import qn

    ppr = paragraph._p.get_or_add_pPr()
    borders = ppr.find(qn("w:pBdr"))
    if borders is None:
        borders = OxmlElement("w:pBdr")
        ppr.append(borders)
    edge = OxmlElement(f"w:{side}")
    edge.set(qn("w:val"), "single")
    edge.set(qn("w:sz"), str(size))
    edge.set(qn("w:space"), str(space))
    edge.set(qn("w:color"), color)
    borders.append(edge)


def _docx_inline(paragraph, text, *, size=10.5, color=INK, bold=False, italic=False):
    tokens = re.split(r"(\*\*[^*]+\*\*|`[^`]+`)", text)
    for token in tokens:
        if not token:
            continue
        if token.startswith("**") and token.endswith("**") and len(token) > 4:
            run = paragraph.add_run(token[2:-2])
            _docx_font(run, size=size, bold=True, italic=italic, color=color)
        elif token.startswith("`") and token.endswith("`") and len(token) > 2:
            run = paragraph.add_run(token[1:-1])
            _docx_font(run, latin="Consolas", east="SimSun", size=size - 0.5, bold=bold, italic=italic, color=TEAL)
        else:
            run = paragraph.add_run(token)
            _docx_font(run, size=size, bold=bold, italic=italic, color=color)


def _docx_heading(doc, text, level=1):
    from docx.shared import Pt

    p = doc.add_paragraph(style=f"Heading {level}")
    if level == 1:
        before, after, size = 18, 8, 15
    elif level == 2:
        before, after, size = 12, 5, 12
    else:
        before, after, size = 10, 4, 11
    p.paragraph_format.space_before = Pt(before)
    p.paragraph_format.space_after = Pt(after)
    p.paragraph_format.keep_with_next = True
    _docx_inline(p, text, size=size, bold=True, color=NAVY if level < 3 else INK)
    for run in p.runs:
        _docx_font(run, latin="Calibri", east="Microsoft YaHei", size=size, bold=True,
                   color=NAVY if level < 3 else INK)
    _docx_border(p, side="bottom", color=("B8C8D8" if level == 1 else "DDE5EE"), size=(6 if level == 1 else 4), space=3)
    return p


def _docx_callout(doc, text):
    from docx.shared import Pt

    p = doc.add_paragraph()
    p.paragraph_format.left_indent = Pt(8)
    p.paragraph_format.right_indent = Pt(8)
    p.paragraph_format.space_before = Pt(6)
    p.paragraph_format.space_after = Pt(8)
    ppr = p._p.get_or_add_pPr()
    _docx_shading(ppr, PALE_TEAL)
    _docx_border(p, side="left", color=TEAL, size=18, space=8)
    _docx_inline(p, text, size=10, color="214B4E")


def _docx_paragraph_text(doc, block):
    from docx.shared import Pt

    for raw in block.split("\n"):
        line = raw.rstrip()
        stripped = line.strip()
        if not stripped:
            p = doc.add_paragraph()
            p.paragraph_format.space_after = Pt(3)
            continue
        if stripped.startswith("### "):
            _docx_heading(doc, stripped[4:].strip(), 2)
            continue
        if stripped.startswith("#### "):
            _docx_heading(doc, stripped[5:].strip(), 3)
            continue
        bullet = re.match(r"^[-*]\s+(.+)$", stripped)
        numbered = re.match(r"^(\d+)[.、)]\s+(.+)$", stripped)
        p = doc.add_paragraph()
        if bullet or numbered:
            p.paragraph_format.left_indent = Pt(21)
            p.paragraph_format.first_line_indent = Pt(-12)
            p.paragraph_format.space_after = Pt(3)
            p.paragraph_format.line_spacing = 1.38
            prefix = "•  " if bullet else f"{numbered.group(1)}.  "
            _docx_inline(p, prefix + (bullet.group(1) if bullet else numbered.group(2)))
        else:
            p.paragraph_format.first_line_indent = Pt(21)
            _docx_inline(p, stripped)


def _docx_table(doc, table):
    from docx.enum.table import WD_TABLE_ALIGNMENT, WD_CELL_VERTICAL_ALIGNMENT
    from docx.enum.text import WD_ALIGN_PARAGRAPH
    from docx.oxml import OxmlElement
    from docx.oxml.ns import qn
    from docx.shared import Pt

    rows = table.normalized_rows()
    width = len(table.headers)
    t = doc.add_table(rows=1 + len(rows), cols=width)
    t.style = "Table Grid"
    t.alignment = WD_TABLE_ALIGNMENT.CENTER
    t.autofit = True
    for col, header in enumerate(table.headers):
        cell = t.rows[0].cells[col]
        cell.vertical_alignment = WD_CELL_VERTICAL_ALIGNMENT.CENTER
        p = cell.paragraphs[0]
        p.alignment = WD_ALIGN_PARAGRAPH.CENTER
        p.paragraph_format.space_after = Pt(0)
        _docx_inline(p, header, size=9.5, color="FFFFFF", bold=True)
        for run in p.runs:
            _docx_font(run, latin="Calibri", east="Microsoft YaHei", size=9.5, bold=True, color="FFFFFF")
        tcpr = cell._tc.get_or_add_tcPr()
        _docx_shading(tcpr, NAVY)
    trpr = t.rows[0]._tr.get_or_add_trPr()
    header_flag = OxmlElement("w:tblHeader")
    header_flag.set(qn("w:val"), "true")
    trpr.append(header_flag)
    cant = OxmlElement("w:cantSplit")
    trpr.append(cant)
    for r, row in enumerate(rows, start=1):
        for c, value in enumerate(row):
            cell = t.rows[r].cells[c]
            cell.vertical_alignment = WD_CELL_VERTICAL_ALIGNMENT.CENTER
            p = cell.paragraphs[0]
            p.paragraph_format.space_after = Pt(0)
            p.paragraph_format.line_spacing = 1.25
            _docx_inline(p, value, size=9.5, color=INK)
            if r % 2 == 0:
                _docx_shading(cell._tc.get_or_add_tcPr(), "F4F7FA")
            trpr = t.rows[r]._tr.get_or_add_trPr()
            trpr.append(OxmlElement("w:cantSplit"))
    after = doc.add_paragraph()
    after.paragraph_format.space_after = Pt(3)
    after.paragraph_format.line_spacing = 1.0
    return t


def _docx_field(paragraph, field, size=8.5):
    from docx.oxml import OxmlElement
    from docx.oxml.ns import qn

    run = paragraph.add_run()
    _docx_font(run, latin="Calibri", east="Microsoft YaHei", size=size, color=MUTED)
    fld = OxmlElement("w:fldSimple")
    fld.set(qn("w:instr"), field)
    r = OxmlElement("w:r")
    rpr = OxmlElement("w:rPr")
    color = OxmlElement("w:color")
    color.set(qn("w:val"), MUTED)
    rpr.append(color)
    r.append(rpr)
    t = OxmlElement("w:t")
    t.text = "1"
    r.append(t)
    fld.append(r)
    paragraph._p.append(fld)


def generate_docx(spec: DocumentSpec) -> bytes:
    from docx import Document
    from docx.enum.text import WD_ALIGN_PARAGRAPH
    from docx.oxml import OxmlElement
    from docx.oxml.ns import qn
    from docx.shared import Cm, Pt, RGBColor

    doc = Document()
    section = doc.sections[0]
    section.page_width, section.page_height = Cm(21), Cm(29.7)
    section.top_margin = section.bottom_margin = Cm(2.4)
    section.left_margin = section.right_margin = Cm(2.5)
    section.header_distance = section.footer_distance = Cm(1.15)
    normal = doc.styles["Normal"]
    _docx_style_font(normal, latin="Cambria", east="SimSun", size=10.5, color=INK)
    normal.paragraph_format.line_spacing = 1.5
    normal.paragraph_format.space_after = Pt(6)
    for level in (1, 2, 3):
        _docx_style_font(doc.styles[f"Heading {level}"], latin="Calibri", east="Microsoft YaHei",
                         size=(15 if level == 1 else 12 if level == 2 else 11), bold=True, color=NAVY)

    when, author = _meta(spec)
    # Running header and page number footer are quiet and useful when printed.
    header = section.header.paragraphs[0]
    header.alignment = WD_ALIGN_PARAGRAPH.RIGHT
    _docx_inline(header, spec.title[:90], size=8.5, color="8493A5")
    _docx_border(header, side="bottom", color="DCE4ED", size=4, space=3)
    footer = section.footer.paragraphs[0]
    footer.alignment = WD_ALIGN_PARAGRAPH.CENTER
    pre = footer.add_run("—  ")
    _docx_font(pre, size=8.5, color=MUTED)
    _docx_field(footer, "PAGE", 8.5)
    post = footer.add_run("  —")
    _docx_font(post, size=8.5, color=MUTED)

    # Cover title block: editorial, restrained, no office-template decoration.
    kicker = doc.add_paragraph()
    kicker.paragraph_format.space_before = Pt(22)
    kicker.paragraph_format.space_after = Pt(7)
    label = "ACADEMIC DOCUMENT" if spec.language == "en" else "学 术 文 档"
    _docx_inline(kicker, label, size=8, color=TEAL, bold=True)
    p = doc.add_paragraph()
    p.paragraph_format.space_before = Pt(0)
    p.paragraph_format.space_after = Pt(8)
    p.paragraph_format.line_spacing = 1.2
    _docx_font(p.add_run(spec.title), latin="Calibri", east="Microsoft YaHei", size=24, bold=True, color=NAVY)
    if spec.subtitle:
        p = doc.add_paragraph()
        p.paragraph_format.space_after = Pt(10)
        p.paragraph_format.line_spacing = 1.35
        _docx_font(p.add_run(spec.subtitle), size=13, color=MUTED)
    rule = doc.add_paragraph()
    rule.paragraph_format.space_before = Pt(2)
    rule.paragraph_format.space_after = Pt(8)
    _docx_border(rule, side="bottom", color=NAVY, size=10, space=1)
    meta_bits = [bit for bit in (author, when) if bit]
    if meta_bits:
        p = doc.add_paragraph()
        p.paragraph_format.space_after = Pt(16)
        _docx_font(p.add_run("   ·   ".join(meta_bits)), size=9.5, color=MUTED)
    if spec.callout:
        _docx_callout(doc, spec.callout)

    for index, sec in enumerate(spec.sections, start=1):
        _docx_heading(doc, f"{index}. {sec.heading}", 1)
        if sec.body:
            _docx_paragraph_text(doc, sec.body)
        if sec.bullets:
            for bullet in sec.bullets:
                p = doc.add_paragraph()
                p.paragraph_format.left_indent = Pt(22)
                p.paragraph_format.first_line_indent = Pt(-13)
                p.paragraph_format.space_after = Pt(3.5)
                p.paragraph_format.line_spacing = 1.4
                _docx_inline(p, "•  " + bullet)
        if sec.table is not None:
            _docx_table(doc, sec.table)
        if sec.callout:
            _docx_callout(doc, sec.callout)

    if spec.references:
        _docx_heading(doc, "参考文献" if spec.language == "zh" else "References", 1)
        for i, ref in enumerate(spec.references, start=1):
            p = doc.add_paragraph()
            p.paragraph_format.left_indent = Pt(22)
            p.paragraph_format.first_line_indent = Pt(-22)
            p.paragraph_format.space_after = Pt(3.5)
            p.paragraph_format.line_spacing = 1.3
            _docx_inline(p, f"[{i}]  {ref}", size=9.5, color=INK)

    props = doc.core_properties
    props.title, props.subject, props.author = spec.title, spec.subtitle, author or ""
    props.comments = f"Generated locally by fixed skill {SKILL_NAME} v{SKILL_VERSION}; theme academic-clear"
    out = io.BytesIO()
    doc.save(out)
    data = out.getvalue()
    if len(data) > MAX_DOCUMENT_BYTES:
        raise AgentError("生成的文档过大，请精简内容后重试", "invalid_document")
    return data


# ------------------------------- PPTX -------------------------------
def _pptx_font(run, *, latin="Calibri", east="Microsoft YaHei", size=18, bold=False, color=INK, italic=False):
    from pptx.dml.color import RGBColor
    from pptx.oxml.ns import qn
    from pptx.util import Pt

    run.font.name = latin
    run.font.size = Pt(size)
    run.font.bold = bold
    run.font.italic = italic
    run.font.color.rgb = RGBColor.from_string(color)
    rpr = run._r.get_or_add_rPr()
    ea = rpr.find(qn("a:ea"))
    if ea is None:
        ea = rpr.makeelement(qn("a:ea"), {})
        rpr.append(ea)
    ea.set("typeface", east)


def _pptx_textbox(slide, left, top, width, height, text="", *, size=18, color=INK, bold=False,
                  latin="Calibri", east="Microsoft YaHei", align=None, anchor=None, margin=0.0, wrap=True):
    from pptx.enum.text import MSO_ANCHOR, PP_ALIGN
    from pptx.util import Inches, Pt

    box = slide.shapes.add_textbox(Inches(left), Inches(top), Inches(width), Inches(height))
    tf = box.text_frame
    tf.clear()
    tf.word_wrap = wrap
    tf.margin_left = tf.margin_right = Inches(margin)
    tf.margin_top = tf.margin_bottom = Inches(margin)
    tf.vertical_anchor = anchor or MSO_ANCHOR.TOP
    p = tf.paragraphs[0]
    if align is not None:
        p.alignment = align
    else:
        p.alignment = PP_ALIGN.LEFT
    p.space_after = Pt(0)
    p.line_spacing = 1.12
    if text:
        run = p.add_run()
        run.text = text
        _pptx_font(run, latin=latin, east=east, size=size, bold=bold, color=color)
    return box


def _pptx_rect(slide, left, top, width, height, color, line=None, shape=None):
    from pptx.enum.shapes import MSO_SHAPE
    from pptx.dml.color import RGBColor
    from pptx.util import Inches

    shape_type = shape or MSO_SHAPE.RECTANGLE
    obj = slide.shapes.add_shape(shape_type, Inches(left), Inches(top), Inches(width), Inches(height))
    obj.fill.solid()
    obj.fill.fore_color.rgb = RGBColor.from_string(color)
    if line:
        obj.line.color.rgb = RGBColor.from_string(line)
        obj.line.width = Inches(0.01)
    else:
        obj.line.fill.background()
    obj.shadow.inherit = False
    return obj


def _pptx_lines(shape, lines, *, size, color=INK, bold=False, space_after=10, latin="Calibri",
                east="Microsoft YaHei", bullet=False, line_spacing=1.16):
    from pptx.util import Inches, Pt

    tf = shape.text_frame
    tf.clear()
    tf.word_wrap = True
    tf.margin_left = tf.margin_right = Inches(0.02)
    tf.margin_top = tf.margin_bottom = Inches(0.02)
    for i, text in enumerate(lines):
        p = tf.paragraphs[0] if i == 0 else tf.add_paragraph()
        p.space_after = Pt(space_after)
        p.line_spacing = line_spacing
        if bullet:
            prefix = p.add_run()
            prefix.text = "•  "
            _pptx_font(prefix, latin=latin, east=east, size=size, bold=False, color=TEAL)
        # Lightweight inline emphasis: **bold** and `code`; math stays readable text.
        for token in re.split(r"(\*\*[^*]+\*\*|`[^`]+`)", text):
            if not token:
                continue
            run = p.add_run()
            if token.startswith("**") and token.endswith("**") and len(token) > 4:
                run.text = token[2:-2]
                _pptx_font(run, latin=latin, east=east, size=size, bold=True, color=NAVY)
            elif token.startswith("`") and token.endswith("`") and len(token) > 2:
                run.text = token[1:-1]
                _pptx_font(run, latin="Consolas", east=east, size=size - 1, bold=bold, color=TEAL)
            else:
                run.text = token
                _pptx_font(run, latin=latin, east=east, size=size, bold=bold, color=color)
    return shape


def _pptx_footer(slide, title, page):
    from pptx.enum.text import PP_ALIGN
    from pptx.util import Inches

    _pptx_rect(slide, 0.62, 7.03, 12.1, 0.012, "D7E0EA")
    _pptx_textbox(slide, 0.62, 7.09, 10.3, 0.25, f"PEZMAX  ·  {title[:70]}", size=8.5, color="7D8B9C")
    box = _pptx_textbox(slide, 11.6, 7.08, 1.12, 0.27, str(page), size=9, color=MUTED, align=PP_ALIGN.RIGHT, bold=True)


def _pptx_background(slide, color):
    from pptx.dml.color import RGBColor

    bg = slide.background
    bg.fill.solid()
    bg.fill.fore_color.rgb = RGBColor.from_string(color)


def _pptx_table(slide, table, left, top, width, height, language):
    from pptx.dml.color import RGBColor
    from pptx.enum.text import MSO_ANCHOR, PP_ALIGN

    rows = table.normalized_rows()
    nrows, ncols = 1 + len(rows), len(table.headers)
    shape = slide.shapes.add_table(nrows, ncols, left, top, width, height)
    tbl = shape.table
    avail = width.inches if hasattr(width, "inches") else width / 914400
    col_w = max(1.0, avail / ncols)
    # Long first columns get a touch more room only when columns are few.
    for i in range(ncols):
        tbl.columns[i].width = int(col_w * 914400)
    font_size = max(9.5, min(12.0, 14.0 - max(ncols - 3, 0) * 0.55 - max(nrows - 6, 0) * 0.25))
    for c, text in enumerate(table.headers):
        cell = tbl.cell(0, c)
        cell.fill.solid(); cell.fill.fore_color.rgb = RGBColor.from_string(NAVY)
        cell.margin_left = cell.margin_right = 91440; cell.margin_top = cell.margin_bottom = 45720
        cell.vertical_anchor = MSO_ANCHOR.MIDDLE
        tf = cell.text_frame; tf.clear(); tf.word_wrap = True
        p = tf.paragraphs[0]; p.alignment = PP_ALIGN.LEFT
        r = p.add_run(); r.text = text
        _pptx_font(r, size=font_size, bold=True, color="FFFFFF")
    for r_idx, row in enumerate(rows, start=1):
        for c_idx, value in enumerate(row):
            cell = tbl.cell(r_idx, c_idx)
            cell.fill.solid()
            cell.fill.fore_color.rgb = RGBColor.from_string("FFFFFF" if r_idx % 2 else "F2F6FA")
            cell.margin_left = cell.margin_right = 91440; cell.margin_top = cell.margin_bottom = 45720
            cell.vertical_anchor = MSO_ANCHOR.MIDDLE
            tf = cell.text_frame; tf.clear(); tf.word_wrap = True
            p = tf.paragraphs[0]
            run = p.add_run(); run.text = value
            _pptx_font(run, size=font_size, color=INK)
    return shape


def generate_pptx(spec: DocumentSpec) -> bytes:
    from pptx import Presentation
    from pptx.dml.color import RGBColor
    from pptx.enum.shapes import MSO_SHAPE
    from pptx.enum.text import MSO_ANCHOR, PP_ALIGN
    from pptx.util import Inches, Pt

    prs = Presentation()
    prs.slide_width, prs.slide_height = Inches(13.333), Inches(7.5)
    blank = prs.slide_layouts[6]
    when, author = _meta(spec)
    zh = spec.language == "zh"
    page = 0

    # Cover: warm paper background, left rule and restrained editorial type.
    slide = prs.slides.add_slide(blank)
    page += 1
    _pptx_background(slide, PAPER)
    _pptx_rect(slide, 0, 0, 0.22, 7.5, NAVY)
    _pptx_rect(slide, 0.92, 1.46, 0.74, 0.075, TEAL)
    _pptx_textbox(slide, 0.92, 1.72, 11.5, 0.36, "ACADEMIC PRESENTATION" if spec.language == "en" else "学 术 演 示",
                  size=12, color=TEAL, bold=True)
    title_size = 42 if len(spec.title) <= 22 else 36 if len(spec.title) <= 34 else 30
    title_box = _pptx_textbox(slide, 0.9, 2.3, 11.45, 2.05, "", size=title_size)
    _pptx_lines(title_box, [spec.title], size=title_size, bold=True, color=NAVY, line_spacing=1.08)
    if spec.subtitle:
        _pptx_textbox(slide, 0.92, 4.48, 11.3, 0.85, spec.subtitle, size=21, color=MUTED, latin="Cambria", east="SimSun")
    _pptx_rect(slide, 0.92, 5.66, 11.15, 0.012, "CCD7E3")
    meta = "   ·   ".join(bit for bit in (author, when) if bit)
    if meta:
        _pptx_textbox(slide, 0.92, 5.88, 10.8, 0.42, meta, size=14, color=MUTED)
    _pptx_footer(slide, spec.title, page)

    for sec_index, sec in enumerate(spec.sections, start=1):
        body = _clean(sec.body)
        # Body paragraphs longer than a comfortable lead are split into slides.
        body_parts = []
        if body:
            paragraphs = []
            for raw_paragraph in re.split(r"\n\s*\n", body):
                for raw_line in raw_paragraph.split("\n"):
                    line = raw_line.strip()
                    if not line:
                        continue
                    if line.startswith("### "):
                        line = line[4:].strip()
                    elif line.startswith(("- ", "* ")):
                        line = "•  " + line[2:].strip()
                    paragraphs.append(line)
            current = ""
            current_lines = 0
            for para in paragraphs:
                if len(para) > 900:
                    para = para[:899] + "…"
                if current and (len(current) + len(para) > 560 or current_lines >= 4):
                    body_parts.append(current); current = para; current_lines = 1
                else:
                    current = f"{current}\n{para}" if current else para
                    current_lines += 1
            if current:
                body_parts.append(current)
        if not body_parts:
            body_parts = [""]
        bullet_chunks = [sec.bullets[i:i + 6] for i in range(0, len(sec.bullets), 6)] or [[]]
        rows = sec.table.normalized_rows() if sec.table else []
        table_chunks = []
        if sec.table:
            for i in range(0, max(len(rows), 1), 7):
                table_chunks.append(DocumentTable(headers=sec.table.headers, rows=sec.table.rows[i:i + 7]))
        table_chunks = table_chunks or [None]
        slide_count = max(len(body_parts), len(bullet_chunks), len(table_chunks))

        for part_index in range(slide_count):
            slide = prs.slides.add_slide(blank)
            page += 1
            _pptx_background(slide, "FFFFFF")
            _pptx_rect(slide, 0, 0, 0.16, 7.5, NAVY)
            _pptx_rect(slide, 0.62, 0.5, 0.44, 0.095, TEAL)
            heading = sec.heading if part_index == 0 else f"{sec.heading}（续）"
            heading_size = 29 if len(heading) <= 24 else 25 if len(heading) <= 34 else 22
            _pptx_textbox(slide, 0.6, 0.7, 12.12, 0.78, heading, size=heading_size, bold=True, color=NAVY, latin="Calibri", east="Microsoft YaHei")
            _pptx_rect(slide, 0.62, 1.58, 12.08, 0.012, "D6DFEA")

            body_text = body_parts[part_index] if part_index < len(body_parts) else ""
            bullets = bullet_chunks[part_index] if part_index < len(bullet_chunks) else []
            table = table_chunks[part_index] if part_index < len(table_chunks) else None
            y = 1.86
            if body_text:
                lines = body_text.split("\n")
                box = _pptx_textbox(slide, 0.66, y, 12.0, 0.9 if len(lines) == 1 else 1.35, "", size=18)
                body_size = 18 if len(lines) <= 2 else 16
                _pptx_lines(box, lines, size=body_size, color=INK, space_after=6, line_spacing=1.16)
                y += (0.82 if len(lines) == 1 else 1.12 if len(lines) == 2 else min(1.85, 0.5 + 0.3 * len(lines)))
            has_table = table is not None
            if has_table:
                table_width = 5.7 if bullets else 12.0
                table_left = 7.06 if bullets else 0.66
                table_top = max(y + (0.16 if bullets else 0.05), 2.15)
                table_height = min(4.35, max(0.6, 0.42 * (len(table.rows) + 1)))
                _pptx_table(slide, table, Inches(table_left), Inches(table_top), Inches(table_width), Inches(table_height), spec.language)
            if bullets:
                left = 0.66
                width = 5.95 if has_table else 12.0
                top = y if not has_table else max(y, 2.15)
                height = max(1.1, 6.7 - top)
                box = _pptx_textbox(slide, left, top, width, height, "", size=20)
                _pptx_lines(box, bullets, size=(21 if len(bullets) <= 4 else 18.5), bullet=True, space_after=13, line_spacing=1.14)
            if not body_text and not bullets and not has_table:
                _pptx_textbox(slide, 0.68, 2.2, 11.9, 0.8, " ", size=18)
            if sec.callout and part_index == slide_count - 1:
                # Callout sits in a quiet tinted box anchored just above the footer.
                box = _pptx_rect(slide, 0.66, 6.12, 12.0, 0.68, PALE_TEAL, shape=MSO_SHAPE.ROUNDED_RECTANGLE)
                box.adjustments[0] = 0.12
                _pptx_lines(box, [sec.callout[:160]], size=13.5, color="214B4E", space_after=0)
            if sec.notes and part_index == 0:
                try:
                    slide.notes_slide.notes_text_frame.text = sec.notes
                except Exception:
                    pass
            _pptx_footer(slide, spec.title, page)

    props = prs.core_properties
    props.title, props.subject, props.author = spec.title, spec.subtitle, author or ""
    props.comments = f"Generated locally by fixed skill {SKILL_NAME} v{SKILL_VERSION}; theme academic-clear"
    out = io.BytesIO()
    prs.save(out)
    data = out.getvalue()
    if len(data) > MAX_DOCUMENT_BYTES:
        raise AgentError("生成的文档过大，请精简内容后重试", "invalid_document")
    return data


# ------------------------------- XLSX -------------------------------
def _sheet_title(name, used):
    clean = re.sub(r"[\[\]:*?/\\]+", " ", name)
    clean = re.sub(r"\s+", " ", clean).strip(" .") or "Sheet"
    clean = clean[:31]
    base, n = clean, 2
    while clean.lower() in used:
        suffix = f" ({n})"
        clean = base[:31 - len(suffix)] + suffix
        n += 1
    used.add(clean.lower())
    return clean


def _safe_cell(text):
    value = "" if text is None else str(text)
    if len(value) > 32000:
        value = value[:31999] + "…"
    return value


def generate_xlsx(spec: DocumentSpec) -> bytes:
    from openpyxl import Workbook
    from openpyxl.styles import Alignment, Border, Font, PatternFill, Side
    from openpyxl.utils import get_column_letter

    wb = Workbook()
    when, author = _meta(spec)
    zh = spec.language == "zh"
    title_font = Font(name="Calibri", size=16, bold=True, color=NAVY)
    head_font = Font(name="Calibri", size=10.5, bold=True, color="FFFFFF")
    body_font = Font(name="Calibri", size=10.5, color=INK)
    meta_font = Font(name="Calibri", size=9.5, color=MUTED)
    head_fill = PatternFill("solid", fgColor=NAVY)
    alt_fill = PatternFill("solid", fgColor="F3F7FA")
    thin = Side(style="thin", color=LINE)
    bottom = Border(bottom=thin)
    wrap = Alignment(wrap_text=True, vertical="top")
    used = set()

    def put(cell, value, *, font=body_font, fill=None, align=wrap, border=None):
        text = _safe_cell(value)
        cell.value = text
        if text.startswith(("=", "+", "-", "@", "\t", "\r")):
            # openpyxl otherwise classifies leading '=' as a formula. Force text
            # for every model/user supplied cell to prevent spreadsheet injection.
            cell.data_type = "s"
        cell.font = font
        cell.alignment = align
        if fill:
            cell.fill = fill
        if border:
            cell.border = border

    # Overview sheet with a restrained academic table of contents.
    ws = wb.active
    ws.title = _sheet_title("目录" if zh else "Contents", used)
    ws.sheet_view.showGridLines = False
    ws.merge_cells("A1:D1")
    put(ws["A1"], spec.title, font=title_font, align=Alignment(vertical="center"))
    ws.row_dimensions[1].height = 30
    meta = "   ·   ".join(bit for bit in (spec.subtitle, author, when) if bit)
    ws.merge_cells("A2:D2")
    put(ws["A2"], meta, font=meta_font, align=Alignment(vertical="center", wrap_text=True))
    ws.row_dimensions[2].height = 22
    # Use one clean index table with section heading and target sheet.
    ws["A4"] = "序号" if zh else "No."
    ws["B4"] = "章节" if zh else "Section"
    ws["C4"] = "内容页" if zh else "Worksheet"
    ws["D4"] = "说明" if zh else "Summary"
    for col in "ABCD":
        put(ws[f"{col}4"], ws[f"{col}4"].value, font=head_font, fill=head_fill, align=Alignment(vertical="center"))
    ws.freeze_panes = "A5"
    ws.sheet_view.showGridLines = False
    ws.auto_filter.ref = "A4:D4"
    r = 5
    used = {"目录" if zh else "contents"}
    # First create worksheets and names, then fill overview rows.
    sheets = []
    for idx, sec in enumerate(spec.sections, start=1):
        name = _sheet_title(sec.heading, used)
        sheet = wb.create_sheet(name)
        sheets.append((sheet, sec, idx))
        ws[f"A{r}"], ws[f"B{r}"], ws[f"C{r}"], ws[f"D{r}"] = idx, sec.heading, name, (sec.callout or "")
        for col in "ABCD":
            put(ws[f"{col}{r}"], ws[f"{col}{r}"].value, fill=(alt_fill if r % 2 == 0 else None), border=bottom)
        r += 1
    # If there are no references, the document note remains an editorial aside.
    ws.column_dimensions["A"].width = 7
    ws.column_dimensions["B"].width = 34
    ws.column_dimensions["C"].width = 24
    ws.column_dimensions["D"].width = 52
    ws.print_options.horizontalCentered = True
    ws.page_setup.orientation = "landscape"
    ws.page_setup.fitToWidth = 1
    ws.sheet_properties.pageSetUpPr.fitToPage = True
    ws.print_area = f"A1:D{max(r - 1, 4)}"

    for sheet, sec, idx in sheets:
        sheet.sheet_view.showGridLines = False
        rows = sec.table.normalized_rows() if sec.table else []
        width = len(sec.table.headers) if sec.table else 1
        headers = sec.table.headers if sec.table else (["要点" if zh else "Key points"])
        if sec.table:
            data = rows
        else:
            if sec.bullets:
                data = [[b] for b in sec.bullets]
            elif sec.body:
                data = [[p.strip()] for p in re.split(r"\n\s*\n|\n", sec.body) if p.strip()]
            else:
                data = [[""]]
        # Keep all text in strings, including numeric-looking cells.
        sheet.merge_cells(start_row=1, start_column=1, end_row=1, end_column=max(width, 1))
        put(sheet.cell(row=1, column=1), f"{idx}. {sec.heading}", font=title_font, align=Alignment(vertical="center", wrap_text=True))
        sheet.row_dimensions[1].height = 28
        row_cursor = 2
        if sec.body and sec.table:
            sheet.merge_cells(start_row=row_cursor, start_column=1, end_row=row_cursor, end_column=width)
            put(sheet.cell(row=row_cursor, column=1), _block(sec.body, "body", 6000), font=meta_font)
            sheet.row_dimensions[row_cursor].height = min(110, 16 * max(1, len(sec.body) // 70 + sec.body.count("\n")))
            row_cursor += 1
        header_row = row_cursor + 1
        for ci, header in enumerate(headers, start=1):
            cell = sheet.cell(row=header_row, column=ci)
            put(cell, header, font=head_font, fill=head_fill, align=Alignment(wrap_text=True, vertical="center"))
        sheet.row_dimensions[header_row].height = 22
        sheet.freeze_panes = f"A{header_row + 1}"
        fill_ref = None
        for ridx, row in enumerate(data, start=header_row + 1):
            for ci in range(width):
                value = row[ci] if ci < len(row) else ""
                cell = sheet.cell(row=ridx, column=ci + 1)
                put(cell, value, fill=(alt_fill if ridx % 2 == 0 else None), border=bottom)
            longest = max((len(str(v or "")) for v in row), default=0)
            sheet.row_dimensions[ridx].height = max(20, min(130, 15 * (1 + max(0, longest // 36))))
        fill_ref = f"A{header_row}:{get_column_letter(width)}{header_row + len(data)}"
        sheet.auto_filter.ref = fill_ref
        if sec.bullets and sec.table:
            row_cursor = header_row + len(data) + 2
            sheet.merge_cells(start_row=row_cursor, start_column=1, end_row=row_cursor, end_column=width)
            put(sheet.cell(row=row_cursor, column=1), "补充要点" if zh else "Additional points", font=Font(name="Calibri", size=11, bold=True, color=NAVY))
            row_cursor += 1
            for bullet in sec.bullets:
                sheet.merge_cells(start_row=row_cursor, start_column=1, end_row=row_cursor, end_column=width)
                put(sheet.cell(row=row_cursor, column=1), "•  " + bullet, border=bottom)
                sheet.row_dimensions[row_cursor].height = max(20, min(90, 15 * (1 + len(bullet) // 70)))
                row_cursor += 1
        if sec.callout:
            row_cursor = sheet.max_row + 2
            sheet.merge_cells(start_row=row_cursor, start_column=1, end_row=row_cursor, end_column=width)
            cell = sheet.cell(row=row_cursor, column=1)
            put(cell, sec.callout, font=Font(name="Calibri", size=10.5, color="214B4E", italic=True), fill=PatternFill("solid", fgColor=PALE_TEAL))
            cell.alignment = Alignment(wrap_text=True, vertical="center")
            sheet.row_dimensions[row_cursor].height = max(24, min(90, 16 * (1 + len(sec.callout) // 70)))
        # Width heuristic based on content type, bounded so columns remain readable.
        for ci in range(1, width + 1):
            max_len = len(str(headers[ci - 1] or ""))
            for row in data:
                if ci - 1 < len(row):
                    max_len = max(max_len, max((len(line) for line in str(row[ci - 1] or "").split("\n")), default=0))
            w = min(56 if ci == 1 else 36, max(11, min(48, max_len * 1.25 + 4)))
            sheet.column_dimensions[get_column_letter(ci)].width = w
        sheet.print_options.horizontalCentered = True
        sheet.page_setup.orientation = "landscape"
        sheet.page_setup.fitToWidth = 1
        sheet.sheet_properties.pageSetUpPr.fitToPage = True

    if spec.references:
        name = _sheet_title("参考文献" if zh else "References", used)
        ref = wb.create_sheet(name)
        ref.sheet_view.showGridLines = False
        put(ref.cell(row=1, column=1), "参考文献" if zh else "References", font=title_font, fill=None, align=Alignment(vertical="center"))
        for i, item in enumerate(spec.references, start=3):
            put(ref.cell(row=i, column=1), f"[{i - 2}]", font=head_font, fill=head_fill, align=Alignment(horizontal="center", vertical="top"))
            put(ref.cell(row=i, column=2), item, border=bottom)
            ref.row_dimensions[i].height = max(20, min(100, 15 * (1 + len(item) // 60)))
        ref.column_dimensions["A"].width = 7
        ref.column_dimensions["B"].width = 86

    wb.properties.title, wb.properties.subject, wb.properties.creator = spec.title, spec.subtitle, author or ""
    wb.properties.description = f"Generated locally by fixed skill {SKILL_NAME} v{SKILL_VERSION}; theme academic-clear"
    out = io.BytesIO()
    wb.save(out)
    data = out.getvalue()
    if len(data) > MAX_DOCUMENT_BYTES:
        raise AgentError("生成的文档过大，请精简内容后重试", "invalid_document")
    return data


# ------------------------------- Markdown -------------------------------
def _md_cell(text):
    return str(text or "").replace("\\", "\\\\").replace("|", "\\|").replace("\n", "<br>")


def generate_md(spec: DocumentSpec) -> bytes:
    when, author = _meta(spec)
    lines = ["---", f"title: {json.dumps(spec.title, ensure_ascii=False)}", f"lang: {'zh-CN' if spec.language == 'zh' else 'en'}", "format: academic-document"]
    if spec.subtitle:
        lines.append(f"subtitle: {json.dumps(spec.subtitle, ensure_ascii=False)}")
    if author:
        lines.append(f"author: {json.dumps(author, ensure_ascii=False)}")
    lines.append(f"date: {json.dumps(when, ensure_ascii=False)}")
    lines += ["---", "", f"# {spec.title}", ""]
    if spec.subtitle:
        lines += [f"*{spec.subtitle}*", ""]
    meta = "   ·   ".join(bit for bit in (author, when) if bit)
    if meta:
        lines += [meta, ""]
    if spec.callout:
        lines += [f"> **{spec.callout}**", ""]
    if spec.sections:
        lines += ["## 目录" if spec.language == "zh" else "## Contents", ""]
        for i, sec in enumerate(spec.sections, start=1):
            lines.append(f"{i}. {sec.heading}")
        lines.append("")
    for i, sec in enumerate(spec.sections, start=1):
        lines += [f"## {i}. {sec.heading}", ""]
        if sec.body:
            lines += [sec.body.strip(), ""]
        if sec.bullets:
            for bullet in sec.bullets:
                lines.append(f"- {bullet}")
            lines.append("")
        if sec.table:
            headers = sec.table.headers
            lines.append("| " + " | ".join(_md_cell(h) for h in headers) + " |")
            lines.append("| " + " | ".join("---" for _ in headers) + " |")
            for row in sec.table.normalized_rows():
                lines.append("| " + " | ".join(_md_cell(c) for c in row) + " |")
            lines.append("")
        if sec.callout:
            lines += [f"> **{sec.callout}**", ""]
        if sec.notes:
            lines += ["<!-- 演讲者备注:" if spec.language == "zh" else "<!-- Speaker notes:", sec.notes, "-->", ""]
    if spec.references:
        lines += ["## 参考文献" if spec.language == "zh" else "## References", ""]
        for i, ref in enumerate(spec.references, start=1):
            lines.append(f"{i}. {ref}")
        lines.append("")
    return ("\n".join(lines).rstrip() + "\n").encode("utf-8")


GENERATORS = {"docx": generate_docx, "pptx": generate_pptx, "xlsx": generate_xlsx, "md": generate_md}


def generate_document(value, *, existing: int = 0) -> dict:
    if existing >= MAX_DOCUMENTS_PER_TURN:
        raise AgentError("一次回答最多生成本机文档数量已达上限，请分开请求", "invalid_document")
    spec = parse_request(value)
    try:
        data = GENERATORS[spec.format](spec)
    except AgentError:
        raise
    except Exception:
        # Do not echo library errors: they may contain document content.
        raise AgentError("生成文档失败，请精简内容或稍后重试", "invalid_document") from None
    if len(data) > MAX_DOCUMENT_BYTES:
        raise AgentError("生成的文档过大，请精简内容后重试", "invalid_document")
    return {
        "id": "doc_" + hashlib.sha256(data + spec.filename.encode("utf-8")).hexdigest()[:20],
        "skill": SKILL_NAME,
        "theme": "academic-clear",
        "format": spec.format,
        "title": spec.title,
        "filename": safe_filename(spec),
        "size": len(data),
        "sha256": hashlib.sha256(data).hexdigest(),
        "mediaType": MIME[spec.format],
        "base64": base64.b64encode(data).decode("ascii"),
    }


def public_document(document: dict) -> dict:
    """Metadata safe to send back to the model as a tool result."""
    return {key: document[key] for key in ("id", "skill", "theme", "format", "title", "filename", "size", "sha256", "mediaType")}
