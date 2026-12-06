import { createLandscapeWorkspace } from './landscape-workspace.mjs';

const port = process.parentPort;
const methods = new Set(['describe', 'list', 'create', 'transition', 'review', 'rework']);
let workspace;
port.on('message', async ({ data }) => {
  if (!data || !Number.isSafeInteger(data.id)) return;
  const { id, method, value } = data;
  try {
    if (method === 'init' && !workspace && typeof value?.P3_WORKSPACE_TOKEN === 'string') {
      workspace = createLandscapeWorkspace({ env: { ...value, P3_WORKSPACE_MODE: 'grpc' } });
      port.postMessage({ id, result: true });
      return;
    }
    if (!workspace || !methods.has(method)) throw new Error('园林工作台请求无效。');
    port.postMessage({ id, result: await workspace[method](value) });
  } catch (cause) {
    const message = cause?.message;
    const error = typeof message === 'string' && /^[\u3400-\u9fff]/u.test(message)
      ? message.slice(0, 200) : '园林工作台请求失败，请刷新后核对。';
    port.postMessage({ id, error });
  }
});
