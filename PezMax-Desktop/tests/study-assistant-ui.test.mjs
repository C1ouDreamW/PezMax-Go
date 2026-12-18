import test from 'node:test'
import assert from 'node:assert/strict'
import { mountAssistant } from './assistant-ui.test.mjs'
import { reactive } from 'vue'

test('first mount opens model configuration, then guides a real course profile and welcome', async () => {
    const calls = []
    const api = {
        capabilities: async () => { calls.push('capabilities'); return { enabled: true, features: { documents: false } } },
        getProfile: async () => { calls.push('profile'); return { major: '', grade: '', subjects: [], goal: '', preferences: {} } },
        getModel: async () => { calls.push('model'); return { model: '', baseUrl: '', hasApiKey: false, remember: false } },
        list: async () => { calls.push('list'); return { rows: [] } },
        saveModel: async input => ({ baseUrl: input.baseUrl, model: input.model, hasApiKey: true, remember: false }),
        saveProfile: async input => ({ ...input, revision: 1 }),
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
        assert.ok(bindings.greeting.value.length > 0)
        assert.equal(bindings.state.workspace, '高等数学')
        assert.ok(bindings.suggestions.value.every(suggestion => suggestion.text.includes('高等数学')))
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
