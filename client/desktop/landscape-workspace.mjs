import { createRequire } from 'node:module';
import { existsSync } from 'node:fs';
import { isIP } from 'node:net';
import { isAbsolute, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createLandscapeDemo } from './landscape-demo.mjs';

const require = createRequire(import.meta.url);
let grpc, protoLoader;
const directory = fileURLToPath(new URL('.', import.meta.url));
const ADJACENT_PROTO = resolve(directory, 'workspace.proto');
const SIBLING_PROTO = resolve(directory, '../../workbench/api/workspace.proto');
const WORKSPACE = 'landscape';
const CALL_TIMEOUT_MS = 15_000;

function loadGrpcDependencies() {
  if (grpc && protoLoader) return;
  try {
    grpc = require('@grpc/grpc-js');
    protoLoader = require('@grpc/proto-loader');
  } catch {
    throw new Error('园林工作台依赖未安装；请按 desktop/README.md 安装打包依赖。');
  }
}

function safeRpcError(error) {
  if (error?.code === grpc.status.UNAUTHENTICATED)
    return Object.assign(new Error('登录状态已失效，请重新登录。'), { code: 'COURSE03_AUTH_EXPIRED' });
  const messages = {
    [grpc.status.PERMISSION_DENIED]: '当前账号没有执行此项养护操作的权限。',
    [grpc.status.UNAVAILABLE]: '无法连接园林养护服务，请确认本机服务或安全隧道已启动。',
    [grpc.status.DEADLINE_EXCEEDED]: '园林服务响应超时，请稍后重试。',
    [grpc.status.NOT_FOUND]: '园林服务未找到请求的数据。',
    [grpc.status.INVALID_ARGUMENT]: '园林服务拒绝了无效请求。',
    [grpc.status.FAILED_PRECONDITION]: '当前记录状态不允许此项流转。',
    [grpc.status.RESOURCE_EXHAUSTED]: '园林服务繁忙，请稍后重试。'
  };
  return new Error(messages[error?.code] ?? '园林养护请求失败，请检查服务状态后重试。');
}

function parseAddress(value) {
  const address = String(value || '127.0.0.1:8743').trim();
  let host, portText;
  const ipv6 = /^\[([0-9a-f:]+)\](?::(\d+))?$/i.exec(address);
  const hostname = /^([a-z0-9.-]+)(?::(\d+))?$/i.exec(address);
  if (ipv6) [, host, portText] = ipv6;
  else if (hostname) [, host, portText] = hostname;
  else throw new Error('园林服务地址格式无效，请使用主机名:端口。');

  const port = Number(portText || 8743);
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error('园林服务端口无效。');
  const normalizedHost = host.toLowerCase();
  const isLoopback = (isIP(normalizedHost) === 4 && normalizedHost.startsWith('127.')) || normalizedHost === '::1';
  return { target: ipv6 ? `[${normalizedHost}]:${port}` : `${normalizedHost}:${port}`, isLoopback };
}

function configuredProtoPath(value) {
  const configured = String(value ?? '').trim();
  if (configured) return isAbsolute(configured) ? configured : resolve(directory, configured);
  return existsSync(ADJACENT_PROTO) ? ADJACENT_PROTO : SIBLING_PROTO;
}

export function createLandscapeWorkspace({ env = process.env, getToken } = {}) {
  return env.P3_WORKSPACE_MODE === 'grpc' ? createGrpcWorkspace(env, getToken) : createLandscapeDemo();
}

function createGrpcWorkspace(env, getToken = () => env.P3_WORKSPACE_TOKEN) {
  let client;

  function getClient() {
    if (client) return client;
    loadGrpcDependencies();
    const { target, isLoopback } = parseAddress(env.P3_WORKSPACE_ADDRESS);
    const protoPath = configuredProtoPath(env.P3_WORKSPACE_PROTO_PATH);
    let definition;
    try {
      definition = grpc.loadPackageDefinition(protoLoader.loadSync(protoPath, {
        keepCase: false,
        longs: String,
        defaults: true,
        oneofs: true
      }));
    } catch {
      throw new Error('未找到园林养护服务协议，请检查 P3_WORKSPACE_PROTO_PATH 配置。');
    }

    const credentials = isLoopback ? grpc.credentials.createInsecure() : grpc.credentials.createSsl();
    client = new definition.workspace.v1.WorkspaceService(target, credentials);
    return client;
  }

  function call(method, request) {
    return new Promise((resolveCall, rejectCall) => {
      let rpcClient;
      try { rpcClient = getClient(); }
      catch (error) { rejectCall(error); return; }

      const metadata = new grpc.Metadata();
      const token = String(getToken() ?? '').trim();
      if (token) metadata.set('authorization', `Bearer ${token}`);
      rpcClient[method](request, metadata, { deadline: new Date(Date.now() + CALL_TIMEOUT_MS) }, (error, response) => {
        if (error) rejectCall(safeRpcError(error));
        else resolveCall(response);
      });
    });
  }

  return Object.freeze({
    mode: 'grpc',
    describe() {
      return call('describe', { workspace: WORKSPACE });
    },
    list({ resource, query, limit, offset, siteId = '' }) {
      return call('list', { workspace: WORKSPACE, resource, query, limit, offset, siteId });
    },
    create({ resource, title, siteId, teamId, maintenanceType, dueAt, detail }) {
      return call('create', { workspace: WORKSPACE, resource, title, siteId, teamId, maintenanceType, dueAt, detail });
    },
    transition({ resource, id, status }) {
      return call('transition', { workspace: WORKSPACE, resource, id, status });
    },
    review({ resource, id, reviewerId, result, note }) {
      return call('review', { workspace: WORKSPACE, resource, id, reviewerId, result, note });
    },
    rework({ resource, id, dueAt }) {
      return call('rework', { workspace: WORKSPACE, resource, id, dueAt });
    },
    close() {
      client?.close();
      client = undefined;
    }
  });
}
