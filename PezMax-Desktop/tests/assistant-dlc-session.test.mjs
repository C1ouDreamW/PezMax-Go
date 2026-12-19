import test from 'node:test'
import assert from 'node:assert/strict'
import { isReactive, reactive, watch } from 'vue'
import {
    createDlcSession,
    groupConversations,
    normalizeSubjectName,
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
    request.list = async () => ({ rows: [] })
    request.getProfile = async () => ({
        ...profile,
        subjects: ['计算机视觉', '矩阵论', '计算机视觉']
    })
    const session = createDlcSession({ request })
    await session.initialize()
    assert.equal(session.state.modelOpen, true)
    assert.equal(session.state.workspace, 'global', 'no subject is chosen automatically')
    assert.deepEqual(workspaceSuggestions(session.state.profile), ['计算机视觉', '矩阵论'])
    assert.deepEqual(
        groupConversations(
            [{ ...conversation }, { ...conversation, id: 'g', workspace: 'global' }],
            session.state.profile
        ).map((item) => item.workspace),
        ['global', '计算机视觉', '矩阵论']
    )
    assert.deepEqual(
        Object.keys(assistantLocales.en).sort(),
        Object.keys(assistantLocales.zh).sort()
    )
    assert.equal(
        assistantTranslator('en')('subjectFind', { subject: 'Computer Vision' }),
        'Find approved resources for Computer Vision'
    )
    assert.equal(assistantTranslator('zh')('global'), '默认工作区')
    assert.equal(assistantTranslator('zh')('aiDisclaimer'), '内容由AI生成，可能会出错')
    assert.equal(assistantTranslator('en')('aiDisclaimer'), 'AI-generated content may be inaccurate.')
    session.dispose()
})

test('new chats stay in the default workspace until a subject folder is chosen', async () => {
    const created = []
    const request = api()
    request.list = async () => ({ rows: created.map((item) => ({ ...item })) })
    request.create = async (input) => {
        const row = { ...conversation, id: `conv_${created.length + 1}`, workspace: input.workspace, version: 1 }
        created.push(row)
        return { ...row }
    }
    request.get = async (id) => ({ ...created.find((item) => item.id === id) })
    request.events = async (_id, after = 0) => ({ events: [], nextAfter: after })
    const session = createDlcSession({ request })
    await session.initialize()
    assert.equal(session.state.workspace, 'global')
    assert.deepEqual(
        groupConversations(session.state.conversations, session.state.profile).map((group) => group.workspace),
        ['global', '计算机视觉']
    )
    await session.newConversation()
    assert.equal(created[0].workspace, 'global')
    assert.equal(session.state.selected.workspace, 'global')

    session.chooseWorkspace('计算机视觉')
    assert.equal(session.state.selected, null, 'choosing a folder opens a fresh context')
    assert.equal(session.state.workspace, '计算机视觉')
    await session.newConversation()
    assert.equal(created[1].workspace, '计算机视觉')
    assert.equal(session.state.selected.workspace, '计算机视觉')
    session.dispose()
})

