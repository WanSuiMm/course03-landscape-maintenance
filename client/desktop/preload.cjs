'use strict';
const { contextBridge, ipcRenderer } = require('electron');
const actions = new Set([
  'state:get', 'ui:bounds', 'ui:modal', 'tab:new', 'tab:activate', 'tab:close',
  'tab:navigate', 'tab:back', 'tab:forward', 'tab:reload', 'tab:stop',
  'sidebar:toggle', 'agent:configure', 'agent:submit', 'agent:takeover',
  'agent:resume', 'agent:cancel', 'agent:decision', 'agent:recover',
  'window:minimize', 'window:toggleMaximize', 'window:close', 'surface:set'
]);
contextBridge.exposeInMainWorld('desktop', Object.freeze({
  invoke(action, payload = {}) {
    if (!actions.has(action)) return Promise.reject(new Error('不支持的操作'));
    return ipcRenderer.invoke('mini-dsh:action', action, payload);
  },
  subscribe(listener) {
    if (typeof listener !== 'function') throw new TypeError('A listener is required');
    const receive = (_event, snapshot) => listener(snapshot);
    ipcRenderer.on('mini-dsh:state', receive);
    return () => ipcRenderer.removeListener('mini-dsh:state', receive);
  },
  onFocusAddress(listener) {
    if (typeof listener !== 'function') throw new TypeError('A listener is required');
    const receive = () => listener();
    ipcRenderer.on('mini-dsh:focus-address', receive);
    return () => ipcRenderer.removeListener('mini-dsh:focus-address', receive);
  },
  auth: Object.freeze({
    state() { return ipcRenderer.invoke('p3:auth:state'); },
    login({ username, password } = {}) {
      return ipcRenderer.invoke('p3:auth:login', { username, password });
    },
    logout() { return ipcRenderer.invoke('p3:auth:logout'); },
    subscribe(listener) {
      if (typeof listener !== 'function') throw new TypeError('A listener is required');
      const receive = (_event, snapshot) => listener(snapshot);
      ipcRenderer.on('p3:auth-state', receive);
      return () => ipcRenderer.removeListener('p3:auth-state', receive);
    }
  }),
  landscape: Object.freeze({
    describe() { return ipcRenderer.invoke('p3:describe'); },
    statistics({ refresh } = {}) { return ipcRenderer.invoke('p3:statistics', { refresh }); },
    list(input) { return ipcRenderer.invoke('p3:list', input); },
    create(input) { return ipcRenderer.invoke('p3:create', input); },
    transition(input) { return ipcRenderer.invoke('p3:transition', input); },
    review(input) { return ipcRenderer.invoke('p3:review', input); },
    rework(input) { return ipcRenderer.invoke('p3:rework', input); }
  })
}));
