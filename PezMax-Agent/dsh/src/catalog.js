/**
 * Read-only PezMax catalog search for DSH.
 *
 * Security properties enforced here:
 * - fixed deployment host from host config, fixed GET /datum/{kind}/list;
 * - model arguments only select the documented filters;
 * - credential resolved from an explicit environment reference per request;
 * - no arbitrary URL, method, userId, status, or request headers;
 * - no upstream response body in any error, no file URL / storage path in output;
 * - per-kind scan/show budgets, partial and invalid-row accounting kept honest.
 */

import {
  CATALOG_LIMITS,
  KINDS,
  LABELS,
  resolveCatalogToken,
} from './config.js';

export const SEARCH_TOOL_NAME = 'search_resources';
export const READ_ONLY_TOOL_WHITELIST = Object.freeze([SEARCH_TOOL_NAME]);

const ALLOWED_ARGUMENT_KEYS = new Set([
  'kinds', 'keyword', 'subject', 'school', 'yearFrom', 'yearTo', 'fileType',
]);
const FILE_TYPE_LABELS = new Set([1, 2, 3, 4, 5, 6]);

/** The SDK's enforced JSON Schema subset: no min/max keywords, bounds checked in execute. */
export const SEARCH_TOOL_PARAMETERS = Object.freeze({
  type: 'object',
  additionalProperties: false,
  required: ['kinds', 'keyword'],
  properties: {
    kinds: {
      type: 'array',
      items: { type: 'string', enum: ['file', 'ebook', 'bookmark'] },
      description: '资源类型，可选 file、ebook、bookmark；每次 1-3 类。',
    },
    keyword: {
      type: 'string',
      description: '简短关键词（最多 100 字），如“线性代数”；不要整句搜索。',
    },
    subject: {
      type: 'string',
      description: '学科全称（最多 100 字），如“高等数学”。',
    },
    school: {
      type: 'string',
      description: '学校全称（最多 100 字），仅对资料（file）有效。',
    },
    yearFrom: {
      type: 'integer',
      description: '起始年份（1900-2100，含此年），仅对资料有效。',
    },
    yearTo: {
      type: 'integer',
      description: '结束年份（1900-2100，含此年），仅对资料有效。',
    },
    fileType: {
      type: 'integer',
      enum: [1, 2, 3, 4, 5, 6],
      description: '仅资料：1期末、2期中、3补考、4资料、5其他学校、6神秘文件。',
    },
  },
});

export const SEARCH_TOOL_OUTPUT_SCHEMA = Object.freeze({
  type: 'object',
  additionalProperties: false,
  required: ['filters', 'resources', 'reports', 'note'],
  properties: {
    filters: { type: 'object' },
    resources: { type: 'array', items: { type: 'object' } },
    reports: { type: 'array', items: { type: 'object' } },
    note: { type: 'string' },
  },
});

export class CatalogError extends Error {
  constructor(message, code = 'catalog_error') {
    super(message);
    this.name = 'CatalogError';
    this.code = code;
  }
}

function isPlainObject(value) {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  return proto === null || proto === Object.prototype;
}

function text(value, size = 160) {
  if (value === undefined || value === null) return '';
  return Array.from(String(value)).slice(0, size).join('');
}

function codepointLength(value) {
  return Array.from(value).length;
}

function toInteger(value) {
  if (typeof value === 'boolean' || value === null || value === undefined) return 0;
  if (typeof value === 'number') return Number.isSafeInteger(value) ? value : 0;
  if (typeof value === 'string' && /^-?\d+$/.test(value)) {
    const parsed = Number(value);
    return Number.isSafeInteger(parsed) ? parsed : 0;
  }
  return 0;
}

function httpUrl(value) {
  if (typeof value !== 'string') return false;
  try {
    const url = new URL(value);
    return (url.protocol === 'http:' || url.protocol === 'https:')
      && Boolean(url.hostname)
      && !url.username && !url.password;
  } catch {
    return false;
  }
}

function rawId(value) {
  if (typeof value === 'string') {
    return /^[1-9]\d{0,18}$/.test(value) ? value : null;
  }
  if (typeof value === 'number' && Number.isSafeInteger(value) && value >= 1) {
    return String(value);
  }
  // An unsafe numeric id already lost precision in JSON.parse; never echo a guessed id.
  return null;
}

/**
 * Parse catalog JSON while quoting integer tokens outside the safe range. Go
 * catalog IDs can be 64-bit JSON integers; quoting them preserves exact digits
 * as strings instead of silently rounding through IEEE-754 doubles.
 */