test('subject folders create, rename and delete while preserving profile fields and moving chats', async () => {
    let revision = 1
    let savedProfile = {
        major: '计算机科学', grade: '本科', subjects: ['高等数学'], goal: '期末复习',
        preferences: { language: 'zh' }, revision
    }
    const savedPayloads = []
    const rows = [{ ...conversation, id: 'conv_math', title: '高数复习', workspace: '高等数学' }]
    const request = {
        ...api(),
        getProfile: async () => ({ ...savedProfile, subjects: [...savedProfile.subjects] }),
        list: async () => ({ rows: rows.map((item) => ({ ...item })) }),
        get: async (id) => ({ ...rows.find((item) => item.id === id) }),
        events: async (_id, after = 0) => ({ events: [], nextAfter: after }),
        create: async (input) => {
            const row = { ...conversation, id: 'conv_code', title: '程序设计问题', workspace: input.workspace, version: 1 }
            rows.push(row)
            return { ...row }
        },
        update: async (id, input) => {
            const row = rows.find((item) => item.id === id)
            Object.assign(row, { title: input.title, workspace: input.workspace, version: row.version + 1 })
            return { ...row }
        },
        saveProfile: async (input) => {
            savedPayloads.push(input)
            revision += 1
            savedProfile = { ...input, revision }
            return { ...savedProfile, subjects: [...input.subjects], preferences: { ...input.preferences } }
        }
    }
    const session = createDlcSession({ request })
    await session.initialize()
    assert.equal(session.state.selected.id, 'conv_math')

    await session.createSubject(' 程序设计 ')
    assert.deepEqual(session.state.profile.subjects, ['高等数学', '程序设计'])
    assert.equal(session.state.workspace, '程序设计')
    assert.equal(session.state.selected, null)

    await session.newConversation()
    assert.equal(session.state.selected.id, 'conv_code')
    assert.equal(session.state.selected.workspace, '程序设计')

    await session.renameSubject('程序设计', '编程')
    assert.equal(rows.find((item) => item.id === 'conv_code').workspace, '编程')
    assert.equal(session.state.selected.workspace, '编程')
    assert.equal(session.state.workspace, '编程')
    assert.deepEqual(session.state.profile.subjects, ['高等数学', '编程'])

    await session.deleteSubject('编程')
    assert.equal(rows.find((item) => item.id === 'conv_code').workspace, 'global')
    assert.equal(session.state.selected.workspace, 'global')
    assert.equal(session.state.workspace, 'global')
    assert.deepEqual(session.state.profile.subjects, ['高等数学'])

    await session.select(rows.find((item) => item.id === 'conv_math'))
    await session.renameSubject('高等数学', '高数')
    assert.equal(rows.find((item) => item.id === 'conv_math').workspace, '高数')
    assert.equal(session.state.workspace, '高数')
    assert.equal(session.state.selected.workspace, '高数')
    assert.equal(session.state.profile.major, '计算机科学')
    assert.equal(session.state.profile.grade, '本科')
    assert.equal(session.state.profile.goal, '期末复习')
    assert.deepEqual(session.state.profile.preferences, { language: 'zh' })
    assert.deepEqual(
        groupConversations(session.state.conversations, session.state.profile).map((group) => [
            group.workspace,
            group.rows.map((item) => item.id)
        ]),
        [['global', ['conv_code']], ['高数', ['conv_math']]]
    )
    assert.equal(savedPayloads.every((payload) => payload.major === '计算机科学' && payload.grade === '本科'), true)

    await assert.rejects(session.createSubject('   '), (error) => error.code === 'ASSISTANT_SUBJECT_REQUIRED')
    await assert.rejects(session.createSubject('默认工作区'), (error) => error.code === 'ASSISTANT_SUBJECT_RESERVED')
    await assert.rejects(session.createSubject('default workspace'), (error) => error.code === 'ASSISTANT_SUBJECT_RESERVED')
    await assert.rejects(session.createSubject('高数'), (error) => error.code === 'ASSISTANT_SUBJECT_DUPLICATE')
    await assert.rejects(session.createSubject('a\u0000b'), (error) => error.code === 'ASSISTANT_SUBJECT_INVALID')
    assert.equal(normalizeSubjectName('高等数学'), '高等数学')
    await assert.rejects(session.renameSubject('global', '其他'), (error) => error.code === 'ASSISTANT_SUBJECT_RESERVED')
    await assert.rejects(session.deleteSubject('global'), (error) => error.code === 'ASSISTANT_SUBJECT_RESERVED')
    await assert.rejects(session.renameSubject('不存在的科目', '其他'), (error) => error.code === 'ASSISTANT_SUBJECT_INVALID')
    assert.throws(() => normalizeSubjectName('课'.repeat(65)), (error) => error.code === 'ASSISTANT_SUBJECT_INVALID')
    session.state.profile.subjects = Array.from({ length: 12 }, (_, index) => `科目${index + 1}`)
    await assert.rejects(session.createSubject('新科目'), (error) => error.code === 'ASSISTANT_SUBJECT_LIMIT')
    session.dispose()
})

