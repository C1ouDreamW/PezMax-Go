import request from '@/utils/request'

// All DLC traffic authenticates with the ordinary platform bearer. Model keys
// are submitted only to the Go backend, never sent as the platform's token.
async function call(method, url, data) {
  const response = await request({ method, url, data, skipErrorMsg: true })
  return response?.data ?? response
}
const base = '/datum/assistant'
export const assistantDlcApi = {
  capabilities: () => call('get', `${base}/capabilities`),
  getProfile: () => call('get', `${base}/profile`),
  saveProfile: data => call('put', `${base}/profile`, data),
  getModel: () => call('get', `${base}/model`),
  saveModel: data => call('put', `${base}/model`, data),
  list: () => call('get', `${base}/conversations`),
  create: data => call('post', `${base}/conversations`, data),
  get: id => call('get', `${base}/conversations/${encodeURIComponent(id)}`),
  update: (id, data) => call('patch', `${base}/conversations/${encodeURIComponent(id)}`, data),
  manageSubjects: data => call('post', `${base}/subjects/manage`, data),
  archive: id => call('post', `${base}/conversations/${encodeURIComponent(id)}/archive`, {}),
  events: (id, after) => call('get', `${base}/conversations/${encodeURIComponent(id)}/events?after=${Math.max(0, after)}&limit=100`),
  turn: (id, data) => call('post', `${base}/conversations/${encodeURIComponent(id)}/turns`, data),
  stop: (id, data) => call('post', `${base}/conversations/${encodeURIComponent(id)}/stop`, data)
}
export function assistantErrorCode(error) {
  return error?.response?.data?.error || error?.code || ''
}
