/**
 * Public v1 event projection for SDK SessionEvent streams.
 *
 * Only two v1 records are emitted:
 *   { version: 1, type: 'message', role, text, seq? }
 *   { version: 1, type: 'progress', stage: 'search' | 'organize',
 *     status: 'running' | 'done' | 'error', tool: 'search_resources', callId, seq? }
 *
 * Reasoning/thinking blocks, raw tool arguments, tool-result bodies, draft
 * streams, system/developer/reminder injections, and unknown event types are
 * omitted by default. Visible text is scrubbed of bearer/basic headers and
 * recognizable credential fragments before publication.
 */

export const PROJECTION_VERSION = 1;
const SEARCH_TOOL = 'search_resources';

/** Replace configured secret values and recognizable credential fragments. */
export function redactText(value, secrets = []) {
  if (typeof value !== 'string') return '';
  let out = value;
  for (const secret of secrets) {
    if (typeof secret === 'string' && secret.length > 0) {
      out = out.split(secret).join('[redacted]');
    }
  }
  out = out.replace(/\b(?:proxy-)?authorization\s*:\s*(?:bearer|basic)\s+[^\s"']+/gi, 'authorization: [redacted]');
  out = out.replace(/\b(?:bearer|basic)\s+[A-Za-z0-9._~+/=-]{3,}/gi, 'bearer [redacted]');
  out = out.replace(/\bsk-[A-Za-z0-9_-]{6,}\b/g, '[redacted]');
  out = out.replace(/\b(?:gh[pousr]_[A-Za-z0-9]{10,}|github_pat_[A-Za-z0-9_]{12,})\b/g, '[redacted]');
  out = out.replace(/\bAKIA[0-9A-Z]{16}\b/g, '[redacted]');
  out = out.replace(/\bxox[baprs]-[A-Za-z0-9-]{6,}\b/g, '[redacted]');
  out = out.replace(/\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}\b/g, '[redacted]');
  out = out.replace(/\b(api[_-]?key|authorization|proxy-authorization|password|passwd|secret|token)(["']?\s*[:=]\s*["']?)([^\s"',;}]+)/gi,
    (_, key, separator) => `${key}${separator}[redacted]`);
  return out;
}

function normalizeSecrets(secrets) {
  if (secrets instanceof Set) return new Set([...secrets].filter(v => typeof v === 'string' && v.length > 0));
  if (Array.isArray(secrets)) return new Set(secrets.filter(v => typeof v === 'string' && v.length > 0));
  return new Set();
}

function visibleText(content) {
  if (!Array.isArray(content)) return '';
  return content
    .filter(block => block && block.type === 'text' && typeof block.text === 'string')
    .map(block => block.text)
    .join('');
}

function seqOf(event) {
  return Number.isSafeInteger(event?.seq) ? event.seq : undefined;
}

function withSeq(projection, seq) {
  return seq === undefined ? projection : { ...projection, seq };
}

function scrubCallId(callId, secrets) {
  if (typeof callId !== 'string' || callId.length === 0) return undefined;
  return redactText(callId, secrets);
}

/**
 * Project one SDK SessionEvent. `pendingSearchCalls` is the correlation table
 * between tool/call and tool/result; pass a stable Map across calls (or use
 * createSessionEventProjector / projectSessionEvents) to receive organize
 * progress for a completed search. Without it, tool/result is omitted because
 * the tool name is not present on the result event itself.
 */
export function projectSessionEvent(event, options = {}) {
  if (!event || typeof event !== 'object' || typeof event.type !== 'string') return [];
  const secrets = normalizeSecrets(options.secrets);
  const pending = options.pendingSearchCalls instanceof Map ? options.pendingSearchCalls : undefined;
  const seq = seqOf(event);
  const data = event.data && typeof event.data === 'object' ? event.data : undefined;
  if (!data) return [];

  if (event.type === 'user/message') {
    if (data.source?.kind !== 'user') return [];
    const raw = visibleText(data.content);
    if (raw.trim().length === 0) return [];
    return [withSeq({
      version: PROJECTION_VERSION,
      type: 'message',
      role: 'user',
      text: redactText(raw, secrets),
    }, seq)];
  }

  if (event.type === 'assistant/message') {
    const message = data.message;
    if (!message || typeof message !== 'object') return [];
    const raw = visibleText(message.content);
    if (raw.trim().length === 0) return [];
    return [withSeq({
      version: PROJECTION_VERSION,
      type: 'message',
      role: 'assistant',
      text: redactText(raw, secrets),
    }, seq)];
  }

  if (event.type === 'tool/call') {
    // Raw arguments are deliberately never read into any projection.
    if (data.name !== SEARCH_TOOL) return [];
    const rawCallId = typeof data.callId === 'string' && data.callId.length > 0
      ? data.callId
      : undefined;
    const callId = rawCallId === undefined ? undefined : scrubCallId(rawCallId, secrets);
    if (pending !== undefined && rawCallId !== undefined) {
      pending.set(rawCallId, SEARCH_TOOL);
    }
    return [withSeq({
      version: PROJECTION_VERSION,
      type: 'progress',
      stage: 'search',
      status: 'running',
      tool: SEARCH_TOOL,
      ...(callId === undefined ? {} : { callId }),
    }, seq)];
  }

  if (event.type === 'tool/result') {
    const message = data.message;
    const callIdRaw = message?.toolCallId ?? message?.source?.callId;
    if (pending === undefined || typeof callIdRaw !== 'string') return [];
    if (pending.get(callIdRaw) !== SEARCH_TOOL) return [];
    pending.delete(callIdRaw);
    const callId = scrubCallId(callIdRaw, secrets);
    return [withSeq({
      version: PROJECTION_VERSION,
      type: 'progress',
      stage: 'organize',
      status: message?.isError ? 'error' : 'done',
      tool: SEARCH_TOOL,
      ...(callId === undefined ? {} : { callId }),
    }, seq)];
  }

  // turn/step/request/system/developer/attempt/tool/call for arbitrary tools and
  // any unknown event type are omitted by default.
  return [];
}

/** Streaming projector carrying secret values and tool-call correlation state. */
export function createSessionEventProjector(options = {}) {
  const secrets = normalizeSecrets(options.secrets);
  const pendingSearchCalls = new Map();
  return {
    addSecret(value) {
      if (typeof value === 'string' && value.length > 0) secrets.add(value);
      return this;
    },
    project(event) {
      return projectSessionEvent(event, { secrets, pendingSearchCalls });
    },
    projectMany(events) {
      if (!Array.isArray(events)) return [];
      return events.flatMap(event => projectSessionEvent(event, { secrets, pendingSearchCalls }));
    },
    reset() {
      pendingSearchCalls.clear();
    },
  };
}

/** Batch helper: one fresh correlation map across all supplied events. */
export function projectSessionEvents(events, options = {}) {
  if (!Array.isArray(events)) return [];
  const pendingSearchCalls = new Map();
  const secrets = normalizeSecrets(options.secrets);
  return events.flatMap(event => projectSessionEvent(event, { secrets, pendingSearchCalls }));
}
