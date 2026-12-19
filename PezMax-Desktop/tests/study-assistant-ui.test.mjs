import test from 'node:test'
import assert from 'node:assert/strict'
import { mountAssistant } from './assistant-ui.test.mjs'
import { reactive } from 'vue'

test('first mount opens model configuration, then guides a real course profile and welcome', async () => {
    const calls = []
    let savedProfile = { major: '', grade: '', subjects: [], goal: '', preferences: {} }
    const api = {
        capabilities: async () => { calls.push('capabilities'); return { enabled: true, features: { documents: false } } },
        getProfile: async () => { calls.push('profile'); return { major: '', grade: '', subjects: [], goal: '', preferences: {} } },
        getModel: async () => { calls.push('model'); return { model: '', baseUrl: '', hasApiKey: false, remember: false } },
        list: async () => { calls.push('list'); return { rows: [] } },
        saveModel: async input => ({ baseUrl: input.baseUrl, model: input.model, hasApiKey: true, remember: false }),
        saveProfile: async input => {
            calls.push('saveProfile')
            savedProfile = { ...input, revision: (savedProfile.revision || 0) + 1 }
            return structuredClone(savedProfile)
        },
        get: async () => { throw new Error('empty welcome must not select a conversation') },
        events: async () => { throw new Error('empty welcome must not load thread events') }
    }
    const application = await mountAssistant('StudyAssistant', { active: true, enabled: true }, {
        '@/store/modules/user': { default: () => ({ id: 7, token: 'fixture-session', nickName: 'Xiaoyu' }) }
    }, { api })
    try {
        const { bindings, flush } = application
        assert.deepEqual(calls, ['capabilities', 'profile', 'model', 'list'])
        assert.equal(bindings.state.ready, true)
        assert.equal(bindings.state.modelOpen, true, 'missing model must open settings on first mount')
        Object.assign(bindings.modelDraft, { baseUrl: 'https://model.invalid/v1', model: 'fixture-model', apiKey: 'fixture-only-key', remember: false })
        await bindings.saveModel()
        await flush()
        assert.equal(bindings.state.modelOpen, false)
        assert.equal(bindings.state.profileOpen, true, 'empty real profile must request initialization after model setup')
        Object.assign(bindings.profileDraft, { major: '软件工程', grade: '本科', subjects: ['高等数学'] })
        await bindings.saveProfile()
        await flush()
        assert.equal(bindings.state.profileOpen, false)
        assert.equal(bindings.userStore.nickName, 'Xiaoyu')
        assert.equal(bindings.state.workspace, 'global', 'saving a profile must not redirect new chats into a subject')
        assert.equal(bindings.welcomeTitle.value, '今天想学点什么？')
        assert.equal(bindings.workspaceLabel('global'), '默认工作区')
        assert.deepEqual(bindings.groups.value.map(group => group.workspace), ['global', '高等数学'])
        assert.equal(bindings.t('aiDisclaimer'), '内容由AI生成，可能会出错')
        bindings.chooseWorkspace('高等数学')
        await flush()
        assert.equal(bindings.state.workspace, '高等数学')
        assert.equal(bindings.welcomeTitle.value, '想在高等数学里学点什么？')
        assert.ok(bindings.suggestions.value.every(suggestion => suggestion.text.includes('高等数学')))
    } finally {
        application.dispose()
    }
})

