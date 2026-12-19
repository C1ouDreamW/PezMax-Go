"""Evidence-derived Sources for assistant replies.

Sources come only from successful retrieval results or verified RAG citations.
The model never supplies URLs for this module. Catalog documents are addressed
by their business resource id so each receiving device resolves a fresh,
authenticated link instead of reusing a possibly expired presigned URL.
"""
from typing import Annotated, Literal
from urllib.parse import parse_qsl, urlsplit

from pydantic import Field

from .reading_schema import StrictOutput

MAX_SOURCES = 20
SourceKind = Literal['web', 'catalog_file', 'catalog_ebook', 'knowledge']
_UNSAFE_QUERY_KEYS = frozenset({'token', 'access_token', 'api_key', 'apikey', 'key', 'bearer',
                                'secret', 'password', 'sig', 'signature', 'authorization'})
_UNSAFE_QUERY_MARKERS = ('bearer', 'access_token', 'api_key', 'apikey', 'token=', 'secret=', 'auth=')


class Source(StrictOutput):
    id: Annotated[str, Field(pattern=r'^[A-Za-z0-9._:-]{1,64}$')]
    kind: SourceKind
    title: Annotated[str, Field(min_length=1, max_length=240)]
    href: Annotated[str, Field(max_length=2048)] | None = None
    resourceId: Annotated[str, Field(pattern=r'^[1-9][0-9]{0,18}$')] | None = None
    revision: Annotated[str, Field(pattern=r'^[a-f0-9]{64}$')] | None = None
    documentId: Annotated[str, Field(pattern=r'^[a-f0-9]{32}$')] | None = None
    location: Annotated[int, Field(ge=0, le=100000)] | None = None


def _title(value):
    if not isinstance(value, str):
        return ''
    return value.strip()[:240]


def _safe_href(value):
    if not isinstance(value, str):
        return None
    candidate = value.strip()
    try:
        parsed = urlsplit(candidate)
        if parsed.scheme.lower() not in ('http', 'https') or not parsed.hostname:
            return None
        if parsed.username is not None or parsed.password is not None:
            return None
        raw_query = parsed.query.lower()
        if any(marker in raw_query for marker in _UNSAFE_QUERY_MARKERS):
            return None
        if any(key.lower() in _UNSAFE_QUERY_KEYS or 'bearer ' in value.lower()
               for key, value in parse_qsl(parsed.query, keep_blank_values=True)):
            return None
    except ValueError:
        return None
    return candidate[:2048]


def web_source(title, href, identifier='s1'):
    """Construct an actual web-search result source; never accepts model URLs."""
    safe_title, safe_href = _title(title), _safe_href(href)
    if not safe_title or not safe_href:
        return None
    try:
        return Source(id=identifier, kind='web', title=safe_title, href=safe_href).model_dump(exclude_none=True)
    except ValueError:
        return None


def _catalog_source(identifier, item):
    if not isinstance(item, dict):
        return None
    kind = item.get('kind')
    raw = item.get('id')
    title = _title(item.get('title'))
    if not title or not isinstance(raw, str) or '-' not in raw:
        return None
    prefix, resource_id = raw.split('-', 1)
    if prefix != kind:
        return None
    try:
        if kind == 'file':
            return Source(id=identifier, kind='catalog_file', title=title, resourceId=resource_id).model_dump(exclude_none=True)
        if kind == 'ebook':
            return Source(id=identifier, kind='catalog_ebook', title=title, resourceId=resource_id).model_dump(exclude_none=True)
        if kind == 'bookmark':
            node = item.get('node') if isinstance(item.get('node'), dict) else {}
            href = _safe_href(node.get('url'))
            if not href:
                return None
            return Source(id=identifier, kind='web', title=title, href=href).model_dump(exclude_none=True)
    except ValueError:
        return None
    return None


