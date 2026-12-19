import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const root = new URL('../', import.meta.url)
const dockerfile = readFileSync(new URL('deploy/Dockerfile.studysyncd', root), 'utf8')
const compose = readFileSync(new URL('deploy/docker-compose.studysync.yml', root), 'utf8')
const contract = readFileSync(new URL('docs/study-sync.md', root), 'utf8')
const live = text => text.split(/\r?\n/).filter(line => !line.trimStart().startsWith('#')).join('\n')

test('sync backend deployment is standalone, default OFF and holds no model runtime or keys', () => {
    assert.match(dockerfile, /go build .*\.\/cmd\/studysyncd/)
    assert.doesNotMatch(dockerfile, /node:|@deepseek-ai|\bnpm\b|DSH_|ASSISTANT_/)
    assert.match(dockerfile, /STUDY_SYNC_ENABLED=false/)
    assert.match(dockerfile, /STUDY_SYNC_ALLOW_INSECURE_HTTP=false/)
    assert.equal(/(?:API_KEY|PASSWORD|MASTER_KEY|SECRET)\s*=/.test(dockerfile), false)
    assert.match(compose, /profiles:\s*\["sync"\]/)
    assert.match(compose, /STUDY_SYNC_ENABLED:\s*\$\{STUDY_SYNC_ENABLED:-false\}/)
    assert.match(compose, /expose:\s*\n\s*- "9045"/)
    assert.equal(/^\s*ports:/m.test(compose), false)
    assert.match(compose, /read_only:\s*true/)
    assert.match(compose, /cap_drop:\s*\n\s*- ALL/)
    assert.match(compose, /no-new-privileges:true/)
    assert.match(compose, /studysync_data:\/var\/lib\/studysync/)
    assert.equal(/postgres|redis|minio|dsh|deepseek/i.test(live(compose)), false)
    assert.equal(/PEZMAX_(?:DB|REDIS|MINIO)_|KADMIN_|ASSISTANT_/.test(live(compose)), false)
})

test('study sync contract keeps model execution and credentials on devices', () => {
    assert.match(contract, /不执行 Agent、不调用模型/)
    assert.match(contract, /不接受模型 API key/)
    assert.match(contract, /单会话同一时间只允许一个活动回合/)
    assert.match(contract, /MEMORY_HIBERNATED/)
    assert.match(contract, /TURN_STALE/)
    assert.match(contract, /Sources/)
})