test('subject folders are created, renamed and removed through the real component handlers', async () => {
    const calls = []
    const rows = []
    let savedProfile = {
        major: '软件工程', grade: '本科', subjects: ['高等数学'], goal: '', preferences: {}, revision: 1
    }
    const cloneProfile = () => structuredClone(savedProfile)
    const cloneRows = () => rows.map(row => ({ ...row }))
    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => cloneProfile(),
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: 'fixture-model', hasApiKey: true, remember: false }),
        list: async () => ({ rows: cloneRows() }),
        get: async () => { throw new Error('no conversations in this fixture') },
        events: async () => { throw new Error('no conversations in this fixture') },
        create: async () => { throw new Error('not used') },
        update: async () => { throw new Error('subject operations must not PATCH conversations') },
        saveProfile: async () => { throw new Error('subject operations must not PUT profile') },
        manageSubjects: async input => {
            calls.push(input)
            if (input.action === 'create') {
                savedProfile = {
                    ...savedProfile,
                    subjects: [...savedProfile.subjects, input.name],
                    revision: savedProfile.revision + 1
                }
                return {
                    profile: cloneProfile(), workspace: input.name, conversations: cloneRows(),
                    changed: input.name, movedConversations: 0
                }
            }
            if (input.action === 'rename') {
                let moved = 0
                for (const row of rows) {
                    if ((row.workspace || 'global') === input.name) { row.workspace = input.newName; moved++ }
                }
                savedProfile = {
                    ...savedProfile,
                    subjects: savedProfile.subjects.map(subject => subject === input.name ? input.newName : subject),
                    revision: savedProfile.revision + 1
                }
                return {
                    profile: cloneProfile(), workspace: input.newName, conversations: cloneRows(),
                    changed: input.newName, movedConversations: moved
                }
            }
            if (input.action === 'delete') {
                let moved = 0
                for (const row of rows) {
                    if ((row.workspace || 'global') === input.name) { row.workspace = 'global'; moved++ }
                }
                savedProfile = {
                    ...savedProfile,
                    subjects: savedProfile.subjects.filter(subject => subject !== input.name),
                    revision: savedProfile.revision + 1
                }
                return {
                    profile: cloneProfile(), workspace: 'global', conversations: cloneRows(),
                    changed: input.name, movedConversations: moved
                }
            }
            throw Object.assign(new Error('unexpected action'), { code: 'ASSISTANT_UNKNOWN' })
        }
    }
    const application = await mountAssistant('StudyAssistant', { active: true, enabled: true }, {
        '@/store/modules/user': { default: () => ({ id: 7, token: 'fixture-session', nickName: 'Xiaoyu' }) }
    }, { api })
    try {
        const { bindings, flush } = application
        assert.deepEqual(bindings.groups.value.map(group => group.workspace), ['global', '高等数学'])
        bindings.openCreateSubject()
        bindings.subjectEditor.name = '  程序设计 '
        await bindings.saveSubject()
        await flush()
        assert.equal(bindings.subjectEditor.open, false)
        assert.deepEqual(bindings.state.profile.subjects, ['高等数学', '程序设计'])
        assert.equal(bindings.state.workspace, '程序设计')
        assert.equal(bindings.welcomeTitle.value, '想在程序设计里学点什么？')

        bindings.openCreateSubject()
        bindings.subjectEditor.name = '高等数学'
        await bindings.saveSubject()
        assert.equal(bindings.subjectEditor.open, true)
        assert.equal(bindings.subjectEditor.error, '这个科目已经存在。')
        bindings.closeSubjectEditor()

        bindings.openRenameSubject('程序设计')
        bindings.subjectEditor.name = '编程'
        await bindings.saveSubject()
        await flush()
        assert.deepEqual(bindings.state.profile.subjects, ['高等数学', '编程'])
        assert.equal(bindings.state.workspace, '编程')

        bindings.askDeleteSubject('编程')
        assert.equal(bindings.deleteTarget.value, '编程')
        await bindings.confirmDeleteSubject()
        await flush()
        assert.equal(bindings.deleteTarget.value, '')
        assert.deepEqual(bindings.state.profile.subjects, ['高等数学'])
        assert.equal(bindings.state.workspace, 'global')
        assert.deepEqual(bindings.groups.value.map(group => group.workspace), ['global', '高等数学'])
        assert.deepEqual(calls, [
            { action: 'create', name: '程序设计' },
            { action: 'rename', name: '程序设计', newName: '编程' },
            { action: 'delete', name: '编程' }
        ])
    } finally {
        application.dispose()
    }
})

