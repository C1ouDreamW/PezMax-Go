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

test('subject folders create, rename and delete through one manage action while preserving profile fields', async () => {
    let revision = 1
    let savedProfile = {
        major: '计算机科学', grade: '本科', subjects: ['高等数学'], goal: '期末复习',
        preferences: { language: 'zh' }, revision
    }
    const manageCalls = []
    const rows = [{ ...conversation, id: 'conv_math', title: '高数复习', workspace: '高等数学' }]
    const cloneProfile = () => ({
        ...savedProfile,
        subjects: [...savedProfile.subjects],
        preferences: { ...savedProfile.preferences }
    })
    const cloneRows = () => rows.map((item) => ({ ...item }))
    const request = {
        ...api(),
        getProfile: async () => cloneProfile(),
        list: async () => ({ rows: cloneRows() }),
        get: async (id) => ({ ...rows.find((item) => item.id === id) }),
        events: async (_id, after = 0) => ({ events: [], nextAfter: after }),
        create: async (input) => {
            const row = { ...conversation, id: 'conv_code', title: '程序设计问题', workspace: input.workspace, version: 1 }
            rows.push(row)
            return { ...row }
        },
        update: async () => { throw new Error('subject operations must not PATCH conversations') },
        saveProfile: async () => { throw new Error('subject operations must not PUT profile') },
        manageSubjects: async (input) => {
            manageCalls.push(input)
            if (input.action === 'create') {
                savedProfile = {
                    ...savedProfile,
                    subjects: [...savedProfile.subjects, input.name],
                    revision: ++revision
                }
                return {
                    profile: cloneProfile(),
                    workspace: input.name,
                    conversations: cloneRows(),
                    changed: input.name,
                    movedConversations: 0
                }
            }
            if (input.action === 'rename') {
                let moved = 0
                for (const row of rows) {
                    if ((row.workspace || 'global') === input.name) {
                        row.workspace = input.newName
                        moved += 1
                    }
                }
                savedProfile = {
                    ...savedProfile,
                    subjects: savedProfile.subjects.map((subject) => subject === input.name ? input.newName : subject),
                    revision: ++revision
                }
                return {
                    profile: cloneProfile(),
                    workspace: input.newName,
                    conversations: cloneRows(),
                    changed: input.newName,
                    movedConversations: moved
                }
            }
            if (input.action === 'delete') {
                let moved = 0
                for (const row of rows) {
                    if ((row.workspace || 'global') === input.name) {
                        row.workspace = 'global'
                        moved += 1
                    }
                }
                savedProfile = {
                    ...savedProfile,
                    subjects: savedProfile.subjects.filter((subject) => subject !== input.name),
                    revision: ++revision
                }
                return {
                    profile: cloneProfile(),
                    workspace: 'global',
                    conversations: cloneRows(),
                    changed: input.name,
                    movedConversations: moved
                }
            }
            throw Object.assign(new Error('unexpected action'), { code: 'ASSISTANT_UNKNOWN' })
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
    assert.deepEqual(manageCalls, [
        { action: 'create', name: '程序设计' },
        { action: 'rename', name: '程序设计', newName: '编程' },
        { action: 'delete', name: '编程' },
        { action: 'rename', name: '高等数学', newName: '高数' }
    ])
    assert.equal(manageCalls.every((payload) => !('userId' in payload) && !('url' in payload) && !('token' in payload)), true)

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
    assert.equal(manageCalls.length, 4, 'invalid input is rejected before any manage request')
    session.state.profile.subjects = Array.from({ length: 12 }, (_, index) => `科目${index + 1}`)
    await assert.rejects(session.createSubject('新科目'), (error) => error.code === 'ASSISTANT_SUBJECT_LIMIT')
    assert.equal(manageCalls.length, 4, 'subject limit is rejected before any manage request')
    session.dispose()
})

test('subjects can be reordered and idle conversations can move between subject workspaces', async () => {
    let savedProfile = {
        major: '计算机科学', grade: '本科', subjects: ['高等数学', '线性代数', '程序设计'],
        goal: '期末复习', preferences: { language: 'zh' }, revision: 2
    }
    const rows = [
        { ...conversation, id: 'conv_math', title: '高数复习', workspace: '高等数学' },
        { ...conversation, id: 'conv_algebra', title: '线代复习', workspace: '线性代数' },
        { ...conversation, id: 'conv_busy', title: '运行中的会话', workspace: '高等数学', state: 'running' }
    ]
    const manageCalls = []
    const cloneProfile = () => ({
        ...savedProfile,
        subjects: [...savedProfile.subjects],
        preferences: { ...savedProfile.preferences }
    })
    const cloneRows = () => rows.map((item) => ({ ...item }))
    const request = {
        ...api(),
        getProfile: async () => cloneProfile(),
        list: async () => ({ rows: cloneRows() }),
        get: async (id) => ({ ...rows.find((item) => item.id === id) }),
        events: async (_id, after = 0) => ({ events: [], nextAfter: after }),
        update: async () => { throw new Error('subject operations must not PATCH conversations') },
        saveProfile: async () => { throw new Error('subject operations must not PUT profile') },
        manageSubjects: async (input) => {
            manageCalls.push(input)
            if (input.action === 'reorder') {
                const order = savedProfile.subjects.filter((subject) => subject !== input.name)
                let index = order.indexOf(input.target)
                if (input.position === 'after') index += 1
                order.splice(index, 0, input.name)
                savedProfile = { ...savedProfile, subjects: order, revision: ++savedProfile.revision }
                return {
                    profile: cloneProfile(),
                    workspace: 'global',
                    conversations: cloneRows(),
                    changed: input.name,
                    movedConversations: 0
                }
            }
            if (input.action === 'move') {
                const row = rows.find((item) => item.id === input.conversationId)
                row.workspace = input.target
                row.version += 1
                return {
                    profile: cloneProfile(),
                    workspace: input.target,
                    conversations: cloneRows(),
                    changed: input.conversationId,
                    movedConversations: 1
                }
            }
            throw Object.assign(new Error('unexpected action'), { code: 'ASSISTANT_UNKNOWN' })
        }
    }
    const session = createDlcSession({ request })
    await session.initialize()
    await session.select(rows[0])
    assert.equal(session.state.workspace, '高等数学')
    await session.reorderSubject('程序设计', '高等数学', 'before')
    assert.deepEqual(session.state.profile.subjects, ['程序设计', '高等数学', '线性代数'])
    assert.deepEqual(savedProfile.subjects, ['程序设计', '高等数学', '线性代数'])
    assert.equal(session.state.workspace, '高等数学', 'reordering must not overwrite the current workspace with the response field')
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
    const callsBeforeRejected = manageCalls.length
    await assert.rejects(session.moveConversation('conv_algebra', '不存在'), (error) => error.code === 'ASSISTANT_SUBJECT_INVALID')
    await assert.rejects(session.moveConversation('conv_busy', '线性代数'), (error) => error.code === 'ASSISTANT_BUSY')
    await assert.rejects(session.reorderSubject('global', '程序设计'), (error) => error.code === 'ASSISTANT_SUBJECT_RESERVED')
    assert.equal(manageCalls.length, callsBeforeRejected, 'unknown workspace, busy move and reserved reorder fail before HTTP')
    assert.deepEqual(manageCalls, [
        { action: 'reorder', name: '程序设计', target: '高等数学', position: 'before' },
        { action: 'reorder', name: '线性代数', target: '程序设计', position: 'after' },
        { action: 'move', conversationId: 'conv_math', target: '线性代数' }
    ])
    session.dispose()
})

test('listSubjects and successful manage actions replace profile and conversations atomically', async () => {
    const calls = []
    const oldRows = [{ ...conversation, id: 'conv_old', workspace: '旧科目', version: 1 }]
    const newRows = [{ ...conversation, id: 'conv_old', workspace: '新科目', version: 2 }]
    const request = {
        ...api(),
        getProfile: async () => ({ ...profile, subjects: ['旧科目'], revision: 1 }),
        list: async () => ({ rows: oldRows.map((row) => ({ ...row })) }),
        get: async (id) => ({ ...oldRows[0], id }),
        events: async () => ({ events: [], nextAfter: 0 }),
        manageSubjects: async (input) => {
            calls.push(input)
            return {
                profile: { ...profile, subjects: ['新科目', '第二科目'], revision: 2 },
                workspace: 'global',
                conversations: newRows.map((row) => ({ ...row })),
                changed: '旧科目',
                movedConversations: 1
            }
        }
    }
    const session = createDlcSession({ request })
    await session.initialize()
    assert.equal(session.state.selected.id, 'conv_old')
    assert.equal(session.state.workspace, '旧科目')
    await session.listSubjects()
    assert.deepEqual(calls, [{ action: 'list' }])
    assert.deepEqual(session.state.profile.subjects, ['新科目', '第二科目'])
    assert.equal(session.state.profile.revision, 2)
    assert.deepEqual(session.state.conversations.map((item) => [item.id, item.workspace, item.version]), [
        ['conv_old', '新科目', 2]
    ])
    assert.equal(session.state.selected.workspace, '新科目')
    assert.equal(session.state.workspace, '新科目')
    session.dispose()
})

test('failed or malformed manage responses preserve controlled errors and leave old profile/conversations untouched', async () => {
    const rows = [{ ...conversation, id: 'conv_math', workspace: '高等数学', version: 3 }]
    let mode = 'malformed'
    const request = {
        ...api(),
        getProfile: async () => ({ ...profile, subjects: ['高等数学'], revision: 4 }),
        list: async () => ({ rows: rows.map((row) => ({ ...row })) }),
        get: async (id) => ({ ...rows[0], id }),
        events: async () => ({ events: [], nextAfter: 0 }),
        manageSubjects: async () => {
            if (mode === 'malformed') {
                return {
                    profile: { ...profile, subjects: ['不应写入'], revision: 5 },
                    conversations: undefined,
                    workspace: '不应写入',
                    changed: '不应写入',
                    movedConversations: 1
                }
            }
            throw Object.assign(new Error('upstream response body secret should not be displayed'), {
                response: {
                    status: 409,
                    data: {
                        error: 'ASSISTANT_SUBJECT_INVALID',
                        message: 'upstream response body secret should not be displayed'
                    }
                }
            })
        }
    }
    const session = createDlcSession({ request })
    await session.initialize()
    const beforeProfile = JSON.stringify(session.state.profile)
    const beforeRows = JSON.stringify(session.state.conversations)
    const beforeWorkspace = session.state.workspace
    const beforeSelected = JSON.stringify(session.state.selected)

    await assert.rejects(session.renameSubject('高等数学', '新名'), (error) => error.code === 'ASSISTANT_UNKNOWN')
    assert.equal(JSON.stringify(session.state.profile), beforeProfile)
    assert.equal(JSON.stringify(session.state.conversations), beforeRows)
    assert.equal(session.state.workspace, beforeWorkspace)
    assert.equal(JSON.stringify(session.state.selected), beforeSelected)

    mode = 'controlled-error'
    await assert.rejects(session.renameSubject('高等数学', '新名'), (error) => {
        assert.equal(error.code, 'ASSISTANT_SUBJECT_INVALID')
        return !error.message.includes('secret') && !error.message.includes('upstream') && !error.message.includes('{')
    })
    assert.equal(JSON.stringify(session.state.profile), beforeProfile)
    assert.equal(JSON.stringify(session.state.conversations), beforeRows)
    assert.equal(session.state.errorCode, '')
    assert.equal(JSON.stringify(session.state).includes('secret'), false)

    delete request.manageSubjects
    await assert.rejects(session.listSubjects(), (error) => error.code === 'ASSISTANT_UNAVAILABLE')
    session.dispose()
})

test('owner epoch ignores a subject manage response that resolves after dispose and account switch', async () => {
    const pending = delayed()
    const owner = { id: 7 }
    let manageCalls = 0
    const request = {
        ...api(),
        getProfile: async () => owner.id === 7
            ? { major: '甲院系', grade: '本科', subjects: ['旧课程'], preferences: {}, revision: 1 }
            : { major: '乙院系', grade: '硕士', subjects: ['新课程'], preferences: {}, revision: 1 },
        list: async () => ({ rows: owner.id === 7
            ? [{ ...conversation, id: 'conv_old_owner', workspace: '旧课程' }]
            : [{ ...conversation, id: 'conv_new_owner', workspace: '新课程' }] }),
        get: async (id) => ({ ...conversation, id }),
        events: async () => ({ events: [], nextAfter: 0 }),
        manageSubjects: async () => {
            manageCalls += 1
            return pending.promise
        }
    }
    const session = createDlcSession({ request })
    await session.initialize()
    const oldAction = session.renameSubject('旧课程', '旧课程新名')
    owner.id = 8
    session.dispose()
    await session.initialize()
    assert.deepEqual(session.state.profile.subjects, ['新课程'])
    pending.resolve({
        profile: { major: '甲院系', grade: '本科', subjects: ['旧课程新名'], preferences: {}, revision: 2 },
        workspace: '旧课程新名',
        conversations: [{ ...conversation, id: 'conv_old_owner', workspace: '旧课程新名' }],
        changed: '旧课程新名',
        movedConversations: 1
    })
    await oldAction
    assert.equal(manageCalls, 1)
    assert.deepEqual(session.state.profile.subjects, ['新课程'])
    assert.equal(session.state.profile.major, '乙院系')
    assert.deepEqual(session.state.conversations.map((item) => item.id), ['conv_new_owner'])
    assert.equal(JSON.stringify(session.state).includes('甲院系'), false)
    assert.equal(JSON.stringify(session.state).includes('旧课程新名'), false)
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
