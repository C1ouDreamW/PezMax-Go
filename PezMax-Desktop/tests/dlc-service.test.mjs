import assert from 'node:assert/strict'
import { createHash, generateKeyPairSync, sign } from 'node:crypto'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import {
  createDlcService,
  parseTrustKeys,
  resolveDlcEndpoint,
  verifyCatalogEnvelope
} from '../src/main/main-utils/dlc-service.mjs'

const { publicKey, privateKey } = generateKeyPairSync('ed25519')
const rawPublic = publicKey.export({ format: 'der', type: 'spki' }).subarray(-32)
const trustKeys = { 'test-2026': rawPublic.toString('base64') }
const sha256 = text => createHash('sha256').update(text).digest('hex')
const html = (mark = 'one') => `<!doctype html><html><body><h1>Study ${mark}</h1><script>window.answer=42</script></body></html>`

function envelope(packages, signingKey = privateKey, keyId = 'test-2026') {
  const payload = JSON.stringify({ schema: 1, packages })
  return JSON.stringify({
    keyId,
    payload,
    signature: sign(null, Buffer.from(payload, 'utf8'), signingKey).toString('base64')
  })
}

function packageRecord(version = '0.1.0', body = html(), overrides = {}) {
  return {
    id: 'study-assistant', name: '学习助手', version,
    description: `description ${version}`, format: 'html', size: Buffer.byteLength(body),
    sha256: sha256(body), minHostVersion: '2.0.0', publishedAt: '2026-12-19T12:00:00Z', slot: 'assistant.workspace', ...overrides
  }
}

function fixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'pezmax-dlc-test-'))
  let catalog = envelope([packageRecord()])
  const bodies = { '0.1.0': html('one'), '0.2.0': html('two'), '0.3.0': html('three') }
  let downloads = 0
  let invalidLatest = false
  async function fetchImpl(url, init) {
    assert.equal(init.headers.Authorization, 'Bearer lab-token')
    if (url.endsWith('/v1/dlc/catalog')) return new Response(catalog, { status: 200 })
    const match = /\/v1\/dlc\/packages\/([a-z0-9-]+)\/(\d+\.\d+\.\d+)$/.exec(url)
    if (match && match[1] === 'study-assistant' && bodies[match[2]]) {
      downloads += 1
      let body = bodies[match[2]]
      if (invalidLatest) body = html('tampered')
      return new Response(body, { status: 200, headers: { 'Content-Type': 'text/html' } })
    }
    return new Response(JSON.stringify({ error: { code: 'DLC_NOT_FOUND' } }), { status: 404 })
  }
  function service(overrides = {}) {
    return createDlcService({
      rootDir: root, serviceUrl: 'https://dlc.example.test', trustKeys, hostVersion: '2.0.1',
      fetchImpl, ...overrides
    })
  }
  return {
    root, service, bodies,
    setCatalog(next) { catalog = next },
    downloads: () => downloads,
    setInvalidLatest(value) { invalidLatest = value },
    clean() { fs.rmSync(root, { recursive: true, force: true }) }
  }
}

test('catalog signature must match a pinned Ed25519 key before any payload is shown', () => {
  const good = JSON.parse(envelope([packageRecord()]))
  const parsed = verifyCatalogEnvelope(good, parseTrustKeys(trustKeys))
  assert.equal(parsed.packages[0].name, '学习助手')
  for (const tampered of [
    { ...good, payload: good.payload.replace('description', 'modified') },
    { ...good, signature: Buffer.alloc(64).toString('base64') },
    { ...good, keyId: 'unknown' }
  ]) assert.throws(() => verifyCatalogEnvelope(tampered, parseTrustKeys(trustKeys)), error => error.code === 'DLC_CATALOG_INVALID')
  const duplicate = envelope([packageRecord(), packageRecord()])
  assert.throws(() => verifyCatalogEnvelope(JSON.parse(duplicate), parseTrustKeys(trustKeys)), error => error.code === 'DLC_CATALOG_INVALID')
  const tooBig = packageRecord('0.1.0', html(), { size: 8 * 1024 * 1024 + 1 })
  assert.throws(() => verifyCatalogEnvelope(JSON.parse(envelope([tooBig])), parseTrustKeys(trustKeys)), error => error.code === 'DLC_CATALOG_INVALID')
  const unknownSlot = packageRecord('0.1.0', html(), { slot: 'other.surface' })
  assert.throws(() => verifyCatalogEnvelope(JSON.parse(envelope([unknownSlot])), parseTrustKeys(trustKeys)), error => error.code === 'DLC_CATALOG_INVALID')
  const legacy = packageRecord()
  delete legacy.slot
  assert.equal(verifyCatalogEnvelope(JSON.parse(envelope([legacy])), parseTrustKeys(trustKeys)).packages[0].slot, undefined)
})

