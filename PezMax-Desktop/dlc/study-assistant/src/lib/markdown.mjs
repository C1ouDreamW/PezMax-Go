import { Marked } from 'marked'
import DOMPurify from 'dompurify'
import katex from 'katex'

const marked = new Marked({ gfm: true, breaks: true })
const SLOT = /@@PZMD(\d+)@@/g
const escapeHtml = (value) => value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

function renderMath(tex, display) {
  try {
    return katex.renderToString(tex.trim(), { displayMode: display, throwOnError: false, strict: 'ignore', trust: false })
  } catch (err) {
    return `<code>${escapeHtml(tex)}</code>`
  }
}

// One self-contained renderer for persisted and live partial answers. Raw model
// HTML is not trusted: markdown is parsed first, sanitized, and only then are
// placeholders replaced with KaTeX/escaped-code output produced locally.
export function renderMarkdown(source) {
  const slots = []
  const hold = (html) => {
    const id = slots.length
    slots.push(html)
    return `@@PZMD${id}@@`
  }
  let text = String(source ?? '').replace(/\r\n?/g, '\n')
  // Protect code first so $...$ and markdown inside code are never interpreted.
  text = text.replace(/(^|\n)(```|~~~)([^\n]*)\n([\s\S]*?)\n\2(?=\n|$)/g, (_m, lead, _fence, lang, body) => {
    return `${lead}${hold(`<pre><code class="language-${escapeHtml(String(lang || '').trim().split(/\s+/)[0] || '')}">${escapeHtml(body)}</code></pre>`)}`
  })
  text = text.replace(/`([^`\n]+)`/g, (_m, body) => hold(`<code>${escapeHtml(body)}</code>`))
  text = text.replace(/\$\$([\s\S]+?)\$\$/g, (_m, tex) => hold(renderMath(tex, true)))
  text = text.replace(/\\\[([\s\S]+?)\\\]/g, (_m, tex) => hold(renderMath(tex, true)))
  text = text.replace(/\\\(([\s\S]+?)\\\)/g, (_m, tex) => hold(renderMath(tex, false)))
  text = text.replace(/(^|[^\\$])\$([^$\n]+?)\$(?!\$)/g, (_m, lead, tex) => `${lead}${hold(renderMath(tex, false))}`)
  let html = marked.parse(text)
  html = DOMPurify.sanitize(html, {
    USE_PROFILES: { html: true },
    FORBID_TAGS: ['style', 'script', 'iframe', 'object', 'embed', 'form', 'input', 'button', 'textarea', 'select', 'svg', 'math', 'link', 'meta', 'base'],
    FORBID_ATTR: ['style', 'srcset', 'formaction'],
    ALLOW_DATA_ATTR: false
  })
  return html.replace(SLOT, (_m, id) => slots[Number(id)] ?? '')
}