export function parseCatalogJson(raw) {
  let out = '';
  let inString = false;
  for (let i = 0; i < raw.length;) {
    const ch = raw[i];
    if (inString) {
      out += ch;
      if (ch === '\\' && i + 1 < raw.length) {
        out += raw[i + 1];
        i += 2;
        continue;
      }
      if (ch === '"') inString = false;
      i += 1;
      continue;
    }
    if (ch === '"') {
      inString = true;
      out += ch;
      i += 1;
      continue;
    }
    if (ch === '-' || (ch >= '0' && ch <= '9')) {
      let j = i;
      if (ch === '-') j += 1;
      if (j < raw.length && raw[j] >= '0' && raw[j] <= '9') {
        let k = j;
        while (k < raw.length && raw[k] >= '0' && raw[k] <= '9') k += 1;
        let isInteger = true;
        if (raw[k] === '.') {
          isInteger = false;
          k += 1;
          while (k < raw.length && raw[k] >= '0' && raw[k] <= '9') k += 1;
        }
        if (raw[k] === 'e' || raw[k] === 'E') {
          isInteger = false;
          k += 1;
          if (raw[k] === '+' || raw[k] === '-') k += 1;
          while (k < raw.length && raw[k] >= '0' && raw[k] <= '9') k += 1;
        }
        const token = raw.slice(i, k);
        if (isInteger && token !== '-0' && !Number.isSafeInteger(Number(token))) {
          out += JSON.stringify(token);
        } else {
          out += token;
        }
        i = k;
        continue;
      }
    }
    out += ch;
    i += 1;
  }
  return JSON.parse(out);
}

/** Validate and normalize the model's search arguments; unknown keys fail closed. */
export function validateSearchArguments(value) {
  if (!isPlainObject(value)) throw new Error('搜索参数必须为对象');
  for (const key of Object.keys(value)) {
    if (!ALLOWED_ARGUMENT_KEYS.has(key)) throw new Error('搜索包含不支持的筛选条件');
  }
  const rawKinds = value.kinds === undefined ? [...KINDS] : value.kinds;
  if (!Array.isArray(rawKinds) || rawKinds.length < 1 || rawKinds.length > 3
      || rawKinds.some(kind => typeof kind !== 'string' || !KINDS.includes(kind))) {
    throw new Error('资源类型无效');
  }
  const args = { kinds: [...new Set(rawKinds)] };
  for (const key of ['keyword', 'subject', 'school']) {
    const raw = value[key] === undefined ? '' : value[key];
    if (typeof raw !== 'string' || codepointLength(raw.trim()) > 100) {
      throw new Error('搜索关键词格式不正确或过长');
    }
    args[key] = raw.trim();
  }
  for (const key of ['yearFrom', 'yearTo', 'fileType']) {
    const raw = value[key];
    if (raw === undefined) continue;
    if (typeof raw !== 'number' || !Number.isInteger(raw)) {
      throw new Error('年份和类型必须为整数');
    }
    if (key === 'fileType') {
      if (!FILE_TYPE_LABELS.has(raw)) throw new Error('资料类型无效');
    } else if (raw < 1900 || raw > 2100) {
      throw new Error('年份需在1900到2100之间');
    }
    args[key] = raw;
  }
  if ((args.yearFrom ?? 1900) > (args.yearTo ?? 2100)) {
    throw new Error('起始年份不能晚于结束年份');
  }
  if (!args.keyword && !args.subject && !args.school) {
    throw new Error('请至少提供关键词、学科或学校之一');
  }
  return args;
}

/** Validate one catalog row and return metadata only (no URL, raw preview, or storage path). */
export function normalizeCatalogResource(kind, row) {
  if (!isPlainObject(row)) return null;
  const rawIdValue = row[{
    file: 'fileId',
    ebook: 'ebookId',
    bookmark: 'id',
  }[kind]];
  const id = rawId(rawIdValue);
  if (id === null) return null;
  const status = row[{
    file: 'fileStatus',
    ebook: 'ebookStatus',
    bookmark: 'status',
  }[kind]];
  if (toInteger(status) !== 1) return null;
  const title = text(row[{
    file: 'fileName',
    ebook: 'ebookName',
    bookmark: 'title',
  }[kind]]);
  if (!title) return null;
  if (kind === 'bookmark' && !httpUrl(row.url)) return null;
  if (kind === 'file') {
    const url = row.fileUrl;
    if (typeof url !== 'string' || !(httpUrl(url) || /^\/(?!\/)/.test(url))) return null;
  }
  const item = {
    id: `${kind}-${id}`,
    kind,
    title,
    subject: text(row.fileSubject || row.ebookSubject || row.subject, 80),
  };
  if (kind === 'file') {
    item.school = text(row.fileSchool, 80);
    item.year = toInteger(row.fileYear) || null;
    item.fileType = toInteger(row.fileType);
    item.format = text(row.fileFormat, 12);
  } else if (kind === 'ebook') {
    item.author = text(row.author, 80);
    item.publisher = text(row.publisher, 80);
    item.format = text(row.ebookFormat, 12);
  } else {
    item.description = text(row.description, 200);
    item.collection = text(row.collection, 80);
  }
  return item;
}

