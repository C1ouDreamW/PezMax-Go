// Plain JS keeps the owner/epoch and cursor logic independently testable.
// Reactive adapters can expose this same object through a Vue shallowRef.
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const unique = (values) => [...new Set(values)]
export const DEFAULT_WORKSPACE = 'global'
export const MAX_SUBJECTS = 12
export const MAX_SUBJECT_RUNES = 64

function subjectError(code) {
    return Object.assign(new Error(code), { code })
}

export function normalizeSubjectName(raw) {
    const name = String(raw ?? '').trim()
    if (!name) throw subjectError('ASSISTANT_SUBJECT_REQUIRED')
    if (
        [...name].length > MAX_SUBJECT_RUNES ||
        /[\u0000-\u001f\u007f-\u009f]/.test(name) ||
        (typeof name.isWellFormed === 'function' && !name.isWellFormed())
    ) {
        throw subjectError('ASSISTANT_SUBJECT_INVALID')
    }
    const reserved = ['global', '默认工作区', 'default workspace']
    if (reserved.includes(name.toLowerCase())) throw subjectError('ASSISTANT_SUBJECT_RESERVED')
    return name
}

function profileInput(profile, subjects) {
    return {
        major: profile?.major || '',
        grade: profile?.grade || '',
        subjects: subjects || [...(profile?.subjects || [])],
        goal: profile?.goal || '',
        preferences: { ...(profile?.preferences || {}) }
    }
}

function storedProfile(value) {
    return {
        ...value,
        subjects: Array.isArray(value?.subjects) ? value.subjects : [],
        preferences: value?.preferences && typeof value.preferences === 'object' ? value.preferences : {}
    }
}

