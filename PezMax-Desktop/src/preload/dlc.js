import { contextBridge, ipcRenderer } from 'electron'

// The DLC page never receives the platform bearer. Every method returns the
// main process's {ok,data} envelope; the package's host adapter unwraps it.
contextBridge.exposeInMainWorld('dlcHost', {
  context: () => ipcRenderer.invoke('dlc:host-context'),
  sync: (method, path, body) => ipcRenderer.invoke('dlc:host-sync', { method, path, body }),
  assistant: (action, payload) => ipcRenderer.invoke('dlc:host-assistant', { action, payload }),
  onAssistantProgress: callback => {
    const listener = (_event, data) => callback(data)
    ipcRenderer.on('dlc:assistant-progress', listener)
    return () => ipcRenderer.removeListener('dlc:assistant-progress', listener)
  },
  uploadAnswerArtifact: payload => ipcRenderer.invoke('dlc:host-upload-artifact', payload),
  saveArtifact: (artifactId, filename) => ipcRenderer.invoke('dlc:host-save-artifact', { artifactId, filename }),
  openExternal: url => ipcRenderer.invoke('dlc:host-open-external', { url }),
  openResource: resource => ipcRenderer.invoke('dlc:host-open-resource', resource)
})
