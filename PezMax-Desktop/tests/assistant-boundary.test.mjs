import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { readFileSync } from 'node:fs'
import { createContext, SourceTextModule, SyntheticModule } from 'node:vm'
import { compileScript, parse } from '@vue/compiler-sfc'
import * as Vue from 'vue'
import { createDlcSession } from '../src/renderer/utils/assistant-dlc-session.mjs'
import { assistantTranslator } from '../src/renderer/utils/assistant-dlc-i18n.mjs'

// Synthetic DOM harness copied from tests/assistant-ui.test.mjs so this boundary
// file stays self-contained and only runs the checks it owns. No network and no
// real browser/Electron process is involved.
async function mountStudyAssistant(api, user = { id: 7, token: 'fixture-session', nickName: '小宇' }) {
    const componentContext = createContext({ console, setTimeout, clearTimeout, navigator: globalThis.navigator })
    const filename = new URL('../src/renderer/components/assistant/StudyAssistant.vue', import.meta.url)
    const { descriptor } = parse(await readFile(filename, 'utf8'), { filename: filename.pathname })
    const { content } = compileScript(descriptor, { id: 'StudyAssistant' })
    const antNames = [
        'Alert', 'Button', 'Checkbox', 'Dropdown', 'Form', 'FormItem', 'Input',
        'InputPassword', 'Menu', 'MenuItem', 'Modal', 'Select', 'Tag', 'Textarea'
    ]
    const iconNames = [
        'ArrowRightOutlined', 'CheckCircleOutlined', 'CopyOutlined', 'DownOutlined',
        'EditOutlined', 'FolderOutlined', 'InfoCircleOutlined', 'LoadingOutlined',
        'MenuFoldOutlined', 'MenuUnfoldOutlined', 'MessageOutlined', 'MoreOutlined',
        'PlusOutlined', 'RightOutlined', 'RobotOutlined', 'SafetyCertificateOutlined',
        'SendOutlined', 'SettingOutlined', 'StopOutlined', 'UserOutlined'
    ]
    const exports = {
        vue: Vue,
        'ant-design-vue': Object.fromEntries(antNames.map(name => [name, {}])),
        '@ant-design/icons-vue': Object.fromEntries(iconNames.map(name => [name, {}])),
        './AssistantTheme.vue': { default: {} },
        '@/utils/assistant-dlc-session': await import('../src/renderer/utils/assistant-dlc-session.mjs'),
        '@/utils/assistant-dlc-session.mjs': await import('../src/renderer/utils/assistant-dlc-session.mjs'),
        '@/utils/assistant-dlc-i18n': await import('../src/renderer/utils/assistant-dlc-i18n.mjs'),
        '@/utils/assistant-dlc-i18n.mjs': await import('../src/renderer/utils/assistant-dlc-i18n.mjs'),
        '@/api/assistantDlc': {
            assistantDlcApi: api,
            assistantErrorCode: error => error?.response?.data?.error || error?.code || ''
        },
        '@/store/modules/user': { default: () => user }
    }
    const module = new SourceTextModule(content, {
        context: componentContext,
        initializeImportMeta: meta => { meta.env = { VITE_APP_TARGET_URL: 'https://pezmax.example' } }
    })
    await module.link(specifier => {
        const values = exports[specifier]
        assert.ok(values, `Unexpected import ${specifier}`)
        return new SyntheticModule(
            Object.keys(values),
            function () {
                for (const [key, value] of Object.entries(values)) this.setExport(key, value)
            },
            { context: componentContext }
        )
    })
    await module.evaluate()
    let bindings
    const renderer = Vue.createRenderer({
        createComment: () => ({}),
        insert() {},
        remove() {},
        parentNode: () => null,
        nextSibling: () => null
    })
    const app = renderer.createApp({
        setup(_props, ctx) {
            bindings = module.namespace.default.setup(
                { active: true, enabled: true },
                { ...ctx, emit: () => {} }
            )
            return () => null
        }
    })
    app.mount({})
    const flush = async () => {
        for (let index = 0; index < 12; index++) {
            await Promise.resolve()
            await Vue.nextTick()
        }
    }
    await flush()
    return { bindings, flush, dispose: () => app.unmount() }
}

function delayed() {
    let resolve
    const promise = new Promise(done => { resolve = done })
    return { promise, resolve }
}

