import test from 'node:test'
import assert from 'node:assert/strict'
import { isReactive, reactive, watch } from 'vue'
import {
    createDlcSession,
    groupConversations,
    workspaceSuggestions
} from '../src/renderer/utils/assistant-dlc-session.mjs'
import { assistantLocales, assistantTranslator } from '../src/renderer/utils/assistant-dlc-i18n.mjs'

const profile = {
    major: '计算机科学',
    grade: '本科',
    subjects: ['计算机视觉'],
    goal: '学习',
    preferences: {}
}
const model = {
    model: 'fixture-model',
    baseUrl: 'https://model.invalid/v1',
    hasApiKey: true,
    remember: false
}
const conversation = {
    id: 'conv_1',
    title: '课程问题',
    workspace: '计算机视觉',
    state: 'idle',
    version: 1,
    generation: 0,
    lastSeq: 0
}
const user = { seq: 1, kind: 'message', payload: { role: 'user', text: '开始学习' } }
const accepted = {
    seq: 2,
    kind: 'turn',
    payload: { requestId: 'req_1', generation: 1, state: 'accepted' }
}
const progress = {
    seq: 3,
    kind: 'progress',
    payload: { code: 'searching', label: '目录检索', state: 'running' }
}
function delayed() {
    let resolve
    const promise = new Promise((done) => {
        resolve = done
    })
    return { promise, resolve }
}
function api(events = [], status = {}) {
    const request = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => ({ ...profile }),
        getModel: async () => ({ ...model }),
        list: async () => ({ rows: [conversation] }),
        get: async (id) => ({ ...conversation, ...status, id }),
        create: async () => conversation,
        events: async (_id, after = 0) => ({
            events: events.filter((event) => event.seq > after),
            nextAfter: Math.max(after, events.at(-1)?.seq || 0)
        }),
        turn: async () => ({
            requestId: 'req_1',
            generation: 1,
            version: 2,
            events: [user, accepted]
        }),
        stop: async () => ({
            seq: 4,
            kind: 'turn',
            payload: { requestId: 'req_1', generation: 1, state: 'stopped' }
        })
    }
    return request
}

test('owner epoch ignores an abandoned conversation response', async () => {
    const pending = delayed()
    const request = api()
    request.get = async (id) => (id === 2 ? { ...conversation, id: 2 } : pending.promise)
    const session = createDlcSession({ request })
    const local = session.state
    const first = session.select({ ...conversation, id: 1 })
    await session.select({ ...conversation, id: 2 })
    pending.resolve({ ...conversation, id: 1 })
    await first
    assert.equal(local.selected.id, 2)
    assert.equal(local.events.length, 0)
    session.dispose()
})

test('Vue state adapter observes async initialization and selection for rendering', async () => {
    const request = api([user])
    const session = createDlcSession({ request, wrapState: reactive })
    const observed = []
    const stop = watch(() => session.state.ready, (ready) => observed.push(ready), { flush: 'sync' })
    try {
        assert.equal(isReactive(session.state), true)
        await session.initialize()
        assert.equal(session.state.ready, true)
        assert.equal(session.state.selected.id, 'conv_1')
        assert.deepEqual(session.state.events.map((event) => event.seq), [1])
        assert.equal(session.state.conversations.length, 1)
        assert.deepEqual(observed, [true])
    } finally {
        stop()
        session.dispose()
    }
})

test('two clients resume through monotonic cursors with duplicate pages ignored', async () => {
    const pages = [user, accepted, progress]
    const request = api(pages)
    request.events = async (_id, after) => {
        // 后续页包含此前尚未入库、但重复出现的进度事件；游标必须继续推进。
        const result = after === 0 ? pages.slice(0, 2) : [...pages.slice(2), ...pages.slice(2)]
        return { events: result, nextAfter: result.at(-1)?.seq || after }
    }
    const client1 = createDlcSession({ request })
    const client2 = createDlcSession({ request })
    await client1.select(conversation)
    await client1.readEvents()
    await client2.select(conversation)
    await client2.readEvents()
    await client2.readEvents()
    assert.deepEqual(
        client1.state.events.map((item) => item.seq),
        [1, 2, 3]
    )
    assert.deepEqual(
        client2.state.events.map((item) => item.seq),
        [1, 2, 3]
    )
    assert.equal(client1.state.nextAfter, 3)
    assert.equal(client2.state.nextAfter, 3)
    client1.dispose()
    client2.dispose()
})

test('same request accepted replay does not issue a second local turn', async () => {
    const request = api()
    let turns = 0
    request.events = async (_id, after = 2) => ({ events: [], nextAfter: after })
    request.turn = async (_id, input) => {
        turns++
        assert.equal(input.baseVersion, 1)
        return {
            requestId: input.requestId,
            replayed: false,
            generation: 1,
            version: 2,
            events: [user, accepted]
        }
    }
    const session = createDlcSession({ request })
    await session.select(conversation)
    await session.send('开始学习')
    assert.equal(turns, 1)
    await assert.rejects(session.send('同会话不能并发'), (error) => error.code === 'ASSISTANT_BUSY')
    assert.equal(turns, 1)
    const stop = await session.stop()
    assert.equal(stop, undefined)
    assert.equal(session.state.events.at(-1).payload.state, 'stopped')
    session.dispose()
})