test('message copy, copy-all and edit-after-resend keep original history intact', async () => {
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(globalThis.navigator, 'clipboard')
    const copied = []
    Object.defineProperty(globalThis.navigator, 'clipboard', {
        value: { writeText: async text => { copied.push(text) } }, configurable: true
    })
    const sent = []
    const conversation = {
        id: 'conv_copy', title: '消息操作', workspace: '高等数学', state: 'idle',
        version: 3, generation: 1, lastSeq: 3
    }
    const originalUser = { seq: 1, kind: 'message', payload: { role: 'user', text: '原始问题，需要保留。' } }
    const originalAssistant = { seq: 2, kind: 'message', payload: { role: 'assistant', text: '这是助手的原始回答。' } }
    const completed = { seq: 3, kind: 'turn', payload: { requestId: 'req_old', generation: 1, state: 'completed' } }
    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => ({
            major: '软件工程', grade: '本科', subjects: ['高等数学'], goal: '', preferences: {}, revision: 1
        }),
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: 'fixture-model', hasApiKey: true, remember: false }),
        list: async () => ({ rows: [{ ...conversation }] }),
        get: async () => ({ ...conversation }),
        events: async (_id, after = 0) => {
            const events = [originalUser, originalAssistant, completed].filter(event => event.seq > Number(after || 0))
            return { events, nextAfter: Math.max(Number(after || 0), events.at(-1)?.seq || 0) }
        },
        turn: async (_id, input) => {
            sent.push(input.text)
            return {
                requestId: input.requestId, generation: 2, version: 4,
                events: [
                    { seq: 4, kind: 'message', payload: { role: 'user', text: input.text } },
                    { seq: 5, kind: 'turn', payload: { requestId: input.requestId, generation: 2, state: 'accepted' } }
                ]
            }
        },
        stop: async () => ({ seq: 6, kind: 'turn', payload: { requestId: 'new', generation: 2, state: 'stopped' } })
    }
    const application = await mountAssistant('StudyAssistant', { active: true, enabled: true }, {
        '@/store/modules/user': { default: () => ({ id: 7, token: 'fixture-session', nickName: '小宇' }) }
    }, { api })
    try {
        const { bindings, flush } = application
        assert.equal(bindings.state.events.length, 3)
        const userEvent = bindings.state.events.find(event => event.seq === 1)
        await bindings.copyMessage(userEvent)
        assert.equal(copied.at(-1), '原始问题，需要保留。')
        assert.equal(bindings.copiedKey.value, 'message:1')
        await bindings.copyMessage(originalAssistant)
        assert.equal(copied.at(-1), '这是助手的原始回答。')
        await bindings.copyConversation()
        assert.equal(copied.at(-1), '小宇\n原始问题，需要保留。\n\n学习助手\n这是助手的原始回答。')
        assert.equal(copied.at(-1).includes('completed'), false)
        assert.equal(bindings.copiedKey.value, 'conversation')

        bindings.editMessage(userEvent)
        await flush()
        assert.equal(bindings.draft.value, '原始问题，需要保留。')
        assert.equal(bindings.draftOriginSeq.value, 1)
        assert.equal(bindings.t('editNotice'), '原消息会保留；修改后的内容会作为新一轮发送。')
        bindings.draft.value = '修改后的追问，原问题不改写。'
        await bindings.submit()
        await flush()
        assert.deepEqual(sent, ['修改后的追问，原问题不改写。'])
        assert.equal(bindings.draftOriginSeq.value, null)
        assert.equal(bindings.state.events.find(event => event.seq === 1).payload.text, '原始问题，需要保留。')
        assert.equal(bindings.state.events.find(event => event.seq === 4).payload.text, '修改后的追问，原问题不改写。')
        assert.equal(bindings.visibleEvents.value.some(event => event.kind === 'progress'), false)
    } finally {
        application.dispose()
        if (clipboardDescriptor) Object.defineProperty(globalThis.navigator, 'clipboard', clipboardDescriptor)
        else delete globalThis.navigator.clipboard
    }
})