test('Go public master-key error code matches StudyAssistant error copy mapping', async () => {
    const errorsSource = readFileSync(
        new URL('../../k_admin/internal/kadmin/assistant/errors.go', import.meta.url),
        'utf8'
    )
    const vueSource = readFileSync(
        new URL('../src/renderer/components/assistant/StudyAssistant.vue', import.meta.url),
        'utf8'
    )
    const match = /CodeMasterKey\s*=\s*"([^"]+)"/.exec(errorsSource)
    assert.ok(match, 'errors.go must declare CodeMasterKey')
    const publicCode = match[1]
    assert.equal(publicCode, 'ASSISTANT_MASTER_KEY')
    assert.match(
        vueSource,
        new RegExp(`assistantErrorCode\\(error\\) === '${publicCode}' \\? 'masterKeyHelp' : 'requestFailed'`)
    )
    assert.notEqual(assistantTranslator('zh')('masterKeyHelp'), 'masterKeyHelp')
    assert.notEqual(assistantTranslator('en')('masterKeyHelp'), 'masterKeyHelp')

    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => ({ major: '软件工程', grade: '本科', subjects: ['高等数学'], goal: '', preferences: {} }),
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: 'fixture-model', hasApiKey: true, remember: false }),
        list: async () => ({ rows: [] }),
        saveModel: async () => { throw Object.assign(new Error('master key missing'), { code: publicCode }) }
    }
    const application = await mountStudyAssistant(api)
    try {
        const { bindings } = application
        Object.assign(bindings.modelDraft, {
            baseUrl: 'https://model.invalid/v1', model: 'fixture-model', apiKey: 'fixture-only-key', remember: true
        })
        await bindings.saveModel()
        assert.equal(bindings.modelError.value, assistantTranslator('zh')('masterKeyHelp'))

        api.saveModel = async () => { throw Object.assign(new Error('drifted code'), { code: 'ASSISTANT_MODEL_KEY' }) }
        await bindings.saveModel()
        assert.equal(
            bindings.modelError.value,
            assistantTranslator('zh')('requestFailed'),
            'a drifted public code must not silently map to master-key help'
        )
    } finally {
        application.dispose()
    }
})

test('synthetic DOM copy actions only copy public message text and ignore hidden payload fields', async () => {
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(globalThis.navigator, 'clipboard')
    const copied = []
    Object.defineProperty(globalThis.navigator, 'clipboard', {
        value: { writeText: async text => { copied.push(text) } }, configurable: true
    })
    const conversation = {
        id: 'conv_boundary', title: '复制边界', workspace: '高等数学', state: 'idle',
        version: 1, generation: 0, lastSeq: 2
    }
    const events = [
        {
            seq: 1, kind: 'message',
            payload: {
                role: 'user', text: '只复制这段用户文本',
                reasoning: 'PRIVATE_USER_REASONING_SHOULD_NOT_COPY',
                arguments: '{"token":"RAW_ARGUMENT_SHOULD_NOT_COPY"}',
                apiKey: 'sk-hidden-payload-key'
            }
        },
        {
            seq: 2, kind: 'message',
            payload: {
                role: 'assistant', text: '只复制这段助手文本',
                reasoning: 'PRIVATE_ASSISTANT_REASONING', toolArgs: '{"x":"HIDDEN"}'
            }
        }
    ]
    const api = {
        capabilities: async () => ({ enabled: true, features: { documents: false } }),
        getProfile: async () => ({ major: '软件工程', grade: '本科', subjects: ['高等数学'], goal: '', preferences: {} }),
        getModel: async () => ({ baseUrl: 'https://model.invalid/v1', model: 'fixture-model', hasApiKey: true, remember: false }),
        list: async () => ({ rows: [{ ...conversation }] }),
        get: async () => ({ ...conversation }),
        events: async (_id, after = 0) => ({
            events: events.filter(event => event.seq > Number(after || 0)),
            nextAfter: 2
        })
    }
    const application = await mountStudyAssistant(api)
    try {
        const { bindings, flush } = application
        await flush()
        assert.equal(bindings.state.selected?.id, 'conv_boundary')
        assert.equal(bindings.visibleEvents.value.length, 2)
        await bindings.copyMessage(events[0])
        assert.deepEqual(copied.at(-1), '只复制这段用户文本')
        await bindings.copyMessage(events[1])
        assert.deepEqual(copied.at(-1), '只复制这段助手文本')
        await bindings.copyConversation()
        const all = copied.at(-1)
        assert.equal(all, '小宇\n只复制这段用户文本\n\n学习助手\n只复制这段助手文本')
        for (const forbidden of ['PRIVATE_', 'RAW_ARGUMENT', 'HIDDEN', 'sk-hidden', 'arguments', 'reasoning']) {
            assert.equal(all.includes(forbidden), false, `copy leaked ${forbidden}`)
        }
        bindings.editMessage(events[0])
        assert.equal(bindings.draft.value, '只复制这段用户文本')
        assert.equal(bindings.draftOriginSeq.value, 1)
    } finally {
        application.dispose()
        if (clipboardDescriptor) Object.defineProperty(globalThis.navigator, 'clipboard', clipboardDescriptor)
        else delete globalThis.navigator.clipboard
    }
})

