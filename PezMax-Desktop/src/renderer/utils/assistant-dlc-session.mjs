// Plain JS keeps the owner/epoch and cursor logic independently testable.
// Reactive adapters can expose this same object through a Vue shallowRef.
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const unique = (values) => [...new Set(values)]

export function createDlcSession({ request, pollMs = 1000, idGenerator, wrapState = (value) => value } = {}) {
    if (typeof request !== 'object' || !request) throw new TypeError('request API is required')
    if (typeof wrapState !== 'function') throw new TypeError('wrapState must be a function')
    let epoch = 0
    let disposed = false
    let initializing = null
    let timer = null
    let reading = false
    let pending = false
    let activeRequestId = ''
    const makeId = idGenerator || (() => globalThis.crypto.randomUUID())
    const state = wrapState({
        profile: { major: '', grade: '', subjects: [], goal: '', preferences: {} },
        model: { model: '', baseUrl: '', hasApiKey: false, remember: false },
        capabilities: { enabled: false },
        conversations: [],
        selected: null,
        events: [],
        nextAfter: 0,
        workspace: 'global',
        busy: false,
        stopping: false,
        loading: false,
        error: '',
        errorCode: '',
        modelOpen: false,
        profileOpen: false,
        ready: false
    })
    const fail = (error) => {
        state.errorCode =
            error?.response?.error ||
            error?.response?.data?.error ||
            error?.code ||
            'ASSISTANT_UNKNOWN'
        state.error = state.errorCode
        throw error
    }
    function stopPolling() {
        if (timer !== null) clearTimeout(timer)
        timer = null
    }
    function schedule() {
        if (disposed || timer !== null || state.selected?.state !== 'running') return
        const snapshot = epoch
        const id = state.selected.id
        timer = setTimeout(async () => {
            timer = null
            if (snapshot !== epoch || disposed || state.selected?.id !== id) return
            try {
                await readEvents(snapshot)
            } catch (error) {
                if (snapshot !== epoch || state.selected?.id !== id) return
                const code =
                    error?.response?.error ||
                    error?.response?.data?.error ||
                    error?.code ||
                    'ASSISTANT_UNKNOWN'
                state.error = code
                state.errorCode = code
                // 结构性游标错误只会无限重放历史，必须停下，不能伪装成网络重试。
                if (code !== 'ASSISTANT_STALE') schedule()
            }
        }, pollMs)
    }
    function applyPage(page) {
        const events = [...(page.events || [])].sort((a, b) => a.seq - b.seq)
        const unseen = events.filter((event) => event.seq > state.nextAfter)
        const merged = new Map(state.events.map((event) => [event.seq, event]))
        for (const event of unseen) merged.set(event.seq, event)
        if (page.nextAfter < state.nextAfter)
            throw Object.assign(new Error('cursor went backwards'), { code: 'ASSISTANT_STALE' })
        // 空页或已有事件的重放可以保留游标，真正的新事件必须使游标前进。
        if (unseen.length && page.nextAfter <= state.nextAfter)
            throw Object.assign(new Error('cursor did not advance'), { code: 'ASSISTANT_STALE' })
        state.events = [...merged.values()].sort((a, b) => a.seq - b.seq)
        state.nextAfter = Math.max(state.nextAfter, Number(page.nextAfter || 0))
        const lastTerminal = [...state.events]
            .reverse()
            .find((event) => event.kind === 'turn' && event.payload?.state !== 'accepted')
        // 去重游标的前一轮终态，不能抢先关闭另一客户端或本页刚接受的新请求。
        const closesCurrentRequest =
            lastTerminal &&
            state.selected &&
            lastTerminal.payload?.generation === state.selected.generation &&
            (!activeRequestId || lastTerminal.payload?.requestId === activeRequestId)
        if (closesCurrentRequest) {
            state.selected.state = 'idle'
            state.selected.activeRequestId = ''
            state.busy = false
            state.stopping = false
            activeRequestId = ''
        }
        const progress = state.events.filter((event) => event.kind === 'progress').at(-1)
        if (progress?.payload?.state === 'failed' && state.selected?.state === 'running') {
            // Only a terminal turn closes the lease. A failed catalog search may
            // legitimately be followed by an explanatory final answer.
            state.errorCode = 'CATALOG_PARTIAL'
        }
    }
    async function readEvents(snapshot = epoch) {
        if (disposed || snapshot !== epoch || !state.selected?.id) return
        if (reading) {
            pending = true
            return
        }
        reading = true
        const id = state.selected.id
        try {
            do {
                pending = false
                const before = state.nextAfter
                const page = await request.events(id, before)
                if (snapshot !== epoch || disposed || id !== state.selected?.id) return
                applyPage(page)
                if ((page.events || []).length < 100) break
            } while (true)
            while (pending && snapshot === epoch && state.selected?.id === id) {
                pending = false
                const page = await request.events(id, state.nextAfter)
                if (snapshot !== epoch || disposed || id !== state.selected?.id) return
                applyPage(page)
                if ((page.events || []).length < 100) break
            }
        } finally {
            reading = false
        }
    }
    async function refreshConversations(snapshot = epoch) {
        const result = await request.list()
        if (snapshot !== epoch || disposed) return
        state.conversations = result.rows || []
        if (state.selected) {
            const latest = state.conversations.find((item) => item.id === state.selected.id)
            if (latest)
                state.selected = {
                    ...latest,
                    version: Math.max(latest.version, state.selected.version)
                }
        }
    }
    async function select(conversation) {
        if (!state.ready) await initialize({ selectFirst: false })
        const local = ++epoch
        stopPolling()
        state.events = []
        state.nextAfter = 0
        state.selected = { ...conversation }
        state.workspace = conversation.workspace || 'global'
        state.error = ''
        state.errorCode = ''
        activeRequestId = conversation.activeRequestId || ''
        try {
            const latest = await request.get(conversation.id)
            if (local !== epoch || disposed) return
            state.selected = { ...latest }
            await readEvents(local)
            schedule()
        } catch (error) {
            if (local === epoch && !disposed) fail(error)
        }
    }
    async function initialize({ selectFirst = true } = {}) {
        if (state.ready) return null
        if (initializing) return initializing
        stopPolling()
        disposed = false
        const local = ++epoch
        state.loading = true
        initializing = (async () => {
            try {
                const [capabilities, profile, model, conversations] = await Promise.all([
                    request.capabilities(),
                    request.getProfile(),
                    request.getModel(),
                    request.list()
                ])
                if (disposed || local !== epoch) return
                Object.assign(state, {
                    capabilities,
                    profile,
                    model,
                    conversations: conversations.rows || []
                })
                state.workspace = state.profile.subjects[0] || 'global'
                state.modelOpen = !model.model || !model.hasApiKey
                state.profileOpen =
                    !state.modelOpen &&
                    (!profile.major || !profile.grade || !profile.subjects.length)
                state.ready = true
                return selectFirst && state.conversations[0] ? select(state.conversations[0]) : null
            } catch (error) {
                if (!disposed && local === epoch) fail(error)
            } finally {
                initializing = null
                if (!disposed && local === epoch) state.loading = false
            }
        })()
        return initializing
    }
    async function newConversation(workspace = state.workspace) {
        const local = epoch
        const created = await request.create({ title: '', workspace })
        if (local !== epoch || disposed) return
        await refreshConversations(local)
        await select(created)
    }
    async function send(text) {
        const question = String(text || '').trim()
        if (!question) return
        if (disposed || state.busy || state.selected?.state === 'running')
            throw Object.assign(new Error('busy'), { code: 'ASSISTANT_BUSY' })
        if (!state.capabilities.enabled)
            throw Object.assign(new Error('runtime unavailable'), { code: 'ASSISTANT_UNAVAILABLE' })
        if (!state.model.model || !state.model.hasApiKey)
            throw Object.assign(new Error('model required'), { code: 'ASSISTANT_MODEL_REQUIRED' })
        if (!state.selected) await newConversation()
        const local = epoch
        const id = state.selected.id
        const requestId = makeId()
        const baseVersion = state.selected.version
        try {
            const accepted = await request.turn(id, { requestId, baseVersion, text: question })
            if (local !== epoch || disposed || id !== state.selected?.id) return
            state.busy = true
            activeRequestId = requestId
            state.error = ''
            state.errorCode = ''
            activeRequestId = accepted.requestId
            state.selected = {
                ...state.selected,
                state: 'running',
                generation: accepted.generation,
                version: accepted.version,
                activeRequestId
            }
            applyPage({
                events: accepted.events || [],
                nextAfter: Math.max(state.nextAfter, ...accepted.events.map((event) => event.seq))
            })
            await readEvents(local)
            schedule()
        } catch (error) {
            if (local !== epoch || disposed) return
            state.busy = false
            fail(error)
        }
    }
    async function stop() {
        if (disposed || state.stopping || state.selected?.state !== 'running') return
        const local = epoch
        const id = state.selected.id
        const requestId = activeRequestId || state.selected.activeRequestId
        if (!requestId)
            throw Object.assign(new Error('request id unavailable'), { code: 'ASSISTANT_UNKNOWN' })
        state.stopping = true
        try {
            const event = await request.stop(id, {
                requestId,
                generation: state.selected.generation
            })
            if (local !== epoch || disposed) return
            applyPage({ events: [event], nextAfter: event.seq })
            await readEvents(local)
        } catch (error) {
            if (local === epoch && !disposed) {
                state.stopping = false
                fail(error)
            }
        }
    }
    async function saveProfile(profile) {
        state.profile = await request.saveProfile({
            ...profile,
            preferences: profile.preferences || {}
        })
        state.profileOpen = false
        if (!state.workspace || state.workspace === 'global')
            state.workspace = state.profile.subjects[0] || 'global'
    }
    async function saveModel(model) {
        state.model = await request.saveModel(model)
        state.modelOpen = false
    }
    async function update(conversation, workspace, title) {
        const changed = await request.update(conversation.id, {
            title: title ?? conversation.title,
            workspace
        })
        if (state.selected?.id === changed.id) state.selected = { ...state.selected, ...changed }
        await refreshConversations()
    }
    async function archive(conversation) {
        await request.archive(conversation.id)
        if (state.selected?.id === conversation.id) {
            stopPolling()
            epoch++
            state.selected = null
            state.busy = false
            state.stopping = false
            state.events = []
            state.nextAfter = 0
        }
        await refreshConversations()
    }
    function dispose() {
        ++epoch
        disposed = true
        activeRequestId = ''
        stopPolling()
        Object.assign(state, {
            profile: { major: '', grade: '', subjects: [], goal: '', preferences: {}, revision: 0 },
            model: { model: '', baseUrl: '', hasApiKey: false, remember: false },
            capabilities: { enabled: false },
            conversations: [],
            selected: null,
            events: [],
            nextAfter: 0,
            workspace: 'global',
            busy: false,
            stopping: false,
            loading: false,
            error: '',
            errorCode: '',
            modelOpen: false,
            profileOpen: false,
            ready: false
        })
    }
    return {
        state,
        initialize,
        select,
        newConversation,
        send,
        stop,
        readEvents,
        refreshConversations,
        saveProfile,
        saveModel,
        update,
        archive,
        dispose,
        poll: schedule
    }
}

export function groupConversations(rows, profile) {
    const order = unique([
        'global',
        ...(profile?.subjects || []),
        ...rows.map((item) => item.workspace || 'global')
    ])
    return order
        .map((workspace) => ({
            workspace,
            rows: rows.filter((item) => (item.workspace || 'global') === workspace)
        }))
        .filter((group) => group.rows.length)
}
export function workspaceSuggestions(profile) {
    return unique((profile?.subjects || []).filter(Boolean)).slice(0, 3)
}
