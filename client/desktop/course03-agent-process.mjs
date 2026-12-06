import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const PROTOCOL = 'course03-agent-v1';
const BACKEND_METHODS = Object.freeze([
  'ready', 'snapshot', 'bindTab', 'configure', 'submit', 'pause', 'resume', 'cancel', 'recover',
  'approve', 'reject', 'close',
]);
const DRIVER_METHODS = new Set([
  'open', 'execute', 'closeSession', 'getStorageState', 'storageState', 'preview', 'close',
  'bindHarnessSession', 'invalidateSessionRefs', 'pauseHarnessSession', 'resumeHarnessSession',
]);
const MUTATING_METHODS = new Set([
  'bindTab', 'configure', 'submit', 'pause', 'resume', 'cancel', 'recover', 'approve', 'reject',
]);
const workerPath = join(dirname(fileURLToPath(import.meta.url)), 'course03-agent-worker.mjs');

function record(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

function onlyKeys(value, keys) {
  return record(value) && Object.keys(value).every(key => keys.has(key));
}

function codedError(code, message = code, status = 503, sideEffectStarted) {
  const error = Object.assign(new Error(message), { code, status });
  if (sideEffectStarted !== undefined) error.sideEffectStarted = sideEffectStarted;
  return error;
}

function serializeError(value) {
  const error = value instanceof Error ? value : new Error(String(value ?? 'Unknown error'));
  const result = {
    name: typeof error.name === 'string' ? error.name.slice(0, 80) : 'Error',
    message: typeof error.message === 'string' ? error.message.slice(0, 1000) : 'Operation failed',
  };
  for (const key of ['code', 'status', 'sideEffectStarted', 'contextClosed', 'retryable', 'networkOutcome']) {
    const field = error[key];
    if (typeof field === 'string' || typeof field === 'number' || typeof field === 'boolean') result[key] = field;
  }
  return result;
}

function deserializeError(value, fallbackCode = 'COURSE03_AGENT_WORKER_ERROR') {
  const error = codedError(
    typeof value?.code === 'string' ? value.code : fallbackCode,
    typeof value?.message === 'string' ? value.message : fallbackCode,
    Number.isInteger(value?.status) ? value.status : 503,
    typeof value?.sideEffectStarted === 'boolean' ? value.sideEffectStarted : undefined,
  );
  if (typeof value?.name === 'string') error.name = value.name;
  for (const key of ['contextClosed', 'retryable', 'networkOutcome']) {
    if (typeof value?.[key] === 'string' || typeof value?.[key] === 'boolean') error[key] = value[key];
  }
  return error;
}

function workerEnvironment(source) {
  return Object.fromEntries(Object.entries(source ?? {}).filter(([key, value]) =>
    key.toUpperCase() !== 'P3_WORKSPACE_TOKEN' && typeof value === 'string'));
}

function validDriverCall(method, args) {
  if (!DRIVER_METHODS.has(method) || !Array.isArray(args)) return false;
  const isString = value => typeof value === 'string';
  switch (method) {
    case 'open':
      return args.length === 1 && onlyKeys(args[0], new Set(['id', 'owner', 'sessionId', 'runId', 'taskId', 'storageState'])) &&
        ['id', 'owner', 'sessionId', 'runId', 'taskId'].every(key => isString(args[0][key]));
    case 'execute':
      return args.length === 3 && isString(args[0]) && record(args[1]) &&
        onlyKeys(args[2], new Set(['approved'])) && typeof args[2].approved === 'boolean';
    case 'close':
      return args.length === 0;
    case 'bindHarnessSession':
    case 'pauseHarnessSession':
    case 'resumeHarnessSession':
      return args.length === 2 && args.every(isString);
    case 'closeSession':
    case 'getStorageState':
    case 'storageState':
    case 'preview':
    case 'invalidateSessionRefs':
      return args.length === 1 && isString(args[0]);
    default:
      return false;
  }
}

/** Creates the Course 03 P2 backend in an Electron utility process. */
export async function createCourse03AgentProcess({ stateRoot, driver, onState = () => {}, utilityProcessApi } = {}) {
  if (typeof stateRoot !== 'string' || !stateRoot.trim()) throw codedError('STATE_ROOT_REQUIRED', 'STATE_ROOT_REQUIRED', 400);
  if (!driver || ['validateUrl', 'open', 'execute', 'closeSession', 'preview', 'close'].some(name => typeof driver[name] !== 'function')) {
    throw codedError('DESKTOP_BROWSER_DRIVER_REQUIRED', 'DESKTOP_BROWSER_DRIVER_REQUIRED', 400);
  }
  if (typeof onState !== 'function') throw codedError('DESKTOP_BACKEND_CONFIGURATION_INVALID', 'DESKTOP_BACKEND_CONFIGURATION_INVALID', 400);

  const api = utilityProcessApi ?? (await import('electron')).utilityProcess;
  if (!api || typeof api.fork !== 'function') throw codedError('ELECTRON_UTILITY_PROCESS_UNAVAILABLE');
  const child = api.fork(workerPath, [], { env: workerEnvironment(process.env) });
  const pending = new Map();
  const driverCalls = new Map();
  let initialized = false;
  let exited = false;
  let exitError;
  let startupError;
  let closing = false;
  let closed = false;
  let intentionalExit = false;
  let closePromise;
  let cleanupDriverPromise;
  let lastState;
  let sequence = 0;

  function publish(state) {
    try { Promise.resolve(onState(state)).catch(() => {}); } catch { /* State observers cannot break the process bridge. */ }
  }

  function send(message) {
    try { child.postMessage({ protocol: PROTOCOL, ...message }); }
    catch (cause) { throw deserializeError(serializeError(cause), 'COURSE03_AGENT_MESSAGE_FAILED'); }
  }

  function driverCleanup() {
    if (!cleanupDriverPromise) cleanupDriverPromise = Promise.resolve().then(() => driver.close()).catch(() => {});
    return cleanupDriverPromise;
  }

  function errorForExit(method) {
    return codedError('COURSE03_AGENT_PROCESS_EXITED', 'Course 03 Agent utility process exited.', 503,
      MUTATING_METHODS.has(method));
  }

  function onExit(code) {
    if (exited) return;
    exited = true;
    for (const call of driverCalls.values()) call.controller.abort();
    driverCalls.clear();
    if (intentionalExit) return;
    exitError = codedError('COURSE03_AGENT_PROCESS_EXITED',
      `Course 03 Agent utility process exited${Number.isInteger(code) ? ` (${code})` : ''}.`, 503);
    for (const [id, call] of pending) {
      pending.delete(id);
      call.reject(errorForExit(call.method));
    }
    if (lastState) publish({ ...lastState, status: 'error', error: exitError.code });
    void driverCleanup();
  }

  function protocolFailure(message = 'Course 03 Agent IPC protocol violation.') {
    if (!exitError) exitError = codedError('COURSE03_AGENT_PROTOCOL_ERROR', message, 503, true);
    for (const [id, call] of pending) {
      pending.delete(id);
      call.reject(errorForExit(call.method));
    }
    for (const call of driverCalls.values()) call.controller.abort();
    driverCalls.clear();
    try { child.kill(); } catch { /* The process may already have exited. */ }
  }

  function sendPending(id, call) {
    try { send({ type: 'rpc', id, method: call.method, args: call.args }); }
    catch (cause) {
      pending.delete(id);
      call.reject(deserializeError(serializeError(cause), 'COURSE03_AGENT_MESSAGE_FAILED'));
    }
  }

  function request(method, args) {
    if (!BACKEND_METHODS.includes(method)) return Promise.reject(codedError('COURSE03_AGENT_RPC_DENIED', 'Backend method is not allowed.', 403));
    if (closed || (closing && method !== 'close')) return Promise.reject(codedError('DESKTOP_BACKEND_CLOSED', 'Desktop backend is closed.', 409));
    if (startupError) return Promise.reject(deserializeError(serializeError(startupError), 'COURSE03_AGENT_STARTUP_FAILED'));
    if (exitError) return Promise.reject(errorForExit(method));
    const id = `p${++sequence}`;
    return new Promise((resolve, reject) => {
      const call = { method, args, resolve, reject };
      pending.set(id, call);
      if (initialized) sendPending(id, call);
    });
  }

  async function handleDriverCall(message) {
    const id = message.id;
    if (!onlyKeys(message, new Set(['protocol', 'type', 'id', 'method', 'args'])) ||
        typeof id !== 'string' || !/^d\d{1,12}$/u.test(id) || driverCalls.has(id) || !validDriverCall(message.method, message.args)) {
      try { send({ type: 'driver-error', id, error: serializeError(codedError('COURSE03_AGENT_RPC_DENIED', 'Driver method or arguments are not allowed.', 403, false)) }); }
      catch { protocolFailure(); }
      return;
    }

    const controller = new AbortController();
    driverCalls.set(id, { controller });
    if (typeof driver[message.method] !== 'function') {
      driverCalls.delete(id);
      try { send({ type: 'driver-error', id, error: serializeError(codedError('COURSE03_AGENT_RPC_DENIED', 'Driver method is unavailable.', 403, false)) }); }
      catch { protocolFailure(); }
      return;
    }
    const args = [...message.args];
    if (message.method === 'open') args[0] = { ...args[0], signal: controller.signal };
    if (message.method === 'execute') args[2] = { ...args[2], signal: controller.signal };
    try {
      const result = await driver[message.method](...args);
      if (!exited) send({ type: 'driver-result', id, result });
    } catch (cause) {
      if (!exited) send({ type: 'driver-error', id, error: serializeError(cause) });
    } finally {
      driverCalls.delete(id);
    }
  }

  function handleMessage(message) {
    if (!record(message) || message.protocol !== PROTOCOL || typeof message.type !== 'string') {
      protocolFailure();
      return;
    }
    if (message.type === 'initialized' && onlyKeys(message, new Set(['protocol', 'type']))) {
      if (initialized) { protocolFailure(); return; }
      initialized = true;
      for (const [id, call] of pending) sendPending(id, call);
      return;
    }
    if (message.type === 'startup-error' && onlyKeys(message, new Set(['protocol', 'type', 'error']))) {
      startupError = deserializeError(message.error, 'COURSE03_AGENT_STARTUP_FAILED');
      exitError = startupError;
      for (const [id, call] of pending) {
        pending.delete(id);
        call.reject(deserializeError(serializeError(startupError), 'COURSE03_AGENT_STARTUP_FAILED'));
      }
      intentionalExit = true;
      try { child.kill(); } catch { /* The process may already have exited. */ }
      return;
    }
    if (message.type === 'state' && onlyKeys(message, new Set(['protocol', 'type', 'state']))) {
      lastState = message.state;
      publish(lastState);
      return;
    }
    if ((message.type === 'rpc-result' || message.type === 'rpc-error') &&
        onlyKeys(message, new Set(['protocol', 'type', 'id', message.type === 'rpc-result' ? 'result' : 'error']))) {
      const call = pending.get(message.id);
      if (!call) { protocolFailure('Unexpected Course 03 Agent RPC response.'); return; }
      pending.delete(message.id);
      if (message.type === 'rpc-result') call.resolve(message.result);
      else call.reject(deserializeError(message.error));
      if (call.method === 'close' && message.type === 'rpc-result') {
        intentionalExit = true;
        closed = true;
        try { child.kill(); } catch { /* The backend has already completed its close path. */ }
      }
      return;
    }
    if (message.type === 'driver-call') { void handleDriverCall(message); return; }
    if (message.type === 'driver-cancel' && onlyKeys(message, new Set(['protocol', 'type', 'id'])) &&
        typeof message.id === 'string' && /^d\d{1,12}$/u.test(message.id)) {
      driverCalls.get(message.id)?.controller.abort();
      return;
    }
    if (message.type === 'protocol-error') {
      protocolFailure(typeof message.error?.message === 'string' ? message.error.message : undefined);
      return;
    }
    protocolFailure();
  }

  child.on('message', handleMessage);
  child.on('exit', onExit);
  child.on('error', () => { if (!exited && !intentionalExit) onExit(undefined); });
  try { send({ type: 'init', stateRoot }); }
  catch (cause) {
    intentionalExit = true;
    try { child.kill(); } catch { /* The child may not have started. */ }
    throw cause;
  }

  const backend = { get pid() { return child.pid; } };
  for (const method of BACKEND_METHODS) {
    backend[method] = (...args) => {
      if (method !== 'close') return request(method, args);
      if (closePromise) return closePromise;
      if (closed) return Promise.resolve();
      closing = true;
      if (exited || exitError) {
        closed = true;
        return driverCleanup();
      }
      closePromise = request('close', args);
      return closePromise;
    };
  }
  return backend;
}