test('event cursor refuses regression and model key never enters public state', async () => {
    const request = api([user])
    request.events = async () => ({ events: [user], nextAfter: 0 })
    const session = createDlcSession({ request })
    await assert.rejects(session.select(conversation))
    assert.equal(session.state.errorCode, 'ASSISTANT_STALE')
    const fresh = createDlcSession({ request: api() })
    await fresh.initialize()
    assert.equal(fresh.state.modelOpen, false)
    assert.equal(JSON.stringify(fresh.state).includes('apiKey'), false)
    fresh.dispose()
    session.dispose()
})

test('first use opens model settings; real course names drive groups and suggestions', async () => {
    const request = api()
    request.getModel = async () => ({ model: '', baseUrl: '', hasApiKey: false })
    request.getProfile = async () => ({
        ...profile,
        subjects: ['计算机视觉', '矩阵论', '计算机视觉']
    })
    const session = createDlcSession({ request })
    await session.initialize()
    assert.equal(session.state.modelOpen, true)
    assert.deepEqual(workspaceSuggestions(session.state.profile), ['计算机视觉', '矩阵论'])
    assert.deepEqual(
        groupConversations(
            [{ ...conversation }, { ...conversation, id: 'g', workspace: 'global' }],
            session.state.profile
        ).map((item) => item.workspace),
        ['global', '计算机视觉']
    )
    assert.deepEqual(
        Object.keys(assistantLocales.en).sort(),
        Object.keys(assistantLocales.zh).sort()
    )
    assert.equal(
        assistantTranslator('en')('subjectFind', { subject: 'Computer Vision' }),
        'Find approved resources for Computer Vision'
    )
    session.dispose()
})

test('a previous request terminal event cannot close the newly accepted request', async () => {
    const previousAccepted = {
        seq: 2,
        kind: 'turn',
        payload: { requestId: 'old', generation: 1, state: 'accepted' }
    }
    const previousTerminal = {
        seq: 3,
        kind: 'turn',
        payload: { requestId: 'old', generation: 1, state: 'completed' }
    }
    const nextAccepted = {
        seq: 5,
        kind: 'turn',
        payload: { requestId: 'next', generation: 2, state: 'accepted' }
    }
    const request = api([user, previousAccepted, previousTerminal])
    request.events = async (_id, after) => ({
        events: [user, previousAccepted, previousTerminal].filter((event) => event.seq > after),
        nextAfter: Math.max(after, 3)
    })
    request.turn = async () => ({
        requestId: 'next',
        generation: 2,
        version: 2,
        events: [
            { seq: 4, kind: 'message', payload: { role: 'user', text: '新一轮' } },
            nextAccepted
        ]
    })
    const session = createDlcSession({ request })
    await session.initialize()
    await session.send('新一轮')
    assert.equal(session.state.selected.state, 'running')
    assert.equal(session.state.busy, true)
    session.dispose()
})

test('dispose clears prior-owner state and permits a fresh account initialization', async () => {
    const owner = reactive({ id: 7 })
    const profileReads = []
    const request = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => {
            profileReads.push(owner.id)
            return owner.id === 7
                ? { major: '甲院系', grade: '本科', subjects: ['旧课程'], preferences: {} }
                : { major: '乙院系', grade: '硕士', subjects: ['新课程'], preferences: {} }
        },
        getModel: async () => ({ model: owner.id === 7 ? '甲模型' : '乙模型', baseUrl: 'https://model.invalid/v1', hasApiKey: true, remember: false }),
        list: async () => ({ rows: owner.id === 7 ? [conversation] : [] }),
        get: async id => ({ ...conversation, id }),
        events: async () => ({ events: owner.id === 7 ? [{ ...user, payload: { role: 'assistant', text: '用户甲的私有问题' } }] : [], nextAfter: owner.id === 7 ? 1 : 0 })
    }
    const session = createDlcSession({ request })
    await session.initialize()
    assert.equal(session.state.events[0].payload.text, '用户甲的私有问题')
    owner.id = 8
    session.dispose()
    assert.equal(session.state.ready, false)
    assert.equal(session.state.selected, null)
    assert.deepEqual(session.state.events, [])
    assert.deepEqual(session.state.profile.subjects, [])
    assert.equal(session.state.nextAfter, 0)
    assert.equal(session.state.model.hasApiKey, false)
    await session.initialize()
    assert.deepEqual(profileReads, [7, 8])
    assert.equal(session.state.profile.major, '乙院系')
    assert.equal(session.state.model.model, '乙模型')
    assert.equal(session.state.ready, true)
    assert.doesNotMatch(JSON.stringify(session.state), /甲院系|旧课程|私有问题/)
    session.dispose()
})