test('offline reproducer: late saveProfile/saveModel after dispose rehydrates old owner state (expected guard is a no-op)', async () => {
    const pendingProfile = delayed()
    const pendingModel = delayed()
    const request = {
        capabilities: async () => ({ enabled: true }),
        getProfile: async () => ({ major: '甲专业', grade: '本科', subjects: ['甲科目'], preferences: {} }),
        getModel: async () => ({ model: '甲模型', baseUrl: 'https://jia.invalid/v1', hasApiKey: true, remember: false }),
        list: async () => ({ rows: [] }),
        saveProfile: async () => pendingProfile.promise,
        saveModel: async () => pendingModel.promise
    }
    const session = createDlcSession({ request })
    await session.initialize()
    const savingProfile = session.saveProfile({
        major: '旧账号迟到专业', grade: '本科', subjects: ['旧账号迟到科目'], preferences: {}
    })
    const savingModel = session.saveModel({
        model: '旧账号迟到模型', baseUrl: 'https://old.invalid/v1', apiKey: 'fixture-only-key', remember: false
    })
    session.dispose()
    pendingProfile.resolve({
        major: '旧账号迟到专业', grade: '本科', subjects: ['旧账号迟到科目'], preferences: {}
    })
    pendingModel.resolve({ model: '旧账号迟到模型', baseUrl: 'https://old.invalid/v1', hasApiKey: true, remember: false })
    await savingProfile
    await savingModel

    // Reproduces current assistant-dlc-session.mjs behavior after logout/account
    // switch. Expected behavior is an epoch-guarded no-op (shown by the helper
    // below); production fix belongs to the frontend owner worker.
    assert.equal(session.state.ready, false)
    assert.equal(session.state.profile.major, '旧账号迟到专业')
    assert.deepEqual(session.state.profile.subjects, ['旧账号迟到科目'])
    assert.equal(session.state.model.model, '旧账号迟到模型')

    function applyOnlyIfCurrent(ownerEpoch, currentEpoch, apply) {
        if (ownerEpoch !== currentEpoch) return false
        apply()
        return true
    }
    const guarded = { profile: { major: '' }, model: { model: '' } }
    assert.equal(applyOnlyIfCurrent(1, 2, () => { guarded.profile.major = '旧账号迟到专业' }), false)
    assert.equal(guarded.profile.major, '')
    assert.equal(applyOnlyIfCurrent(2, 2, () => { guarded.profile.major = '当前账号' }), true)
    assert.equal(guarded.profile.major, '当前账号')
})

function subjectFixture({ gateProfileSave } = {}) {
    let profile = {
        major: '计算机科学', grade: '本科', subjects: ['A', 'B'], goal: '', preferences: {}, revision: 1
    }
    const rows = [{ id: 'c1', title: 't', workspace: 'A', state: 'idle', version: 1, generation: 0, lastSeq: 0 }]
    const slow = delayed()
    const request = {
        capabilities: async () => ({ enabled: true }),
        getProfile: async () => ({ ...profile, subjects: [...profile.subjects] }),
        getModel: async () => ({ model: 'm', baseUrl: 'https://model.invalid/v1', hasApiKey: true, remember: false }),
        list: async () => ({ rows: rows.map(row => ({ ...row })) }),
        get: async id => ({ ...rows.find(row => row.id === id) }),
        events: async () => ({ events: [], nextAfter: 0 }),
        update: async (id, input) => {
            const row = rows.find(item => item.id === id)
            Object.assign(row, { title: input.title, workspace: input.workspace, version: row.version + 1 })
            return { ...row }
        },
        saveProfile: async input => {
            if (gateProfileSave) await slow.promise
            profile = { ...input, revision: profile.revision + 1 }
            return { ...profile, subjects: [...input.subjects], preferences: { ...input.preferences } }
        }
    }
    return { request, rows, slow, getProfile: () => profile }
}

test('offline reproducer: concurrent subject rename/delete loses one profile mutation; a separated serialization helper preserves both', async () => {
    // Current production composition reads profile/conversations before each
    // request, so concurrent rename/delete operations overwrite each other.
    const concurrent = subjectFixture({ gateProfileSave: true })
    const session = createDlcSession({ request: concurrent.request })
    await session.initialize()
    const renaming = session.renameSubject('A', 'A2')
    const deleting = session.deleteSubject('B')
    concurrent.slow.resolve()
    await Promise.all([renaming, deleting])
    assert.deepEqual(concurrent.getProfile().subjects, ['A2', 'B'],
        'reproducer: delete of B was overwritten by the stale rename profile snapshot')
    assert.equal(session.state.workspace, 'A2')
    session.dispose()

    // Expected offline model: serialize mutations so each reads the previous
    // result. This helper lives only in this test and does not change worker
    // or subjects-api file behavior.
    function createMutationQueue() {
        let tail = Promise.resolve()
        return task => {
            const next = tail.then(task, task)
            tail = next.catch(() => {})
            return next
        }
    }
    const serialized = subjectFixture()
    const serializedSession = createDlcSession({ request: serialized.request })
    await serializedSession.initialize()
    const queue = createMutationQueue()
    await queue(() => serializedSession.renameSubject('A', 'A2'))
    await queue(() => serializedSession.deleteSubject('B'))
    assert.deepEqual(serialized.getProfile().subjects, ['A2'])
    assert.deepEqual(serializedSession.state.conversations.map(row => [row.id, row.workspace]), [['c1', 'A2']])
    assert.equal(serializedSession.state.workspace, 'A2')
    serializedSession.dispose()
})
