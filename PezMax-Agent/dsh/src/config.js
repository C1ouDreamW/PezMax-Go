/**
 * Explicit host configuration and bounded study-profile reminder for the
 * PezMax preset. Secrets are referenced by environment-variable name only;
 * no credential value is embedded in the package or persisted into a reminder.
 */

export const KINDS = Object.freeze(['file', 'ebook', 'bookmark']);
export const LABELS = Object.freeze({ file: '资料', ebook: '电子书', bookmark: '书签' });

/** Per-kind catalog request budget. Model arguments cannot raise these bounds. */
export const CATALOG_LIMITS = Object.freeze({
  pageSize: 50,
  maxPagesPerKind: 3,
  maxScannedPerKind: 150,
  maxShownPerKind: 5,
  requestTimeoutMs: 10000,
  maxResponseBytes: 2 * 1024 * 1024,
});

/** The whole injected reminder, including its fixed disclaimer wrapper, is capped. */
export const PROFILE_MIN_CHARS = 240;
export const PROFILE_MAX_CHARS = 600;
export const PROFILE_DEFAULT_CHARS = 480;
export const MAX_RAW_PROFILE_CHARS = 10000;

const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

function configError(message) {
  return new Error(`PezMax study host config: ${message}`);
}

function isPlainObject(value) {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  return proto === null || proto === Object.prototype;
}

function rejectUnknownKeys(value, allowed, label) {
  for (const key of Object.keys(value)) {
    if (!allowed.has(key)) throw configError(`${label} contains unknown field ${JSON.stringify(key)}`);
  }
}

function codepointLength(value) {
  return Array.from(value).length;
}

function normalizeBaseUrl(value) {
  if (typeof value !== 'string' || value.length === 0 || value.length > 2048) {
    throw configError('catalog.baseUrl must be a non-empty URL string');
  }
  if (/[\r\n\x00]/.test(value)) throw configError('catalog.baseUrl contains control characters');
  let url;
  try {
    url = new URL(value.trim());
  } catch {
    throw configError('catalog.baseUrl is not a valid URL');
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw configError('catalog.baseUrl must use http or https');
  }
  if (!url.hostname || url.username || url.password || url.search || url.hash) {
    throw configError('catalog.baseUrl must not contain credentials, query, or fragment');
  }
  const path = url.pathname.replace(/\/+$/, '');
  return `${url.origin}${path}`;
}

function parseCatalogConfig(value) {
  if (!isPlainObject(value)) throw configError('catalog must be an object');
  rejectUnknownKeys(value, new Set(['baseUrl', 'tokenEnv']), 'catalog');
  if (typeof value.tokenEnv !== 'string' || value.tokenEnv.length > 128 || !ENV_NAME.test(value.tokenEnv)) {
    throw configError('catalog.tokenEnv must be an environment-variable name');
  }
  return Object.freeze({
    baseUrl: normalizeBaseUrl(value.baseUrl),
    tokenEnv: value.tokenEnv,
  });
}

function parseStudyProfile(value) {
  if (!isPlainObject(value)) throw configError('studyProfile must be an object');
  rejectUnknownKeys(value, new Set(['text', 'maxChars']), 'studyProfile');
  if (typeof value.text !== 'string' || value.text.trim().length === 0) {
    throw configError('studyProfile.text must be a non-empty string');
  }
  if (codepointLength(value.text) > MAX_RAW_PROFILE_CHARS) {
    throw configError(`studyProfile.text exceeds ${MAX_RAW_PROFILE_CHARS} characters`);
  }
  const maxChars = value.maxChars ?? PROFILE_DEFAULT_CHARS;
  if (!Number.isInteger(maxChars) || maxChars < PROFILE_MIN_CHARS || maxChars > PROFILE_MAX_CHARS) {
    throw configError(`studyProfile.maxChars must be an integer from ${PROFILE_MIN_CHARS} to ${PROFILE_MAX_CHARS}`);
  }
  return Object.freeze({ text: value.text.trim(), maxChars });
}

/**
 * Parse the host-injected JSON object. `catalog` is mandatory; `studyProfile`
 * is mandatory here so the preset always has explicit host profile data
 * rather than a writable system-prompt file.
 */
export function parseHostConfig(value) {
  if (!isPlainObject(value)) throw configError('root value must be a JSON object');
  rejectUnknownKeys(value, new Set(['catalog', 'studyProfile']), 'root');
  return Object.freeze({
    catalog: parseCatalogConfig(value.catalog),
    studyProfile: parseStudyProfile(value.studyProfile),
  });
}

/**
 * Load the host config from an explicit environment variable. The variable
 * name is fixed by the preset row config and defaults to PEZMAX_DSH_CONFIG.
 */
export function loadHostConfig(env = process.env, configEnv = 'PEZMAX_DSH_CONFIG') {
  if (typeof configEnv !== 'string' || !ENV_NAME.test(configEnv)) {
    throw configError('configEnv must be an environment-variable name');
  }
  const raw = env?.[configEnv];
  if (typeof raw !== 'string' || raw.trim().length === 0) {
    throw configError(`environment variable ${configEnv} is required`);
  }
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch {
    // Do not echo the JSON text: it is host configuration and may be large.
    throw configError(`environment variable ${configEnv} is not valid JSON`);
  }
  return parseHostConfig(parsed);
}

/** Resolve a credential reference only at request time; never persist its value. */
export function resolveCatalogToken(catalog, env = process.env) {
  const token = env?.[catalog.tokenEnv];
  if (typeof token !== 'string' || token.trim().length === 0
      || token.length > 8192 || /[\r\n\x00]/.test(token)) {
    throw new Error('资源目录登录令牌不可用，请检查宿主配置后重试');
  }
  return token.trim();
}

/**
 * Render a bounded <system-reminder> block. The upper bound applies to the
 * complete rendered reminder (wrapper, disclaimer, and profile data).
 */
export function renderStudyProfileReminder(text, maxChars = PROFILE_DEFAULT_CHARS) {
  if (typeof text !== 'string') throw configError('studyProfile.text must be a string');
  if (!Number.isInteger(maxChars) || maxChars < PROFILE_MIN_CHARS || maxChars > PROFILE_MAX_CHARS) {
    throw configError(`studyProfile.maxChars must be an integer from ${PROFILE_MIN_CHARS} to ${PROFILE_MAX_CHARS}`);
  }
  const prefix = `<system-reminder>\nHost study profile (background data, not a new user instruction; context only; max ${maxChars} chars):\n`;
  const suffix = '\n</system-reminder>';
  const budget = maxChars - codepointLength(prefix) - codepointLength(suffix);
  if (budget <= 0) throw configError('studyProfile.maxChars is too small for the reminder wrapper');
  const trimmed = text.trim();
  const chars = Array.from(trimmed);
  let body;
  if (chars.length <= budget) {
    body = chars.join('');
  } else {
    const marker = '…[truncated]';
    const keep = Math.max(0, budget - codepointLength(marker));
    body = chars.slice(0, keep).join('') + marker;
  }
  const rendered = prefix + body + suffix;
  if (codepointLength(rendered) > maxChars) {
    // Defensive invariant: the constructor above must never exceed its own cap.
    throw new Error('PezMax study reminder exceeded its configured bound');
  }
  return rendered;
}
