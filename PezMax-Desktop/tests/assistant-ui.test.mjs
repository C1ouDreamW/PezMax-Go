import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import * as vm from 'node:vm'
import { compileScript, parse } from '@vue/compiler-sfc'
import * as Vue from 'vue'
import {
    createUploadAssistantSession,
    createUploadAssistantState
} from '../src/renderer/utils/upload-assistant-session.mjs'
import * as uploadContracts from '../src/shared/upload-assistant.mjs'
import * as readingContracts from '../src/shared/reading-assistant.mjs'
import * as knowledgeContracts from '../src/shared/knowledge-assistant.mjs'
import {
    createKnowledgeSession,
    createKnowledgeState
} from '../src/renderer/utils/knowledge-assistant-session.mjs'
import { createReadingAssistantSession } from '../src/renderer/utils/reading-assistant-session.mjs'
import {
    createAssistantSession,
    createAssistantState
} from '../src/renderer/utils/assistant-session.mjs'

// The acceptance command runs without --experimental-vm-modules, so evaluate
// the small ESM fragments emitted by Vue using a plain vm.Script after
// translating imports/exports. This keeps the real SFC setup code under test
// without depending on SourceTextModule.
function evaluateModuleSource(source, context, synthetic, env, filename = 'module.mjs') {
    const bindings = []
    const importPattern = /^import\s+([\s\S]*?)\s+from\s+['"]([^'"]+)['"]\s*;?[ \t\r]*$/gm
    const body = source.replace(importPattern, (_match, clause, specifier) => {
        assert.ok(
            Object.prototype.hasOwnProperty.call(synthetic, specifier),
            `Unexpected import ${specifier}`
        )
        const valueRef = `__synthetic[${JSON.stringify(specifier)}]`
        const trimmed = clause.trim()
        if (trimmed.startsWith('{')) {
            const inner = trimmed.slice(1, trimmed.lastIndexOf('}'))
            for (const item of inner.split(',').map(part => part.trim()).filter(Boolean)) {
                const match = /^([A-Za-z_$][\w$]*)(?:\s+as\s+([A-Za-z_$][\w$]*))?$/.exec(item)
                assert.ok(match, `Unsupported import binding ${item}`)
                const imported = match[1]
                const local = match[2] || imported
                assert.ok(
                    Object.prototype.hasOwnProperty.call(synthetic[specifier], imported),
                    `Missing export ${imported} from ${specifier}`
                )
                bindings.push(`const ${local} = ${valueRef}[${JSON.stringify(imported)}];`)
            }
        } else if (trimmed.startsWith('* as ')) {
            const local = trimmed.slice(5).trim()
            bindings.push(`const ${local} = ${valueRef};`)
        } else {
            assert.match(trimmed, /^[A-Za-z_$][\w$]*$/, `Unsupported import clause ${trimmed}`)
            assert.ok(
                Object.prototype.hasOwnProperty.call(synthetic[specifier], 'default'),
                `Missing default export from ${specifier}`
            )
            bindings.push(`const ${trimmed} = ${valueRef}.default;`)
        }
        return ''
    })
    const exportedNames = []
    const transformed = body
        .replace(
            /^export\s+(?:async\s+)?(?:const|let|var|function|class)\s+([A-Za-z_$][\w$]*)/gm,
            (match, name) => {
                exportedNames.push(name)
                return match.replace(/^export\s+/, '')
            }
        )
        .replace(/^export\s+default\s+/m, 'const __default = ')
        .replace(/\bimport\.meta\b/g, '__importMeta')
    assert.equal(/^\s*(?:import|export)\s/m.test(transformed), false, 'untranslated ESM syntax')
    const hasDefault = /const __default = /.test(transformed)
    if (hasDefault) exportedNames.push('default')
    const returnEntries = exportedNames
        .filter((name, index) => exportedNames.indexOf(name) === index)
        .map(name => `${JSON.stringify(name)}: ${name === 'default' ? '__default' : name}`)
    const wrapper = new vm.Script(
        `(function(__synthetic, __importMeta) {\n'use strict';\n${bindings.join('\n')}\n${transformed}\n;return {${returnEntries.join(', ')}};\n})`,
        { filename }
    )
    return wrapper.runInContext(context)(synthetic, { env: env || {} })
}