export function createDlcSession({ request, pollMs = 1000, idGenerator, wrapState = (value) => value } = {}) {
    if (typeof request !== 'object' || !request) throw new TypeError('request API is required')
    if (typeof wrapState !== 'function') throw new TypeError('wrapState must be a function')
    let epoch = 0
    let disposed = false
    let accountEpoch = 0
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
        return closesCurrentRequest
    }
    // A user-explicit subject-management skill can change profile subjects or
    // move conversations. Refresh after the turn settles so the sidebar shows
    // the authoritative state without a reload.
    async function refreshAfterTurn(snapshot = epoch) {
        const life = accountEpoch
        try {
            const [profile, conversations] = await Promise.all([
                request.getProfile(),
                request.list()
            ])
            if (disposed || snapshot !== epoch || life !== accountEpoch) return
            state.profile = storedProfile(profile)
            state.conversations = conversations.rows || []
            if (state.selected) {
                const latest = state.conversations.find((item) => item.id === state.selected.id)
                if (latest) {
                    state.selected = {
                        ...latest,
                        version: Math.max(latest.version, state.selected.version)
                    }
                    state.workspace = latest.workspace || DEFAULT_WORKSPACE
                }
            }
        } catch {
            // Keep the already-projected public state; the next successful
            // poll or user refresh can reconcile it.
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
                const closedCurrent = applyPage(page)
                if (closedCurrent) await refreshAfterTurn(snapshot)
                if ((page.events || []).length < 100) break
            } while (true)
            while (pending && snapshot === epoch && state.selected?.id === id) {
                pending = false
                const page = await request.events(id, state.nextAfter)
                if (snapshot !== epoch || disposed || id !== state.selected?.id) return
                const closedCurrent = applyPage(page)
                if (closedCurrent) await refreshAfterTurn(snapshot)
                if ((page.events || []).length < 100) break
            }
        } finally {
            reading = false
        }
    }
    async function refreshConversations(snapshot = epoch) {
        const life = accountEpoch
        const result = await request.list()
        if (disposed || life !== accountEpoch || snapshot !== epoch) return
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
        state.workspace = conversation.workspace || DEFAULT_WORKSPACE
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
                    profile: storedProfile(profile),
                    model,
                    conversations: conversations.rows || [],
                    workspace: DEFAULT_WORKSPACE
                })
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
        const life = accountEpoch
        const local = epoch
        const subjects = [...(profile.subjects || [])]
        const saved = await request.saveProfile(profileInput(profile, subjects))
        if (disposed || life !== accountEpoch || local !== epoch) return state.profile
        state.profile = storedProfile(saved)
        state.profileOpen = false
        const known = new Set([
            DEFAULT_WORKSPACE,
            ...state.profile.subjects,
            ...state.conversations.map((item) => item.workspace || DEFAULT_WORKSPACE)
        ])
        if (!state.workspace || !known.has(state.workspace)) state.workspace = DEFAULT_WORKSPACE
    }
    async function saveModel(model) {
        const life = accountEpoch
        const local = epoch
        const saved = await request.saveModel(model)
        if (disposed || life !== accountEpoch || local !== epoch) return state.model
        state.model = saved
        state.modelOpen = false
    }
    async function update(conversation, workspace, title) {
        const life = accountEpoch
        const local = epoch
        const changed = await request.update(conversation.id, {
            title: title ?? conversation.title,
            workspace
        })
        if (disposed || life !== accountEpoch || local !== epoch) return
        if (state.selected?.id === changed.id) state.selected = { ...state.selected, ...changed }
        await refreshConversations(local)
    }
    async function archive(conversation) {
        const life = accountEpoch
        const local = epoch
        await request.archive(conversation.id)
        if (disposed || life !== accountEpoch || local !== epoch) return
        if (state.selected?.id === conversation.id) {
            stopPolling()
            epoch++
            state.selected = null
            state.busy = false
            state.stopping = false
            state.events = []
            state.nextAfter = 0
        }
        await refreshConversations(local)
    }
    // Selecting a subject folder opens a fresh workspace context without
    // creating a server conversation until the user sends the first message.
    function chooseWorkspace(workspace = DEFAULT_WORKSPACE) {
        if (disposed) return
        const target = typeof workspace === 'string' && workspace.trim() ? workspace.trim() : DEFAULT_WORKSPACE
        epoch++
        stopPolling()
        activeRequestId = ''
        state.workspace = target
        state.selected = null
        state.events = []
        state.nextAfter = 0
        state.busy = false
        state.stopping = false
        state.error = ''
        state.errorCode = ''
    }
    function applyConversationUpdate(conversationID, updated) {
        const index = state.conversations.findIndex((item) => item.id === conversationID)
        if (index !== -1)
            state.conversations[index] = { ...state.conversations[index], ...updated }
        if (state.selected?.id === conversationID)
            state.selected = { ...state.selected, ...updated }
    }
    const STALE = Symbol('stale manage result')
    function manageFailure(error) {
        const raw =
            error?.response?.error ||
            error?.response?.data?.error ||
            error?.code
        const code =
            typeof raw === 'string' && raw.startsWith('ASSISTANT_')
                ? raw
                : 'ASSISTANT_UNKNOWN'
        // Keep only the controlled identifier; never copy upstream response body
        // or gateway text into a user-visible error.
        return subjectError(code)
    }
    function readManageResult(result) {
        if (!result || typeof result !== 'object' || Array.isArray(result))
            throw subjectError('ASSISTANT_UNKNOWN')
        if (
            !result.profile ||
            typeof result.profile !== 'object' ||
            Array.isArray(result.profile) ||
            !Array.isArray(result.profile.subjects)
        )
            throw subjectError('ASSISTANT_UNKNOWN')
        if (!Array.isArray(result.conversations))
            throw subjectError('ASSISTANT_UNKNOWN')
        if (result.conversations.some((item) => !item || typeof item !== 'object' || typeof item.id !== 'string'))
            throw subjectError('ASSISTANT_UNKNOWN')
        if (
            result.movedConversations !== undefined &&
            (!Number.isInteger(result.movedConversations) || result.movedConversations < 0)
        )
            throw subjectError('ASSISTANT_UNKNOWN')
        return {
            profile: storedProfile(result.profile),
            conversations: result.conversations.map((item) => ({ ...item })),
            workspace: typeof result.workspace === 'string' ? result.workspace.trim() : '',
            changed: typeof result.changed === 'string' ? result.changed : '',
            movedConversations: Number.isInteger(result.movedConversations) ? result.movedConversations : 0
        }
    }
    // Subject changes are one server action. Validate the whole response before
    // touching state so a malformed payload can never mix a new profile with
    // old conversations (or vice versa).
    function applyManageResult(result, context) {
        const next = readManageResult(result)
        const previousSelected = state.selected
        const previousWorkspace = state.workspace
        const matchedSelected = previousSelected
            ? next.conversations.find((item) => item.id === previousSelected.id)
            : undefined
        if (context.action === 'create') {
            stopPolling()
            epoch++
            activeRequestId = ''
            Object.assign(state, {
                profile: next.profile,
                conversations: next.conversations,
                selected: null,
                events: [],
                nextAfter: 0,
                workspace: next.workspace || context.name,
                busy: false,
                stopping: false,
                error: '',
                errorCode: ''
            })
            return
        }
        const patch = {
            profile: next.profile,
            conversations: next.conversations
        }
        if (previousSelected && matchedSelected) {
            const latest = {
                ...matchedSelected,
                version: Math.max(Number(matchedSelected.version) || 0, Number(previousSelected.version) || 0)
            }
            patch.selected = latest
            patch.workspace = latest.workspace || DEFAULT_WORKSPACE
        } else if (!previousSelected) {
            if (context.action === 'rename' && previousWorkspace === context.name)
                patch.workspace = next.workspace || context.newName
            else if (context.action === 'delete' && previousWorkspace === context.name)
                patch.workspace = next.workspace || DEFAULT_WORKSPACE
        } else if (context.action === 'rename' && previousWorkspace === context.name) {
            patch.workspace = next.workspace || context.newName
        } else if (context.action === 'delete' && previousWorkspace === context.name) {
            patch.workspace = next.workspace || DEFAULT_WORKSPACE
        }
        Object.assign(state, patch)
    }
    async function runManageAction(payload, life) {
        if (typeof request.manageSubjects !== 'function')
            throw subjectError('ASSISTANT_UNAVAILABLE')
        let result
        try {
            result = await request.manageSubjects(payload)
        } catch (error) {
            if (disposed || life !== accountEpoch) return STALE
            throw manageFailure(error)
        }
        if (disposed || life !== accountEpoch) return STALE
        return result
    }
    async function listSubjects() {
        if (disposed) throw subjectError('ASSISTANT_UNAVAILABLE')
        const life = accountEpoch
        const result = await runManageAction({ action: 'list' }, life)
        if (result === STALE) return state.profile
        applyManageResult(result, { action: 'list' })
        return state.profile
    }
    async function createSubject(rawName) {
        if (disposed) throw subjectError('ASSISTANT_UNAVAILABLE')
        const name = normalizeSubjectName(rawName)
        const subjects = Array.isArray(state.profile.subjects) ? state.profile.subjects : []
        if (subjects.includes(name)) throw subjectError('ASSISTANT_SUBJECT_DUPLICATE')
        if (subjects.length >= MAX_SUBJECTS) throw subjectError('ASSISTANT_SUBJECT_LIMIT')
        const life = accountEpoch
        const result = await runManageAction({ action: 'create', name }, life)
        if (result === STALE) return state.profile
        applyManageResult(result, { action: 'create', name })
        return state.profile
    }
    async function renameSubject(workspace, rawName) {
        if (disposed) throw subjectError('ASSISTANT_UNAVAILABLE')
        const from = String(workspace ?? '').trim()
        if (!from || from === DEFAULT_WORKSPACE) throw subjectError('ASSISTANT_SUBJECT_RESERVED')
        const to = normalizeSubjectName(rawName)
        if (to === from) return state.profile
        const subjects = Array.isArray(state.profile.subjects) ? state.profile.subjects : []
        if (subjects.some((subject) => subject !== from && subject === to))
            throw subjectError('ASSISTANT_SUBJECT_DUPLICATE')
        const known = subjects.includes(from) || state.conversations.some((item) => (item.workspace || DEFAULT_WORKSPACE) === from)
        if (!known) throw subjectError('ASSISTANT_SUBJECT_INVALID')
        if (!subjects.includes(from) && subjects.length >= MAX_SUBJECTS)
            throw subjectError('ASSISTANT_SUBJECT_LIMIT')
        const life = accountEpoch
        const result = await runManageAction({ action: 'rename', name: from, newName: to }, life)
        if (result === STALE) return state.profile
        applyManageResult(result, { action: 'rename', name: from, newName: to })
        return state.profile
    }
    async function deleteSubject(workspace) {
        if (disposed) throw subjectError('ASSISTANT_UNAVAILABLE')
        const from = String(workspace ?? '').trim()
        if (!from || from === DEFAULT_WORKSPACE) throw subjectError('ASSISTANT_SUBJECT_RESERVED')
        const subjects = Array.isArray(state.profile.subjects) ? state.profile.subjects : []
        const moving = state.conversations.filter((item) => (item.workspace || DEFAULT_WORKSPACE) === from)
        if (!subjects.includes(from) && moving.length === 0) return state.profile
        const life = accountEpoch
        const result = await runManageAction({ action: 'delete', name: from }, life)
        if (result === STALE) return state.profile
        applyManageResult(result, { action: 'delete', name: from })
        return state.profile
    }
    async function reorderSubject(fromRaw, targetRaw, position = 'before') {
        if (disposed) throw subjectError('ASSISTANT_UNAVAILABLE')
        const from = String(fromRaw ?? '').trim()
        const target = String(targetRaw ?? '').trim()
        if (!from || from === DEFAULT_WORKSPACE || !target || target === DEFAULT_WORKSPACE)
            throw subjectError('ASSISTANT_SUBJECT_RESERVED')
        const subjects = Array.isArray(state.profile.subjects) ? state.profile.subjects : []
        if (!subjects.includes(from) || !subjects.includes(target))
            throw subjectError('ASSISTANT_SUBJECT_INVALID')
        if (from === target) return state.profile
        const normalizedPosition = position === 'after' ? 'after' : 'before'
        const life = accountEpoch
        const result = await runManageAction({
            action: 'reorder',
            name: from,
            target,
            position: normalizedPosition
        }, life)
        if (result === STALE) return state.profile
        applyManageResult(result, {
            action: 'reorder',
            name: from,
            target,
            position: normalizedPosition
        })
        return state.profile
    }
    async function moveConversation(conversationID, rawWorkspace) {
        if (disposed) throw subjectError('ASSISTANT_UNAVAILABLE')
        const target = String(rawWorkspace ?? '').trim() || DEFAULT_WORKSPACE
        const conversation = state.conversations.find((item) => item.id === conversationID)
        if (!conversation) throw subjectError('ASSISTANT_UNKNOWN')
        const known = target === DEFAULT_WORKSPACE
            || (state.profile.subjects || []).includes(target)
            || state.conversations.some((item) => (item.workspace || DEFAULT_WORKSPACE) === target)
        if (!known) throw subjectError('ASSISTANT_SUBJECT_INVALID')
        const current = conversation.workspace || DEFAULT_WORKSPACE
        if (current === target) return conversation
        if (
            conversation.state === 'running' ||
            (state.selected?.id === conversationID && state.selected.state === 'running')
        )
            throw subjectError('ASSISTANT_BUSY')
        const life = accountEpoch
        const result = await runManageAction({ action: 'move', conversationId: conversationID, target }, life)
        if (result === STALE) return conversation
        applyManageResult(result, { action: 'move', conversationId: conversationID, target })
        return state.conversations.find((item) => item.id === conversationID) || conversation
    }
    function dispose() {
        ++epoch
        accountEpoch++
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
        chooseWorkspace,
        listSubjects,
        createSubject,
        renameSubject,
        deleteSubject,
        reorderSubject,
        moveConversation,
        dispose,
        poll: schedule
    }
}

export function groupConversations(rows, profile) {
    const order = unique([
        DEFAULT_WORKSPACE,
        ...(profile?.subjects || []),
        ...rows.map((item) => item.workspace || DEFAULT_WORKSPACE)
    ])
    return order
        .map((workspace) => ({
            workspace,
            rows: rows.filter((item) => (item.workspace || DEFAULT_WORKSPACE) === workspace)
        }))
}
export function workspaceSuggestions(profile) {
    return unique((profile?.subjects || []).filter(Boolean)).slice(0, 3)
}
