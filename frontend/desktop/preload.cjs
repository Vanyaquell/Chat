const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('chatDesktop', {
  readToken: () => ipcRenderer.invoke('chat:token:get'),
  writeToken: value => ipcRenderer.invoke('chat:token:set', value),
  clearToken: () => ipcRenderer.invoke('chat:token:clear'),
  copyInviteLink: value => ipcRenderer.invoke('chat:invite:copy', value),
  saveFile: value => ipcRenderer.invoke('chat:file:save', value),
  notify: value => ipcRenderer.invoke('chat:notify', value),
  setUnread: count => ipcRenderer.invoke('chat:unread',count),
  onOpenChat: callback => { const listener=(_event,id)=>callback(id); ipcRenderer.on('chat:open',listener); return ()=>ipcRenderer.removeListener('chat:open',listener); }
});
