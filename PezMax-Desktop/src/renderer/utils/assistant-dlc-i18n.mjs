const zh = {
  title: '学习助手', newChat: '新会话', workspace: '工作区', global: '全局',
  welcomeTag: '你的学习空间', greetingMorning: '早上好', greetingAfternoon: '下午好', greetingEvening: '晚上好',
  welcomeNoName: '同学', welcomeTitle: '今天想学些什么？', welcomeBody: '从真实课程出发，提出学习问题，或查找平台上的试卷、电子书和学习书签。',
  configureProfile: '完善学习画像', profileTitle: '了解你的学习方向', profileBody: '这些信息将作为后续提问的背景，并不是系统提示词。',
  major: '专业', grade: '年级', subjects: '课程', subjectHint: '输入真实课程名后按回车；最多 12 门。', goal: '学习目标',
  save: '保存', cancel: '取消', close: '关闭', settings: '设置', modelSettings: '模型设置',
  modelBaseUrl: '接口地址', modelId: '模型 ID', apiKey: 'API Key', rememberKey: '在后端保存凭据',
  serverKey: 'Key 由后端托管', serverKeyBody: 'API Key 仅发送给 Go 后端，用于加密保存或在进程内保留，并按需传给你配置的模型服务。它与平台登录令牌分开，不会显示在公开会话事件中。',
  modelRequiredTitle: '先连接你的模型', modelRequiredBody: '首次使用需要接口地址、模型 ID 和 API Key。没有模型配置时，提问暂不可用。',
  catalogOnly: '只检索已上架目录，不读取文件正文', noDocuments: '本阶段暂不提供文档生成或下载。',
  placeholder: '输入学习问题，Enter 发送，Shift + Enter 换行', send: '发送', stop: '停止生成', stopping: '正在停止…',
  generating: '正在准备…', progressSearching: '检索已上架资料目录', progressReading: '整理课程内容', progressSummarizing: '组织回答',
  failed: '本轮未完成，请重试', stopped: '本轮已停止', completed: '回答完成', empty: '还没有历史对话',
  settingsOnly: '设置', rename: '重命名', archive: '归档会话', archiveConfirm: '归档后不能继续提问，是否继续？', archiveDone: '已归档',
  editTitle: '会话名称', chooseWorkspace: '选择工作区', createWorkspace: '为当前会话设置课程工作区',
  ASSISTANT_BUSY: '该会话正在生成，请等待完成或先停止。', ASSISTANT_STALE: '会话已在其他设备更新，请刷新后继续。',
  ASSISTANT_UNAVAILABLE: '学习助手执行服务未启用，历史会话仍可查看。', ASSISTANT_MODEL_REQUIRED: '请先配置模型。',
  ASSISTANT_INTERNAL: '助手服务暂不可用，请稍后重试。', ASSISTANT_AUTH: '请先登录。',
  profileRequired: '请先填写专业、年级和至少一门真实课程。', subjectFind: '查找{subject}相关的已上架资料', subjectReview: '我想复习{subject}，应该先梳理哪些重点？'
  ,backLegacy: '返回旧助手', toggleSidebar: '收起或展开会话列表', you: '你', done: '已完成',
  requestFailed: '请求未完成，请检查设置或稍后重试。', saveFailed: '保存失败，请确认输入后重试。',
  masterKeyHelp: '如需加密保存密钥，请先在后端配置主密钥；也可不勾选保存，仅在本次进程内使用。',
  catalogPartial: '部分目录检索未完成，回答中的结果可能不完整。'
}
const en = {
  title: 'Study assistant', newChat: 'New conversation', workspace: 'Workspace', global: 'General',
  welcomeTag: 'Your learning space', greetingMorning: 'Good morning', greetingAfternoon: 'Good afternoon', greetingEvening: 'Good evening',
  welcomeNoName: 'there', welcomeTitle: 'What would you like to learn?', welcomeBody: 'Start with your real courses, ask a question, or find approved papers, ebooks and bookmarks.',
  configureProfile: 'Complete learning profile', profileTitle: 'Tell us about your goals', profileBody: 'These structured details provide background for later questions; they are not a system prompt.',
  major: 'Major', grade: 'Grade', subjects: 'Courses', subjectHint: 'Press Enter to add a real course; up to 12.', goal: 'Learning goal',
  save: 'Save', cancel: 'Cancel', close: 'Close', settings: 'Settings', modelSettings: 'Model settings',
  modelBaseUrl: 'Base URL', modelId: 'Model ID', apiKey: 'API Key', rememberKey: 'Store credentials on the backend',
  serverKey: 'Backend-managed key', serverKeyBody: 'Your API Key is sent only to the Go backend. It is encrypted for storage or kept in process memory, and forwarded only to your model service. It is separate from your platform login token and excluded from public conversation events.',
  modelRequiredTitle: 'Connect your model first', modelRequiredBody: 'Enter the base URL, model ID and API Key before your first question.',
  catalogOnly: 'Search approved catalogs only; no file contents are read', noDocuments: 'Document generation and downloads are not included in this phase.',
  placeholder: 'Ask a study question. Enter to send, Shift + Enter for a new line', send: 'Send', stop: 'Stop generation', stopping: 'Stopping…',
  generating: 'Preparing…', progressSearching: 'Searching approved resource catalogs', progressReading: 'Reviewing course context', progressSummarizing: 'Composing the answer',
  failed: 'This turn did not complete. Please try again.', stopped: 'Turn stopped', completed: 'Answer complete', empty: 'No conversations yet',
  settingsOnly: 'Settings', rename: 'Rename', archive: 'Archive conversation', archiveConfirm: 'Archive this conversation? You cannot send more messages to it.', archiveDone: 'Archived',
  editTitle: 'Conversation name', chooseWorkspace: 'Choose workspace', createWorkspace: 'Set this conversation’s course workspace',
  ASSISTANT_BUSY: 'This conversation is generating. Wait or stop it first.', ASSISTANT_STALE: 'This conversation changed on another device. Refresh before continuing.',
  ASSISTANT_UNAVAILABLE: 'The study runtime is not enabled. You can still view conversation history.', ASSISTANT_MODEL_REQUIRED: 'Configure a model first.',
  ASSISTANT_INTERNAL: 'The assistant is temporarily unavailable. Please try again.', ASSISTANT_AUTH: 'Sign in first.',
  profileRequired: 'Enter a major, grade and at least one actual course.', subjectFind: 'Find approved resources for {subject}', subjectReview: 'I want to review {subject}. Which key topics should I organize first?'
  ,backLegacy: 'Back to legacy assistant', toggleSidebar: 'Toggle conversation list', you: 'You', done: 'Done',
  requestFailed: 'The request did not complete. Check your settings or try again.', saveFailed: 'Could not save. Check the fields and try again.',
  masterKeyHelp: 'Configure a backend master key to store credentials securely, or keep them in process memory without the storage option.',
  catalogPartial: 'Some catalog queries did not complete. The listed results may be incomplete.'
}
export const assistantLocales = { zh, en }
export function assistantTranslator(language = 'zh') {
  const locale = String(language).toLowerCase().startsWith('en') ? en : zh
  return (key, params = {}) => Object.entries(params).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, String(value)), locale[key] || key)
}
if (Object.keys(zh).length !== Object.keys(en).length) throw new Error('assistant locale keys must stay in sync')
