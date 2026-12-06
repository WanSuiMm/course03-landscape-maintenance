import { utilityProcess } from 'electron';
import { fileURLToPath } from 'node:url';

const worker = fileURLToPath(new URL('./course03-workspace-worker.mjs', import.meta.url));
const methods = ['describe', 'list', 'create', 'transition', 'review', 'rework'];
const disconnected = () => new Error('园林工作台进程已退出，请重新打开桌面应用。');

export function createCourse03WorkspaceProcess(env) {
  const childEnv = Object.fromEntries(Object.entries(process.env)
    .filter(([key]) => /^(systemroot|windir|userprofile|home|path|temp|tmp)$/i.test(key)));
  const child = utilityProcess.fork(worker, [], { env: childEnv, serviceName: 'Course03 P3 Workspace' });
  const pending = new Map();
  let nextId = 0;
  let stopped = false;
  function rejectAll() {
    stopped = true;
    for (const { reject, timer } of pending.values()) {
      clearTimeout(timer);
      reject(disconnected());
    }
    pending.clear();
  }
  child.on('exit', rejectAll);
  child.on('error', () => { child.kill(); rejectAll(); });
  child.on('message', ({ id, result, error } = {}) => {
    const entry = pending.get(id);
    if (!entry) return;
    pending.delete(id);
    clearTimeout(entry.timer);
    if (typeof error === 'string') entry.reject(new Error(error));
    else if (error?.code === 'COURSE03_AUTH_EXPIRED')
      entry.reject(Object.assign(new Error('登录状态已失效，请重新登录。'), { code: error.code }));
    else if (typeof error?.message === 'string') entry.reject(new Error(error.message));
    else entry.resolve(result);
  });
  function call(method, value) {
    if (stopped) return Promise.reject(disconnected());
    return new Promise((resolve, reject) => {
      const id = ++nextId;
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(new Error('园林工作台响应超时，写入操作请先刷新核对。'));
      }, 18_000);
      pending.set(id, { resolve, reject, timer });
      try { child.postMessage({ id, method, value }); }
      catch { clearTimeout(timer); pending.delete(id); reject(disconnected()); }
    });
  }
  const ready = call('init', env);
  // Startup may fail before the renderer has made its first workbench request.
  void ready.catch(() => {});
  return Object.freeze({
    mode: 'grpc',
    get pid() { return child.pid; },
    ...Object.fromEntries(methods.map(method => [method, value => ready.then(() => call(method, value))])),
    setToken(token) { return ready.then(() => call('setToken', token)); },
    close() { child.kill(); rejectAll(); }
  });
}