function makeRequestSignal(signal, timeoutMs) {
  if (typeof AbortSignal.timeout !== 'function') return signal;
  const timeout = AbortSignal.timeout(timeoutMs);
  if (!signal) return timeout;
  if (typeof AbortSignal.any === 'function') return AbortSignal.any([signal, timeout]);
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (signal.aborted) abort();
  else signal.addEventListener('abort', abort, { once: true });
  const timer = setTimeout(abort, timeoutMs);
  timer.unref?.();
  controller.signal.addEventListener('abort', () => {
    clearTimeout(timer);
    signal.removeEventListener('abort', abort);
  }, { once: true });
  return controller.signal;
}

async function readBoundedBody(response, limit) {
  const reader = response.body?.getReader?.();
  if (reader) {
    const chunks = [];
    let total = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        total += value.byteLength;
        if (total > limit) {
          await reader.cancel();
          throw new CatalogError('资源目录响应格式不正确', 'catalog_bad_response');
        }
        chunks.push(Buffer.from(value));
      }
    } finally {
      try { reader.releaseLock(); } catch { /* reader already closed */ }
    }
    return Buffer.concat(chunks, total).toString('utf8');
  }
  const body = await response.text();
  if (Buffer.byteLength(body, 'utf8') > limit) {
    throw new CatalogError('资源目录响应格式不正确', 'catalog_bad_response');
  }
  return body;
}

async function fetchCatalogPage({ catalog, token, kind, args, pageNumber, signal, fetchImpl }) {
  const base = `${catalog.baseUrl}/datum/${kind}/list`;
  const url = new URL(base);
  const params = new URLSearchParams();
  params.set('keyword', args.keyword);
  params.set('pageSize', String(CATALOG_LIMITS.pageSize));
  if (kind === 'file') {
    if (args.subject) params.set('fileSubject', args.subject);
    if (args.school) params.set('fileSchool', args.school);
    if (args.fileType) params.set('fileType', String(args.fileType));
    if (args.yearFrom) params.set('yearFrom', String(args.yearFrom));
    if (args.yearTo) params.set('yearTo', String(args.yearTo));
  } else if (args.subject) {
    params.set('subject', args.subject);
  }
  params.set('pageNum', String(pageNumber));
  url.search = params.toString();

  let response;
  try {
    response = await fetchImpl(url.href, {
      method: 'GET',
      headers: {
        Authorization: `Bearer ${token}`,
        Accept: 'application/json',
      },
      signal: makeRequestSignal(signal, CATALOG_LIMITS.requestTimeoutMs),
    });
  } catch {
    // Network, timeout, cancellation, and upstream body details never reach the model.
    throw new CatalogError('资源目录暂不可用，请稍后重试', 'catalog_unavailable');
  }

  if (response.status === 401) {
    try { await response.body?.cancel?.(); } catch { /* response body ignored */ }
    throw new CatalogError('平台登录已失效，请重新登录后重试', 'catalog_auth_expired');
  }
  if (!response.ok) {
    try { await response.body?.cancel?.(); } catch { /* response body ignored */ }
    throw new CatalogError('资源目录暂不可用，请稍后重试', 'catalog_unavailable');
  }

  let raw;
  try {
    raw = await readBoundedBody(response, CATALOG_LIMITS.maxResponseBytes);
  } catch (error) {
    if (error instanceof CatalogError) throw error;
    throw new CatalogError('资源目录暂不可用，请稍后重试', 'catalog_unavailable');
  }

  let body;
  try {
    body = parseCatalogJson(raw);
  } catch {
    throw new CatalogError('资源目录响应格式不正确', 'catalog_bad_response');
  }
  if (!isPlainObject(body)) {
    throw new CatalogError('资源目录响应格式不正确', 'catalog_bad_response');
  }
  const page = isPlainObject(body.data) ? body.data : body;
  const rows = page.rows ?? page.items;
  const total = page.total;
  if ((body.code !== 0 && body.code !== 200)
      || !Array.isArray(rows) || rows.length > CATALOG_LIMITS.pageSize
      || !Number.isInteger(total) || total < 0) {
    throw new CatalogError('资源目录响应格式不正确', 'catalog_bad_response');
  }
  return { rows, total };
}

