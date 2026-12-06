const PROTOCOL = 'course03-agent-v1';
const BACKEND_METHODS = new Set([
  'ready', 'snapshot', 'bindTab', 'configure', 'submit', 'pause', 'resume', 'cancel', 'recover',
  'approve', 'reject', 'close',
]);
const DRIVER_METHODS = new Set([
  'open', 'execute', 'closeSession', 'getStorageState', 'storageState', 'preview', 'close',
  'bindHarnessSession', 'invalidateSessionRefs', 'pauseHarnessSession', 'resumeHarnessSession',
]);

function record(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

function onlyKeys(value, keys) {
  return record(value) && Object.keys(value).every(key => keys.has(key));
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

function remoteError(value) {
  const error = Object.assign(new Error(typeof value?.message === 'string' ? value.message : 'Driver request failed'), {
    name: typeof value?.name === 'string' ? value.name : 'Error',
  });
  for (const key of ['code', 'status', 'sideEffectStarted', 'contextClosed', 'retryable', 'networkOutcome']) {
    const field = value?.[key];
    if (typeof field === 'string' || typeof field === 'number' || typeof field === 'boolean') error[key] = field;
  }
  return error;
}

function validateUrl(url) {
  if (typeof url !== 'string' || !url.length || url.length > 4096 || /[\x00-\x1f\x7f]/u.test(url)) {
    return { ok: false, error: { code: 'INVALID_URL' } };
  }
  try {
    const parsed = new URL(url);
    if (!['http:', 'https:'].includes(parsed.protocol) || !parsed.hostname || parsed.username || parsed.password || parsed.origin === 'null') {
      return { ok: false, error: { code: 'INVALID_URL' } };
    }
    return { ok: true };
  } catch {
    return { ok: false, error: { code: 'INVALID_URL' } };
  }
}

function withoutSignal(options) {
  const value = record(options) ? { ...options } : {};
  const signal = value.signal;
  delete value.signal;
  return { value, signal };
}

function abortError(signal) {
  if (signal?.reason instanceof Error) return signal.reason;
  return Object.assign(new Error('The operation was aborted.'), { name: 'AbortError', code: 'ABORT_ERR' });
}

function driverArgumentsValid(method, args) {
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

/** Installs the bounded RPC protocol; exposed so the protocol can be tested without Electron. */
export function attachCourse03AgentWorker({ port = process.parentPort, backendFactory } = {}) {
  if (!port || typeof port.on !== 'function' || typeof port.postMessage !== 'function') {
    throw Object.assign(new Error('Electron utility parent port is required.'), { code: 'COURSE03_AGENT_PARENT_PORT_REQUIRED' });
  }
  const pendingDriver = new Map();
  let backend;
  let initialized = false;
  let initializing = false;
  let closeRequested = false;
  let closed = false;
  let driverSequence = 0;

  function send(message) { port.postMessage({ protocol: PROTOCOL, ...message }); }

  function driverRequest(method, args, signal) {
    if (!DRIVER_METHODS.has(method) || !driverArgumentsValid(method, args)) {
      return Promise.reject(Object.assign(new Error('Driver method or arguments are not allowed.'), {
        code: 'COURSE03_AGENT_RPC_DENIED', status: 403, sideEffectStarted: false,
      }));
    }
    if (closed) return Promise.reject(Object.assign(new Error('Agent worker is closing.'), {
      code: 'COURSE03_AGENT_WORKER_CLOSED', status: 409, sideEffectStarted: false,
    }));
    if (signal?.aborted) return Promise.reject(abortError(signal));
    const id = `d${++driverSequence}`;
    return new Promise((resolve, reject) => {
      let abortListener;
      const finish = callback => value => {
        signal?.removeEventListener('abort', abortListener);
        pendingDriver.delete(id);
        callback(value);
      };
      pendingDriver.set(id, { resolve: finish(resolve), reject: finish(reject) });
      if (signal?.addEventListener) {
        abortListener = () => {
          try { send({ type: 'driver-cancel', id }); } catch { /* Parent exit will reject the in-flight call. */ }
        };
        signal.addEventListener('abort', abortListener, { once: true });
      }
      try { send({ type: 'driver-call', id, method, args }); }
      catch (cause) {
        pendingDriver.delete(id);
        signal?.removeEventListener('abort', abortListener);
        reject(cause);
      }
    });
  }

  const driver = {
    validateUrl,
    open(options = {}) {
      const { value, signal } = withoutSignal(options);
      return driverRequest('open', [value], signal);
    },
    execute(id, request, options = {}) {
      const { value, signal } = withoutSignal(options);
      return driverRequest('execute', [id, request, value], signal);
    },
    closeSession: id => driverRequest('closeSession', [id]),
    getStorageState: id => driverRequest('getStorageState', [id]),
    storageState: id => driverRequest('storageState', [id]),
    preview: id => driverRequest('preview', [id]),
    close: () => driverRequest('close', []),
    bindHarnessSession: (harnessSessionId, tabId) => driverRequest('bindHarnessSession', [harnessSessionId, tabId]),
    invalidateSessionRefs: id => driverRequest('invalidateSessionRefs', [id]),
    pauseHarnessSession: (harnessSessionId, tabId) => driverRequest('pauseHarnessSession', [harnessSessionId, tabId]),
    resumeHarnessSession: (harnessSessionId, tabId) => driverRequest('resumeHarnessSession', [harnessSessionId, tabId]),
  };

  async function initialize(message) {
    if (initialized || initializing || !onlyKeys(message, new Set(['protocol', 'type', 'stateRoot'])) ||
        typeof message.stateRoot !== 'string' || !message.stateRoot.trim()) {
      send({ type: 'protocol-error', error: { code: 'COURSE03_AGENT_PROTOCOL_ERROR', message: 'Invalid or duplicate worker initialization.' } });
      return;
    }
    initializing = true;
    try {
      const factory = backendFactory ?? (async options => {
        const { createDesktopBackend } = await import('./backend.mjs');
        return createDesktopBackend(options);
      });
      backend = await factory({ stateRoot: message.stateRoot, driver,
        onState: state => send({ type: 'state', state }) });
      initialized = true;
      send({ type: 'initialized' });
    } catch (cause) {
      send({ type: 'startup-error', error: serializeError(cause) });
    } finally {
      initializing = false;
    }
  }

  async function dispatchBackend(message) {
    if (!onlyKeys(message, new Set(['protocol', 'type', 'id', 'method', 'args'])) ||
        typeof message.id !== 'string' || !/^p\d{1,12}$/u.test(message.id) ||
        !BACKEND_METHODS.has(message.method) || !Array.isArray(message.args)) {
      if (typeof message.id === 'string' && /^p\d{1,12}$/u.test(message.id)) {
        send({ type: 'rpc-error', id: message.id, error: serializeError(Object.assign(new Error('Backend method or arguments are not allowed.'), {
          code: 'COURSE03_AGENT_RPC_DENIED', status: 403, sideEffectStarted: false,
        })) });
      } else send({ type: 'protocol-error', error: { code: 'COURSE03_AGENT_PROTOCOL_ERROR', message: 'Invalid backend RPC envelope.' } });
      return;
    }
    if (!initialized || !backend) {
      send({ type: 'rpc-error', id: message.id, error: serializeError(Object.assign(new Error('Agent worker is not ready.'), {
        code: 'COURSE03_AGENT_NOT_READY', status: 503, sideEffectStarted: false,
      })) });
      return;
    }
    if (closed || closeRequested) {
      send({ type: 'rpc-error', id: message.id, error: serializeError(Object.assign(new Error('Agent worker is closing.'), {
        code: 'COURSE03_AGENT_WORKER_CLOSED', status: 409, sideEffectStarted: false,
      })) });
      return;
    }
    const closingCall = message.method === 'close';
    if (closingCall) closeRequested = true;
    try {
      const result = await backend[message.method](...message.args);
      send({ type: 'rpc-result', id: message.id, result });
      if (closingCall) closed = true;
    } catch (cause) {
      if (closingCall) closeRequested = false;
      send({ type: 'rpc-error', id: message.id, error: serializeError(cause) });
    }
  }

  function handleMessage(event) {
    const message = event?.data;
    if (!record(message) || message.protocol !== PROTOCOL || typeof message.type !== 'string') {
      send({ type: 'protocol-error', error: { code: 'COURSE03_AGENT_PROTOCOL_ERROR', message: 'Invalid parent message.' } });
      return;
    }
    if (message.type === 'init') { void initialize(message); return; }
    if (message.type === 'rpc') { void dispatchBackend(message); return; }
    if (message.type === 'driver-result' || message.type === 'driver-error') {
      const keys = new Set(['protocol', 'type', 'id', message.type === 'driver-result' ? 'result' : 'error']);
      if (!onlyKeys(message, keys) || typeof message.id !== 'string' || !/^d\d{1,12}$/u.test(message.id)) {
        send({ type: 'protocol-error', error: { code: 'COURSE03_AGENT_PROTOCOL_ERROR', message: 'Invalid driver response.' } });
        return;
      }
      const call = pendingDriver.get(message.id);
      if (!call) return;
      if (message.type === 'driver-result') call.resolve(message.result);
      else call.reject(remoteError(message.error));
      return;
    }
    send({ type: 'protocol-error', error: { code: 'COURSE03_AGENT_PROTOCOL_ERROR', message: 'Message type is not allowed.' } });
  }

  port.on('message', handleMessage);
  return {
    detach() {
      port.removeListener?.('message', handleMessage);
      for (const call of pendingDriver.values()) call.reject(Object.assign(new Error('Worker detached.'), { code: 'COURSE03_AGENT_WORKER_CLOSED' }));
      pendingDriver.clear();
    },
  };
}

if (process.parentPort) {
  for (const key of Object.keys(process.env)) if (key.toUpperCase() === 'P3_WORKSPACE_TOKEN') delete process.env[key];
  attachCourse03AgentWorker();
}
