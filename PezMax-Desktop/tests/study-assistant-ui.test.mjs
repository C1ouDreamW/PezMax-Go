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
    let savedProfile = {
        major: '软件工程', grade: '本科', subjects: ['高等数学'], goal: '', preferences: {}, revision: 1
    }
    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => structuredClone(savedProfile),
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: 'fixture-model', hasApiKey: true, remember: false }),
        list: async () => ({ rows: [] }),
        get: async () => { throw new Error('no conversations in this fixture') },
        events: async () => { throw new Error('no conversations in this fixture') },
        create: async () => { throw new Error('not used') },
        update: async () => { throw new Error('not used') },
        saveProfile: async input => {
            calls.push(input.subjects)
            savedProfile = { ...input, revision: savedProfile.revision + 1 }
            return structuredClone(savedProfile)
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
        assert.deepEqual(calls, [['高等数学', '程序设计'], ['高等数学', '编程'], ['高等数学']])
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