test('subjects can be reordered and idle conversations can move between subject workspaces', async () => {
    let savedProfile = {
        major: '计算机科学', grade: '本科', subjects: ['高等数学', '线性代数', '程序设计'],
        goal: '期末复习', preferences: { language: 'zh' }, revision: 2
    }
    const rows = [
        { ...conversation, id: 'conv_math', title: '高数复习', workspace: '高等数学' },
        { ...conversation, id: 'conv_algebra', title: '线代复习', workspace: '线性代数' }
    ]
    const request = {
        ...api(),
        getProfile: async () => ({ ...savedProfile, subjects: [...savedProfile.subjects] }),
        list: async () => ({ rows: rows.map((item) => ({ ...item })) }),
        get: async (id) => ({ ...rows.find((item) => item.id === id) }),
        events: async (_id, after = 0) => ({ events: [], nextAfter: after }),
        saveProfile: async (input) => {
            savedProfile = { ...input, revision: savedProfile.revision + 1 }
            return { ...savedProfile, subjects: [...input.subjects], preferences: { ...input.preferences } }
        },
        update: async (id, input) => {
            const row = rows.find((item) => item.id === id)
            Object.assign(row, { title: input.title, workspace: input.workspace, version: row.version + 1, updatedAt: 'moved' })
            return { ...row }
        }
    }
    const session = createDlcSession({ request })
    await session.initialize()
    await session.select(rows[0])
    await session.reorderSubject('程序设计', '高等数学', 'before')
    assert.deepEqual(session.state.profile.subjects, ['程序设计', '高等数学', '线性代数'])
    assert.deepEqual(savedProfile.subjects, ['程序设计', '高等数学', '线性代数'])
    assert.equal(savedProfile.major, '计算机科学')
    assert.equal(savedProfile.grade, '本科')
    assert.equal(savedProfile.goal, '期末复习')
    assert.deepEqual(savedProfile.preferences, { language: 'zh' })

    await session.reorderSubject('线性代数', '程序设计', 'after')
    assert.deepEqual(session.state.profile.subjects, ['程序设计', '线性代数', '高等数学'])

    await session.moveConversation('conv_math', '线性代数')
    assert.equal(rows.find((item) => item.id === 'conv_math').workspace, '线性代数')
    assert.equal(session.state.selected.workspace, '线性代数')
    assert.equal(session.state.workspace, '线性代数')
    assert.equal(rows.find((item) => item.id === 'conv_algebra').workspace, '线性代数')
    await assert.rejects(session.moveConversation('conv_algebra', '不存在'), (error) => error.code === 'ASSISTANT_SUBJECT_INVALID')
    await assert.rejects(session.reorderSubject('global', '程序设计'), (error) => error.code === 'ASSISTANT_SUBJECT_RESERVED')
    session.dispose()
})

test('a completed turn refreshes sidebar profile and conversations changed by the subject skill', async () => {
    let profileReads = 0
    let listReads = 0
    const running = { ...conversation, id: 'conv_skill', workspace: '高等数学', state: 'running', generation: 1, activeRequestId: 'req_skill', version: 2 }
    const terminal = {
        seq: 2, kind: 'turn', payload: { requestId: 'req_skill', generation: 1, state: 'completed' }
    }
    const request = api([{ ...user, seq: 1 }, terminal])
    request.list = async () => {
        listReads += 1
        return { rows: [{ ...running, ...(listReads > 1 ? { workspace: '大学英语', state: 'idle', version: 5 } : {}) }] }
    }
    request.get = async (id) => ({ ...running, id })
    request.getProfile = async () => {
        profileReads += 1
        return {
            ...profile,
            subjects: profileReads > 1 ? ['高等数学', '大学英语'] : ['高等数学'],
            revision: profileReads
        }
    }
    request.events = async (_id, after = 0) => ({
        events: [{ ...user, seq: 1 }, terminal].filter((event) => event.seq > after),
        nextAfter: 2
    })
    const session = createDlcSession({ request, pollMs: 0 })
    try {
        await session.initialize()
        assert.equal(profileReads, 2, 'initial load plus refresh after the terminal turn')
        assert.equal(listReads, 2, 'initial list plus refresh after the terminal turn')
        assert.deepEqual(session.state.profile.subjects, ['高等数学', '大学英语'])
        assert.equal(session.state.selected.workspace, '大学英语')
        assert.equal(session.state.workspace, '大学英语')
        assert.equal(session.state.selected.state, 'idle')
    } finally { session.dispose() }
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