/**
 * Run the read-only catalog search. Returns internal metadata resources plus
 * the exact model-facing result; neither contains preview nodes, URLs, storage
 * paths, credentials, headers, or upstream error bodies.
 */
export async function searchResources(value, options = {}) {
  const catalog = options.config?.catalog ?? options.config;
  if (!isPlainObject(catalog) || typeof catalog.baseUrl !== 'string') {
    throw new Error('资源目录配置不可用，请检查宿主配置');
  }
  const env = options.env ?? process.env;
  const fetchImpl = options.fetchImpl ?? globalThis.fetch;
  if (typeof fetchImpl !== 'function') throw new Error('当前运行环境不支持资源目录请求');
  const args = validateSearchArguments(value);
  // Resolve once; a missing token fails the call before any request is sent.
  const token = resolveCatalogToken(catalog, env);

  const resources = [];
  const reports = [];
  for (const kind of args.kinds) {
    if (kind !== 'file' && (args.school || args.yearFrom || args.yearTo || args.fileType)) {
      reports.push({
        kind,
        skipped: true,
        note: `${LABELS[kind]}不支持学校、年份或试卷类型筛选，本次未查询`,
      });
      continue;
    }
    const found = new Map();
    let scanned = 0;
    let total = 0;
    let invalid = 0;
    try {
      for (let pageNumber = 1; pageNumber <= CATALOG_LIMITS.maxPagesPerKind; pageNumber += 1) {
        const page = await fetchCatalogPage({
          catalog,
          token,
          kind,
          args,
          pageNumber,
          signal: options.signal,
          fetchImpl,
        });
        scanned += page.rows.length;
        total = page.total;
        for (const row of page.rows) {
          const item = normalizeCatalogResource(kind, row);
          if (item === null) {
            invalid += 1;
            continue;
          }
          if (args.subject && item.subject !== args.subject) continue;
          if (kind === 'file') {
            if ((args.school && text(row.fileSchool, 8192) !== args.school)
                || (args.fileType && item.fileType !== args.fileType)
                || (args.yearFrom && (item.year || 0) < args.yearFrom)
                || (args.yearTo && !(1900 <= (item.year || 0) && (item.year || 0) <= args.yearTo))) {
              continue;
            }
          }
          found.set(item.id, item);
        }
        if (scanned >= total || page.rows.length === 0) break;
      }
      const shown = Array.from(found.values()).slice(0, CATALOG_LIMITS.maxShownPerKind);
      resources.push(...shown);
      reports.push({
        kind,
        scanned,
        catalogTotal: total,
        matchedInScanned: found.size,
        shown: Math.min(found.size, CATALOG_LIMITS.maxShownPerKind),
        partial: scanned < total || found.size > CATALOG_LIMITS.maxShownPerKind,
        omittedInvalidRows: invalid,
      });
    } catch (error) {
      if (error instanceof CatalogError && error.code === 'catalog_auth_expired') throw error;
      const shown = Array.from(found.values()).slice(0, CATALOG_LIMITS.maxShownPerKind);
      resources.push(...shown);
      reports.push({
        kind,
        failed: true,
        partial: true,
        shown: Math.min(found.size, CATALOG_LIMITS.maxShownPerKind),
        note: `${LABELS[kind]}检索未完成，请稍后重试；不能据此判断没有匹配资源`,
      });
    }
  }

  const modelResources = resources.map(item => ({ ...item }));
  const modelResult = {
    filters: args,
    resources: modelResources,
    reports,
    note: '仅返回真实目录元数据，未读取文件正文。每类最多检查150条并展示5项；partial表示部分结果。',
  };
  return { resources, modelResult };
}

/** Build the plain ToolDefinition accepted by DSH's ctx.tools.register. */
export function createSearchResourcesTool(hostConfig, options = {}) {
  const env = options.env ?? process.env;
  const fetchImpl = options.fetchImpl ?? globalThis.fetch;
  return {
    name: SEARCH_TOOL_NAME,
    host: 'independent',
    description: '搜索 PezMax 已上架的真实资料、电子书和学习书签。每次使用一个简短关键词；只检索目录信息，不读取文件正文。',
    parameters: SEARCH_TOOL_PARAMETERS,
    timeoutMs: 35000,
    output: {
      schema: SEARCH_TOOL_OUTPUT_SCHEMA,
      render(_args, value) {
        return [{ type: 'text', text: JSON.stringify(value) }];
      },
    },
    async execute(args, exec) {
      const result = await searchResources(args, {
        config: hostConfig,
        env,
        fetchImpl,
        signal: exec?.signal,
      });
      return result.modelResult;
    },
  };
}