// Execute the real SFC event handlers and lifecycle, without model credentials
// or network access. Ant's visual internals are covered by the production build.
export async function mountAssistant(name, props = {}, imports = {}, options = {}) {
    const context = vm.createContext({ console, setTimeout, clearTimeout, navigator: globalThis.navigator })
    const filename = new URL(`../src/renderer/components/assistant/${name}.vue`, import.meta.url)
    const { descriptor } = parse(await readFile(filename, 'utf8'), { filename: filename.pathname })
    const { content } = compileScript(descriptor, { id: name })
    const antNames = [
        'Alert',
        'Button',
        'Card',
        'Checkbox',
        'Drawer',
        'Empty',
        'Form',
        'FormItem',
        'Input',
        'InputPassword',
        'InputNumber',
        'Menu',
        'MenuItem',
        'Select',
        'Modal',
        'Popconfirm',
        'Spin',
        'Tag',
        'Textarea', 'Dropdown'
    ]
    const iconNames = [
        'ArrowLeftOutlined',
        'ArrowRightOutlined',
        'ArrowUpOutlined',
        'BookOutlined',
        'DatabaseOutlined',
        'DeleteOutlined',
        'FileSearchOutlined',
        'FileTextOutlined',
        'KeyOutlined',
        'LinkOutlined',
        'LoadingOutlined',
        'LockOutlined',
        'PlusOutlined',
        'ReloadOutlined',
        'RobotOutlined',
        'SafetyCertificateOutlined',
        'SearchOutlined',
        'SettingOutlined',
        'StopOutlined',
        'ProfileOutlined', 'ReadOutlined', 'MessageOutlined', 'UserOutlined',
        'MenuFoldOutlined', 'MenuUnfoldOutlined', 'MoreOutlined', 'EditOutlined',
        'CheckCircleOutlined', 'InfoCircleOutlined', 'SendOutlined',
        'DownOutlined', 'FolderOutlined', 'RightOutlined', 'CopyOutlined'
    ]
    const exports = {
        vue: Vue,
        'ant-design-vue': Object.fromEntries(antNames.map((name) => [name, {}])),
        '@ant-design/icons-vue': Object.fromEntries(iconNames.map((name) => [name, {}])),
        './AssistantSettings.vue': { default: {} },
        './AssistantTheme.vue': { default: {} },
        '@/utils/assistant-dlc-session.mjs': await import('../src/renderer/utils/assistant-dlc-session.mjs'),
        '@/utils/assistant-dlc-session': await import('../src/renderer/utils/assistant-dlc-session.mjs'),
        '@/utils/assistant-dlc-i18n.mjs': await import('../src/renderer/utils/assistant-dlc-i18n.mjs'),
        '@/utils/assistant-dlc-i18n': await import('../src/renderer/utils/assistant-dlc-i18n.mjs'),
        '@/api/assistantDlc': { assistantDlcApi: options.api, assistantErrorCode: (error) => error?.code || '' },
        '@/utils/assistant-session.mjs': { createAssistantSession, createAssistantState },
        '@/utils/upload-assistant-session.mjs': {
            createUploadAssistantSession,
            createUploadAssistantState
        },
        '../../../shared/upload-assistant.mjs': uploadContracts,
        '../../../shared/reading-assistant.mjs': readingContracts,
        '../../../shared/knowledge-assistant.mjs': knowledgeContracts,
        '@/utils/knowledge-assistant-session.mjs': { createKnowledgeSession, createKnowledgeState },
        '@/utils/auth': { getToken: () => 'synthetic-session' },
        ...imports
    }
    const namespace = evaluateModuleSource(
        content,
        context,
        exports,
        { VITE_APP_TARGET_URL: 'https://pezmax.example' },
        filename.pathname
    )
    let bindings
    const emitted = []
    const renderer = Vue.createRenderer({
        createComment: () => ({}),
        insert() {},
        remove() {},
        parentNode: () => null,
        nextSibling: () => null
    })
    const app = renderer.createApp({
        setup(_props, ctx) {
            bindings = namespace.default.setup(props, {
                ...ctx,
                emit: (...args) => emitted.push(args)
            })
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
    return { bindings, emitted, flush, dispose: () => app.unmount() }
}

const config = {
    baseUrl: 'https://model.example/v1',
    model: 'tool-model',
    hasApiKey: false,
    remember: false,
    canRemember: true
}

test('knowledge UI imports only on confirmation, preserves question for BYOK setup, and clears evidence on logout', async () => {
    const calls = [],
        user = Vue.reactive({ token: 'session', id: '7' })
    const documentId = 'b'.repeat(32),
        chunkId = 'c'.repeat(32)
    const chunk = {
        documentId,
        chunkId,
        location: 2,
        title: 'Synthetic queue',
        format: 'pdf',
        text: 'A queue uses first in first out ordering.'
    }
    const doc = {
        documentId,
        title: chunk.title,
        format: 'pdf',
        characters: 40,
        chunks: 1,
        dimension: 0,
        created: '2026-10-26'
    }
    const source = {
        kind: 'file',
        id: '7',
        title: chunk.title,
        format: 'pdf',
        subject: 'Software',
        school: 'Synthetic campus',
        year: 2026,
        revision: 'a'.repeat(64)
    }
    const coverage = { available: 1, total: 1, partial: false }
    const retrieval = {
        chunks: [chunk],
        mode: 'keyword',
        scannedChunks: 1,
        vectorChunks: 0,
        fusion: 'bm25'
    }
    const page = await mountAssistant(
        'KnowledgeWorkspace',
        {},
        {
            '@/store/modules/user': { default: () => user },
            '@/api/assistant': {
                assistantCall: async (method, scope, input) => {
                    calls.push({ method, scope, input })
                    if (method === 'getConfig') return { ...config, embedding: { ...config } }
                    if (method === 'save')
                        return { ...config, hasApiKey: true, embedding: { ...config } }
                    const action = input?.knowledge?.action
                    const knowledge =
                        action === 'sync'
                            ? {
                                  documents: [{ ...doc, source }],
                                  coverage,
                                  sync: { indexed: 1, unchanged: 0, failures: [] }
                              }
                            : action === 'open'
                              ? { chunk: { ...chunk, source }, coverage }
                              : action === 'list'
                                ? { documents: [doc] }
                                : action === 'import'
                                  ? { document: { ...doc, inserted: false } }
                                  : action === 'read'
                                    ? { chunk }
                                    : action === 'ask'
                                      ? {
                                            retrieval,
                                            content: 'FIFO',
                                            answers: [
                                                {
                                                    text: 'FIFO',
                                                    citations: [
                                                        {
                                                            documentId,
                                                            chunkId,
                                                            location: 2,
                                                            quote: 'first in first out'
                                                        }
                                                    ]
                                                }
                                            ]
                                        }
                                      : { retrieval }
                    return { knowledge }
                },
                onAssistantProgress: () => () => {}
            }
        }
    )
    const ui = page.bindings
    try {
        assert.deepEqual(
            calls.filter((c) => c.method === 'run').map((c) => c.input.knowledge.action),
            ['sync']
        )
        assert.equal(ui.state.library, 'platform')
        await ui.session.openEvidence(chunk)
        assert.equal(page.emitted.at(-1)[0], 'open-resource')
        assert.equal(page.emitted.at(-1)[1].knowledgeLocation, 2)
        assert.ok(
            page.emitted.at(-1)[1].url.startsWith('https://pezmax.example/datum/knowledge/content?')
        )
        await ui.session.switchLibrary('local')
        ui.importHybrid.value = true
        ui.openImport()
        assert.equal(ui.importHybrid.value, false)
        assert.equal(calls.filter((c) => c.method === 'run').length, 3)
        ui.chooseAndImport()
        await page.flush()
        assert.equal(calls.at(-1).input.knowledge.mode, 'keyword')
        ui.question.value = 'queue'
        ui.submit(false)
        await page.flush()
        assert.equal(ui.state.result.action, 'search')
        ui.submit(true)
        assert.equal(ui.settingsOpen.value, true)
        assert.equal(ui.question.value, 'queue')
        assert.equal(calls.at(-1).input.knowledge.action, 'search')
        await ui.saveSettings({ ...config, apiKey: 'synthetic-key' })
        ui.settingsOpen.value = false
        ui.submit(true)
        await page.flush()
        await ui.session.readEvidence(ui.state.result.answers[0].citations[0])
        assert.equal(ui.sourceParts.value.quote, 'first in first out')
        user.token = ''
        await page.flush()
        assert.equal(ui.question.value, '')
        assert.equal(ui.state.evidence, null)
        assert.equal(ui.state.documents.length, 0)
        assert.equal(ui.importOpen.value, false)
        assert.equal(ui.settingsOpen.value, false)
    } finally {
        page.dispose()
    }
})

test('reading UI requires explicit extraction and send, emits verified page jumps, and clears on file/account/close', async () => {
    const calls = [],
        user = Vue.reactive({ token: 'session', id: '7' })
    const props = Vue.reactive({
        documentId: 'pdf-1',
        source: 'blob:fixture-one',
        title: 'Synthetic PDF'
    })
    const pages = [{ page: 2, text: 'The derivative measures the rate of change.' }]
    const page = await mountAssistant('ReadingAssistant', props, {
        '@/store/modules/user': { default: () => user },
        '@/api/assistant': {
            assistantCall: async (method, scope, input) => {
                calls.push({ method, scope, input })
                if (method === 'getConfig') return { ...config, hasApiKey: true }
                if (method === 'run')
                    return {
                        answers: [
                            {
                                text: 'Rate of change.',
                                citations: [{ page: 2, quote: 'rate of change' }]
                            }
                        ],
                        contextPages: [2],
                        partial: false
                    }
            },
            onAssistantProgress: () => () => {}
        },
        '@/utils/reading-assistant-session.mjs': {
            createReadingAssistantState: (
                await import('../src/renderer/utils/reading-assistant-session.mjs')
            ).createReadingAssistantState,
            createReadingAssistantSession: (options) =>
                createReadingAssistantSession({
                    ...options,
                    loadPdf: async () => ({
                        numPages: 3,
                        pages: async () => pages,
                        destroy: async () => {}
                    })
                })
        }
    })
    const ui = page.bindings
    try {
        ui.open.value = true
        await page.flush()
        assert.equal(
            calls.some((call) => call.method === 'run'),
            false
        )
        ui.draft.value = 'What does the derivative measure?'
        await ui.submit()
        assert.equal(
            calls.some((call) => call.method === 'run'),
            false
        )
        ui.session.setRange(2, 2)
        await ui.session.extract()
        await ui.submit()
        ui.jump(9)
        assert.equal(
            page.emitted.some((event) => event[0] === 'jump-page'),
            false
        )
        ui.jump(2)
        const jump = page.emitted.find((event) => event[0] === 'jump-page')
        assert.deepEqual(JSON.parse(JSON.stringify(jump[1])), {
            documentId: 'pdf-1',
            source: 'blob:fixture-one',
            page: 2
        })
        props.source = 'blob:fixture-two'
        await page.flush()
        assert.equal(ui.open.value, false)
        assert.equal(ui.state.result, null)
        assert.equal(ui.state.pages.length, 0)
        assert.equal(ui.draft.value, '')
        ui.open.value = true
        await ui.session.extract()
        ui.close()
        assert.equal(ui.state.pages.length, 0)
        ui.open.value = true
        ui.draft.value = 'private question'
        user.token = ''
        await page.flush()
        assert.equal(ui.open.value, false)
        assert.equal(ui.draft.value, '')
        assert.equal(ui.signedIn.value, false)
    } finally {
        page.dispose()
    }
})

test('EPUB UI sends fixed overview tasks only after extraction and emits current verified chapter indexes', async () => {
    const calls = [],
        user = Vue.reactive({ token: 'session', id: '7' })
    let extractions = 0
    const props = Vue.reactive({
        documentId: 'local-epub',
        source: '',
        format: 'epub',
        title: 'Synthetic EPUB',
        epubLoader: async () => ({
            units: [
                { chapter: 1, label: 'Synthetic first section' },
                { chapter: 2, label: 'Private label not sent' }
            ],
            chapters: async (numbers) => {
                extractions++
                return numbers.map((chapter) => ({
                    chapter,
                    text: 'The derivative measures the rate of change.'
                }))
            },
            destroy: async () => {}
        })
    })
    const page = await mountAssistant('ReadingAssistant', props, {
        '@/store/modules/user': { default: () => user },
        '@/api/assistant': {
            assistantCall: async (method, scope, input) => {
                calls.push({ method, scope, input })
                if (method === 'getConfig') return { ...config, hasApiKey: true }
                if (method === 'run')
                    return {
                        answers: [
                            {
                                text: 'A synthetic result.',
                                citations: [{ chapter: 2, quote: 'rate of change' }]
                            }
                        ],
                        contextChapters: [2]
                    }
            },
            onAssistantProgress: () => () => {}
        },
        '@/utils/reading-assistant-session.mjs':
            await import('../src/renderer/utils/reading-assistant-session.mjs')
    })
    const ui = page.bindings
    try {
        ui.open.value = true
        await page.flush()
        ui.session.setMode('summary')
        await ui.submit()
        assert.equal(
            calls.some((call) => call.method === 'run'),
            false
        )
        await ui.session.loadChapters()
        assert.equal(extractions, 0)
        ui.session.setChapters([2])
        await ui.session.extract()
        for (const mode of ['summary', 'outline']) {
            ui.session.setMode(mode)
            await ui.submit()
            const payload = calls.filter((call) => call.method === 'run').at(-1).input.reading
            assert.equal(payload.mode, mode)
            assert.equal(payload.question, readingContracts.readingModes[mode].prompt)
            assert.equal(payload.format, 'epub')
            assert.equal(JSON.stringify(payload).includes('Private label'), false)
            const previousJumps = page.emitted.filter((event) => event[0] === 'jump-chapter').length
            ui.jump(1)
            assert.equal(
                page.emitted.filter((event) => event[0] === 'jump-chapter').length,
                previousJumps
            )
            ui.jump(2)
            assert.deepEqual(
                JSON.parse(
                    JSON.stringify(
                        page.emitted.filter((event) => event[0] === 'jump-chapter').at(-1)[1]
                    )
                ),
                { documentId: 'local-epub', source: '', chapter: 2 }
            )
        }
        ui.session.setChapters([1])
        assert.equal(ui.state.result, null)
        assert.equal(ui.state.chapters.length, 0)
        user.token = ''
        await page.flush()
        assert.equal(ui.open.value, false)
    } finally {
        page.dispose()
    }
})

test('upload UI reuses settings and clears suggestions on file changes, upload and logout', async () => {
    const calls = [],
        user = Vue.reactive({ token: 'session', id: '7' })
    const props = Vue.reactive({
        kind: 'exam',
        file: { name: '2026高等数学期末.pdf' },
        form: { fileSubject: '' },
        locked: false
    })
    const page = await mountAssistant('UploadAssistant', props, {
        '@/store/modules/user': { default: () => user },
        '@/api/assistant': {
            assistantCall: async (method, scope, input) => {
                calls.push({ method, scope, input })
                if (method === 'getConfig') return { ...config, hasApiKey: true }
                if (method === 'run')
                    return {
                        suggestions: [
                            { field: 'fileSubject', value: '高等数学', evidence: '高等数学' }
                        ]
                    }
            },
            onAssistantProgress: () => () => {}
        }
    })
    const ui = page.bindings
    try {
        await ui.generate()
        assert.equal(props.form.fileSubject, '')
        ui.state.suggestions[0].selected = true
        ui.session.apply(props.form)
        assert.equal(props.form.fileSubject, '高等数学')
        // A different local file with the same name must invalidate the result.
        props.file = { name: props.file.name }
        await page.flush()
        assert.equal(ui.state.suggestions.length, 0)
        props.file = { name: '图书.pdf', isFolder: true, files: Array(21).fill({ name: 'a.pdf' }) }
        await page.flush()
        assert.match(ui.inputError.value, /20/)
        const previousCalls = calls.length
        await ui.generate()
        assert.equal(calls.length, previousCalls)
        props.file = { name: '2026高等数学期末.pdf' }
        await ui.generate()
        props.locked = true
        await page.flush()
        assert.equal(ui.state.suggestions.length, 0)
        user.token = ''
        await page.flush()
        assert.equal(ui.signedIn.value, false)
        assert.equal(ui.state.config.hasApiKey, false)
        assert.ok(calls.some((item) => item.method === 'release'))
    } finally {
        page.dispose()
    }
})

test('welcome prompts keep the question while opening settings, and IME Enter never sends', async () => {
    const calls = []
    const user = Vue.reactive({ token: 'session', id: '7' })
    const page = await mountAssistant(
        'AssistantWorkspace',
        { active: true },
        {
            '@/store/modules/user': { default: () => user },
            '@/api/assistant': {
                assistantCall: async (method, _scope, input) => {
                    calls.push(method)
                    if (method === 'getConfig') return { ...config }
                    if (method === 'save') return { ...config, hasApiKey: true }
                    if (method === 'run')
                        return { content: input.question, messages: [], resources: [], reports: [] }
                },
                onAssistantProgress: () => () => {}
            }
        }
    )
    const { bindings: ui } = page
    try {
        ui.chooseSuggestion('高等数学试卷')
        assert.equal(ui.draft.value, '高等数学试卷')
        assert.equal(ui.settingsOpen.value, true)
        await ui.submit()
        assert.equal(ui.draft.value, '高等数学试卷')
        assert.equal(calls.includes('run'), false)
        await ui.session.saveSettings({ ...config, apiKey: 'local-fixture' })
        ui.settingsOpen.value = false
        let prevented = false
        ui.handleComposerKey({
            key: 'Enter',
            isComposing: true,
            preventDefault() {
                prevented = true
            }
        })
        await page.flush()
        assert.equal(prevented, false)
        assert.equal(calls.includes('run'), false)
        ui.handleComposerKey({
            key: 'Enter',
            shiftKey: false,
            isComposing: false,
            keyCode: 13,
            preventDefault() {
                prevented = true
            }
        })
        await page.flush()
        assert.equal(prevented, true)
        assert.equal(ui.state.turns[0].content, '高等数学试卷')
        assert.equal(ui.draft.value, '')
        ui.draft.value = '旧账号未发送的内容'
        ui.settingsOpen.value = true
        user.token = ''
        await page.flush()
        assert.equal(ui.draft.value, '')
        assert.equal(ui.settingsOpen.value, false)
        assert.equal(ui.state.turns.length, 0)
    } finally {
        page.dispose()
    }
})

async function loadAssistantDlcApi({ env = {}, response = () => ({ data: {} }) } = {}) {
    const context = vm.createContext({ console, URL })
    const calls = []
    const request = async (config) => {
        calls.push(config)
        return response(config)
    }
    const source = await readFile(
        new URL('../src/renderer/api/assistantDlc.js', import.meta.url),
        'utf8'
    )
    const namespace = evaluateModuleSource(
        source,
        context,
        { '@/utils/request': { default: request } },
        env,
        'assistantDlc.js'
    )
    return {
        api: namespace.assistantDlcApi,
        errorCode: namespace.assistantErrorCode,
        calls
    }
}

test('assistantDlc API keeps the default /datum/assistant contract, plural turns, 202 payload and error codes', async () => {
    const payload = { requestId: 'req-1', baseVersion: 2, text: 'fixture question' }
    const accepted = {
        status: 202,
        data: { requestId: 'req-1', generation: 3, version: 2, state: 'accepted', replayed: false }
    }
    const { api, errorCode, calls } = await loadAssistantDlcApi({
        env: {},
        response: () => accepted
    })
    const model = {
        baseUrl: 'https://model.example.invalid/v1',
        model: 'fixture-model',
        apiKey: 'only-for-backend'
    }
    assert.deepEqual(await api.turn('conv/1', payload), accepted.data)
    assert.deepEqual(JSON.parse(JSON.stringify(calls.at(-1))), {
        method: 'post',
        url: '/datum/assistant/conversations/conv%2F1/turns',
        data: payload,
        skipErrorMsg: true
    })
    const expected = [
        ['capabilities', ['get', '/datum/assistant/capabilities']],
        ['getProfile', ['get', '/datum/assistant/profile']],
        ['saveProfile', ['put', '/datum/assistant/profile', { major: 'fixture' }]],
        ['getModel', ['get', '/datum/assistant/model']],
        ['saveModel', ['put', '/datum/assistant/model', model]],
        ['list', ['get', '/datum/assistant/conversations']],
        ['create', ['post', '/datum/assistant/conversations', { title: 'fixture' }]],
        ['get', ['get', '/datum/assistant/conversations/conv%2F1']],
        ['update', ['patch', '/datum/assistant/conversations/conv%2F1', { title: 'next' }]],
        ['archive', ['post', '/datum/assistant/conversations/conv%2F1/archive', {}]],
        ['manageSubjects', ['post', '/datum/assistant/subjects/manage', { action: 'list' }]],
        [
            'events',
            ['get', '/datum/assistant/conversations/conv%2F1/events?after=0&limit=100']
        ],
        ['stop', ['post', '/datum/assistant/conversations/conv%2F1/stop', { requestId: 'req-1' }]]
    ]
    // Invoke each helper with its fixed fixture input and verify no path drift.
    const inputs = {
        capabilities: [],
        getProfile: [],
        saveProfile: [{ major: 'fixture' }],
        getModel: [],
        saveModel: [model],
        list: [],
        create: [{ title: 'fixture' }],
        get: ['conv/1'],
        update: ['conv/1', { title: 'next' }],
        archive: ['conv/1'],
        manageSubjects: [{ action: 'list' }],
        events: ['conv/1', 0],
        stop: ['conv/1', { requestId: 'req-1' }]
    }
    for (const [method, args] of expected) {
        const call = await api[method](...inputs[method])
        assert.deepEqual(call, accepted.data)
        assert.equal(calls.at(-1).method, args[0])
        assert.equal(calls.at(-1).url, args[1])
        if (args[2] !== undefined) {
            assert.deepEqual(JSON.parse(JSON.stringify(calls.at(-1).data)), args[2])
        }
    }
    assert.equal(errorCode({ response: { data: { error: 'ASSISTANT_BUSY' } } }), 'ASSISTANT_BUSY')
    assert.equal(errorCode({ code: 'ASSISTANT_STALE' }), 'ASSISTANT_STALE')
    assert.equal(errorCode(null), '')
    const source = await readFile(
        new URL('../src/renderer/api/assistantDlc.js', import.meta.url),
        'utf8'
    )
    assert.equal(/localStorage|sessionStorage/.test(source), false)
})

test('VITE_ASSISTANT_API_URL accepts bounded HTTPS and site paths but rejects arbitrary or HTTP targets', async () => {
    const https = await loadAssistantDlcApi({
        env: { VITE_ASSISTANT_API_URL: 'https://assistant.example.invalid/gateway/assistant/' }
    })
    await https.api.events('conv/1', -5)
    assert.equal(
        https.calls.at(-1).url,
        'https://assistant.example.invalid/gateway/assistant/conversations/conv%2F1/events?after=0&limit=100'
    )
    await https.api.saveModel({
        baseUrl: 'https://model.example.invalid/v1',
        model: 'model-text-cannot-change-target',
        apiKey: 'only-backend'
    })
    assert.equal(
        https.calls.at(-1).url,
        'https://assistant.example.invalid/gateway/assistant/model'
    )

    const sitePath = await loadAssistantDlcApi({
        env: { VITE_ASSISTANT_API_URL: '/gateway/assistant/' }
    })
    await sitePath.api.capabilities()
    assert.equal(sitePath.calls.at(-1).url, '/gateway/assistant/capabilities')

    const defaultWhenBlank = await loadAssistantDlcApi({
        env: { VITE_ASSISTANT_API_URL: '   ' }
    })
    await defaultWhenBlank.api.capabilities()
    assert.equal(defaultWhenBlank.calls.at(-1).url, '/datum/assistant/capabilities')

    const rejected = [
        { VITE_ASSISTANT_API_URL: 'http://assistant.example.invalid' },
        { VITE_ASSISTANT_API_URL: 'http://127.0.0.1:9034' },
        { DEV: true, VITE_ASSISTANT_API_URL: 'http://assistant.example.invalid' },
        { VITE_ASSISTANT_API_URL: '//evil.example/path' },
        { VITE_ASSISTANT_API_URL: 'assistant.example.invalid/path' },
        { VITE_ASSISTANT_API_URL: '/../assistant' },
        { VITE_ASSISTANT_API_URL: '/\\evil.example' },
        { VITE_ASSISTANT_API_URL: 'javascript:alert(1)' },
        { VITE_ASSISTANT_API_URL: 'file:///tmp/assistant' },
        { VITE_ASSISTANT_API_URL: 'https://user:pass@assistant.example.invalid' },
        { VITE_ASSISTANT_API_URL: 'https://assistant.example.invalid/?x=1' },
        { VITE_ASSISTANT_API_URL: 'https://assistant.example.invalid/#fragment' },
        { VITE_ASSISTANT_API_URL: 'https://assistant.example.invalid\\@evil.example' },
        { VITE_ASSISTANT_API_URL: `https://assistant.example.invalid/${'a'.repeat(2049)}` }
    ]
    for (const env of rejected) {
        await assert.rejects(
            loadAssistantDlcApi({ env }),
            /VITE_ASSISTANT_API_URL/,
            `must reject ${JSON.stringify(env)}`
        )
    }
})

test('VITE_ASSISTANT_API_URL loopback HTTP is accepted only in explicit dev mode', async () => {
    for (const target of ['http://127.0.0.1:9034/', 'http://localhost:9034', 'http://[::1]:9034']) {
        const dev = await loadAssistantDlcApi({
            env: { DEV: true, VITE_ASSISTANT_API_URL: target }
        })
        await dev.api.capabilities()
        assert.equal(dev.calls.at(-1).url, `${target.replace(/\/$/, '')}/capabilities`)
    }
    for (const target of [
        'http://localhost.evil.example:9034',
        'http://127.0.0.1.evil.example:9034',
        'http://10.0.0.1:9034'
    ]) {
        await assert.rejects(
            loadAssistantDlcApi({ env: { DEV: true, VITE_ASSISTANT_API_URL: target } }),
            /VITE_ASSISTANT_API_URL/,
            `dev loopback exception must reject ${target}`
        )
    }
})

test('settings submit credentials only to the local save boundary and clear the field after saving or closing', async () => {
    const localConfig = Vue.reactive({ ...config })
    const saved = []
    const props = Vue.reactive({
        open: true,
        config: localConfig,
        busy: false,
        saveSettings: async (input) => {
            saved.push({ ...input })
            localConfig.hasApiKey = true
            return '已保存'
        },
        clearKey: async () => {
            localConfig.hasApiKey = false
        }
    })
    const page = await mountAssistant('AssistantSettings', props)
    try {
        page.bindings.form.apiKey = 'fixture-secret'
        await page.bindings.save(false)
        assert.equal(saved[0].apiKey, 'fixture-secret')
        assert.equal(page.bindings.form.apiKey, '')
        assert.equal(
            page.emitted.some(([name, value]) => name === 'update:open' && value === false),
            true
        )
        page.bindings.form.apiKey = 'unsaved-fixture'
        props.open = false
        await page.flush()
        assert.equal(page.bindings.form.apiKey, '')
        props.open = true
        await page.flush()
        await page.bindings.clear()
        assert.equal(localConfig.hasApiKey, false)
        assert.equal(page.bindings.form.remember, false)
    } finally {
        page.dispose()
    }
})