test('drag handlers reorder subject folders and move an idle chat to another subject', async () => {
    let savedProfile = {
        major: '软件工程', grade: '本科', subjects: ['高等数学', '线性代数'], goal: '', preferences: {}, revision: 1
    }
    const rows = [{ id: 'conv_drag', title: '拖动会话', workspace: '高等数学', state: 'idle', version: 1, generation: 0, lastSeq: 0 }]
    const moved = []
    const actions = []
    const cloneProfile = () => structuredClone(savedProfile)
    const cloneRows = () => rows.map(row => ({ ...row }))
    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => cloneProfile(),
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: 'fixture-model', hasApiKey: true, remember: false }),
        list: async () => ({ rows: cloneRows() }),
        get: async () => ({ ...rows[0] }),
        events: async () => ({ events: [], nextAfter: 0 }),
        saveProfile: async () => { throw new Error('subject operations must not PUT profile') },
        update: async () => { throw new Error('subject operations must not PATCH conversations') },
        manageSubjects: async input => {
            actions.push(input)
            if (input.action === 'reorder') {
                const order = savedProfile.subjects.filter(subject => subject !== input.name)
                let index = order.indexOf(input.target)
                if (input.position === 'after') index += 1
                order.splice(index, 0, input.name)
                savedProfile = { ...savedProfile, subjects: order, revision: savedProfile.revision + 1 }
                return {
                    profile: cloneProfile(), workspace: 'global', conversations: cloneRows(),
                    changed: input.name, movedConversations: 0
                }
            }
            if (input.action === 'move') {
                moved.push({ id: input.conversationId, workspace: input.target })
                Object.assign(rows[0], { workspace: input.target, version: rows[0].version + 1 })
                return {
                    profile: cloneProfile(), workspace: input.target, conversations: cloneRows(),
                    changed: input.conversationId, movedConversations: 1
                }
            }
            throw Object.assign(new Error('unexpected action'), { code: 'ASSISTANT_UNKNOWN' })
        }
    }
    const application = await mountAssistant('StudyAssistant', { active: true, enabled: true }, {
        '@/store/modules/user': { default: () => ({ id: 7, token: 'fixture-session', nickName: '小宇' }) }
    }, { api })
    const transfer = () => ({ effectAllowed: '', dropEffect: '', setData() {} })
    const dragEvent = (clientY = 101) => ({
        dataTransfer: transfer(), clientY, preventDefault() {},
        currentTarget: { getBoundingClientRect: () => ({ top: 100, height: 30 }) }
    })
    try {
        const { bindings, flush } = application
        assert.equal(bindings.canReorderSubject('高等数学'), true)
        assert.equal(bindings.canReorderSubject('global'), false)
        bindings.onSubjectDragStart({ dataTransfer: transfer(), preventDefault() {} }, '线性代数')
        bindings.onWorkspaceDragOver(dragEvent(101), '高等数学')
        assert.equal(bindings.dragState.target, '高等数学')
        assert.equal(bindings.dragState.position, 'before')
        await bindings.onWorkspaceDrop(dragEvent(), '高等数学')
        await flush()
        assert.deepEqual(bindings.state.profile.subjects, ['线性代数', '高等数学'])
        assert.deepEqual(savedProfile.subjects, ['线性代数', '高等数学'])
        assert.equal(bindings.dragState.kind, '')

        assert.equal(bindings.state.selected?.id, 'conv_drag')
        bindings.onConversationDragStart({ dataTransfer: transfer(), preventDefault() {} }, rows[0])
        bindings.onWorkspaceDragOver(dragEvent(), '线性代数')
        await bindings.onWorkspaceDrop(dragEvent(), '线性代数')
        await flush()
        assert.deepEqual(moved, [{ id: 'conv_drag', workspace: '线性代数' }])
        assert.equal(bindings.state.conversations.find(row => row.id === 'conv_drag').workspace, '线性代数')
        assert.equal(bindings.state.selected.workspace, '线性代数')
        assert.equal(bindings.state.workspace, '线性代数')
        assert.deepEqual(actions, [
            { action: 'reorder', name: '线性代数', target: '高等数学', position: 'before' },
            { action: 'move', conversationId: 'conv_drag', target: '线性代数' }
        ])
    } finally {
        application.dispose()
    }
})

test('account changes clear course and model drafts before loading another user', async () => {
    const user = reactive({ id: 7, token: 'fixture-token-a', nickName: '甲测试' })
    const reads = []
    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => {
            reads.push(user.id)
            return user.id === 7
                ? { major: '甲课程画像', grade: '本科', subjects: ['甲课程'], goal: '甲目标', preferences: {} }
                : { major: '', grade: '', subjects: [], goal: '', preferences: {} }
        },
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: `fixture-model-${user.id}`, hasApiKey: true, remember: false }),
        list: async () => ({ rows: [] })
    }
    const application = await mountAssistant('StudyAssistant', { active: true, enabled: true }, {
        '@/store/modules/user': { default: () => user }
    }, { api })
    try {
        const { bindings, flush } = application
        bindings.openProfile()
        bindings.modelDraft.apiKey = 'fixture-only-empty-after-account-change'
        user.id = 8
        user.token = 'fixture-token-b'
        user.nickName = '乙测试'
        await flush()
        assert.deepEqual(reads, [7, 8])
        assert.equal(bindings.state.ready, true)
        assert.equal(bindings.state.profileOpen, true)
        assert.equal(bindings.profileDraft.major, '')
        assert.deepEqual([...bindings.profileDraft.subjects], [])
        assert.equal(bindings.modelDraft.apiKey, '')
        assert.equal(bindings.state.model.model, 'fixture-model-8')
        assert.equal(bindings.userStore.nickName, '乙测试')
    } finally {
        application.dispose()
    }
})