def sources_from_catalog(resources):
    """Normalize resources returned by successful catalog searches in this turn.

    Private reader nodes (raw URLs/preview fields) are deliberately not copied.
    """
    built = []
    seen = set()
    for item in resources or []:
        if not isinstance(item, dict):
            continue
        key = (item.get('kind'), item.get('id'))
        if key in seen:
            continue
        seen.add(key)
        candidate = _catalog_source(f's{len(built) + 1}', item)
        if candidate is not None:
            built.append(candidate)
        if len(built) == MAX_SOURCES:
            break
    return built


def sources_from_rag(result):
    """Use only cited chunks from validated answers, one source per document.

    Every citation has already been checked by inspect_knowledge: document,
    chunk, location and literal quote match the retrieved excerpts. Source
    metadata is copied from those same excerpts, not invented by the model.
    """
    if not isinstance(result, dict) or not isinstance(result.get('retrieval'), dict):
        return []
    chunks = result['retrieval'].get('chunks')
    answers = result.get('answers')
    if not isinstance(chunks, list) or not isinstance(answers, list):
        return []
    by_key = {}
    for chunk in chunks:
        if not isinstance(chunk, dict):
            continue
        key = (chunk.get('documentId'), chunk.get('chunkId'), chunk.get('location'))
        by_key[key] = chunk
    built, seen = [], set()
    for answer in answers:
        citations = answer.get('citations') if isinstance(answer, dict) else None
        if not isinstance(citations, list):
            continue
        for citation in citations:
            if not isinstance(citation, dict):
                continue
            key = (citation.get('documentId'), citation.get('chunkId'), citation.get('location'))
            chunk = by_key.get(key)
            if chunk is None:
                continue
            platform = chunk.get('source') if isinstance(chunk.get('source'), dict) else None
            if platform and platform.get('kind') in ('file', 'ebook'):
                source_kind = 'catalog_file' if platform.get('kind') == 'file' else 'catalog_ebook'
                identity = (source_kind, platform.get('id'))
            else:
                source_kind = 'knowledge'
                identity = (source_kind, citation.get('documentId'))
            if identity in seen:
                continue
            seen.add(identity)
            title = _title(platform.get('title') if platform else chunk.get('title'))
            if not title:
                continue
            fields = {'id': f's{len(built) + 1}', 'kind': source_kind, 'title': title}
            try:
                if source_kind == 'knowledge':
                    fields['documentId'] = citation.get('documentId')
                    location = citation.get('location')
                    if isinstance(location, int) and 0 <= location <= 100000:
                        fields['location'] = location
                    built.append(Source(**fields).model_dump(exclude_none=True))
                else:
                    fields['resourceId'] = platform.get('id')
                    revision = platform.get('revision')
                    if isinstance(revision, str) and len(revision) == 64:
                        fields['revision'] = revision
                    location = citation.get('location')
                    if isinstance(location, int) and 0 <= location <= 100000:
                        fields['location'] = location
                    built.append(Source(**fields).model_dump(exclude_none=True))
            except ValueError:
                # Validated citations with malformed legacy metadata are skipped;
                # never synthesize a URL or accept an unsafe resource id.
                seen.discard(identity)
                continue
            if len(built) == MAX_SOURCES:
                return built
    return built


def append_sources_markdown(content, sources):
    """Render the final public reply, appending Sources at its very end.

    Catalog/knowledge entries without a direct URL are rendered as reference
    labels rather than fake links. The UI resolves them to authenticated
    resource/knowledge viewers; web sources are actual links.
    """
    lines = []
    for source in sources or []:
        title = (str(source.get('title', '')).replace('\\', '\\\\')
                 .replace('[', '\\[').replace(']', '\\]').replace('\n', ' '))
        href = _safe_href(source.get('href'))
        lines.append(f'- [{title}](<{href}>)' if href else f'- {title}')
    if not lines:
        return content
    marker = '**Sources**\n' + '\n'.join(lines)
    return f'{content.rstrip()}\n\n{marker}'