test('endpoint accepts only HTTPS unless lab build explicitly enables HTTP', () => {
  assert.equal(resolveDlcEndpoint('https://dlc.example.test/', false), 'https://dlc.example.test')
  assert.equal(resolveDlcEndpoint('http://127.0.0.1:19045', true), 'http://127.0.0.1:19045')
  assert.throws(() => resolveDlcEndpoint('http://127.0.0.1:19045', false), error => error.code === 'DLC_CONFIG_INVALID')
  assert.throws(() => resolveDlcEndpoint('https://user:secret@dlc.example.test/?token=1', true), error => error.code === 'DLC_CONFIG_INVALID')
})

test('install downloads, verifies size/hash/html, persists state and allows enable, disable and uninstall', async () => {
  const f = fixture()
  try {
    let svc = f.service()
    let listed = await svc.list('lab-token')
    assert.equal(listed.packages[0].installed, false)
    const installed = await svc.install('lab-token', 'study-assistant')
    assert.equal(installed.package.enabled, true)
    assert.equal(installed.package.slot, 'assistant.workspace')
    assert.equal(f.downloads(), 1)
    assert.equal(svc.installedRecords().length, 1)
    assert.equal(svc.installedRecords()[0].slot, 'assistant.workspace')
    const stored = fs.readFileSync(path.join(f.root, 'installed', 'study-assistant', '0.1.0.html'), 'utf8')
    assert.match(stored, /Study one/)
    assert.equal(svc.disable('study-assistant').enabled, false)
    assert.throws(() => svc.readEnabledPackage('study-assistant'), error => error.code === 'DLC_NOT_INSTALLED')
    assert.equal(svc.enable('study-assistant').enabled, true)
    svc = f.service() // new instance simulates app restart: state comes only from disk
    assert.equal(svc.readEnabledPackage('study-assistant').version, '0.1.0')
    svc.uninstall('study-assistant')
    assert.equal(svc.installedRecords().length, 0)
    assert.equal(fs.existsSync(path.join(f.root, 'installed', 'study-assistant', '0.1.0.html')), false)
  } finally { f.clean() }
})

test('valid update keeps enabled choice and removes the old file; failed update does not replace the installed version', async () => {
  const f = fixture()
  try {
    const svc = f.service()
    await svc.install('lab-token', 'study-assistant')
    svc.disable('study-assistant')
    const v2 = packageRecord('0.2.0', f.bodies['0.2.0'])
    f.setCatalog(envelope([v2]))
    let listed = await svc.list('lab-token')
    assert.equal(listed.packages[0].installed, false)
    assert.equal(listed.packages[0].updateAvailable, true)
    let updated = await svc.install('lab-token', 'study-assistant')
    assert.equal(updated.package.version, '0.2.0')
    assert.equal(updated.package.enabled, false)
    assert.equal(fs.existsSync(path.join(f.root, 'installed', 'study-assistant', '0.1.0.html')), false)
    assert.equal(svc.installedRecords()[0].enabled, false)
    assert.throws(() => svc.readEnabledPackage('study-assistant'), error => error.code === 'DLC_NOT_INSTALLED')
    svc.enable('study-assistant')
    assert.match(svc.readEnabledPackage('study-assistant').data.toString('utf8'), /Study two/)

    const v3 = packageRecord('0.3.0', html('three'))
    f.setCatalog(envelope([v3]))
    f.setInvalidLatest(true)
    await assert.rejects(svc.install('lab-token', 'study-assistant'), error => error.code === 'DLC_PACKAGE_INVALID')
    assert.equal(svc.readEnabledPackage('study-assistant').version, '0.2.0')
    assert.equal(fs.existsSync(path.join(f.root, 'installed', 'study-assistant', '0.3.0.html')), false)
  } finally { f.clean() }
})

test('authentication, malformed catalog and host version failures stay fixed and do not echo bearer or filesystem paths', async () => {
  const f = fixture()
  try {
    const svc = f.service()
    await assert.rejects(svc.list(''), error => error.code === 'DLC_AUTH_REQUIRED' && !error.message.includes('lab-token'))
    await assert.rejects(svc.list('invalid-token'), error => error.code === 'DLC_UNAVAILABLE')
    f.setCatalog(envelope([packageRecord('0.1.0', html(), { minHostVersion: '9.0.0' })]))
    await assert.rejects(svc.install('lab-token', 'study-assistant'), error => error.code === 'DLC_PACKAGE_INVALID')
    f.setCatalog('{broken')
    await assert.rejects(svc.list('lab-token'), error => error.code === 'DLC_CATALOG_INVALID')
    const unconfigured = createDlcService({ rootDir: f.root, serviceUrl: '', trustKeys, hostVersion: '2.0.1', fetchImpl: f.service().list })
    await assert.rejects(unconfigured.list('lab-token'), error => error.code === 'DLC_NOT_CONFIGURED')
  } finally { f.clean() }
})
