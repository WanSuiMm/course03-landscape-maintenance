import { app } from 'electron';
import { randomUUID } from 'node:crypto';
import { mkdir, writeFile } from 'node:fs/promises';
import { isAbsolute, join } from 'node:path';
import { createDesktopApp } from './main.mjs';
import { createCourse03StatisticsClient } from './course03-statistics.mjs';

app.setName('Course 03 Landscape');
app.enableSandbox();
const openLandscapeDemo = process.argv.includes('--landscape-demo');
const courseStack = process.argv.includes('--course03-stack');
const passwordMode = process.argv.includes('--course03-password');
const statsMode = courseStack && process.argv.includes('--course03-statistics');
const verifyStats = !passwordMode && statsMode && process.argv.includes('--course03-verify-statistics');
const verifyOnly = !passwordMode && (verifyStats || (courseStack && process.argv.includes('--course03-verify')));
const courseProfile = process.env.COURSE03_ELECTRON_PROFILE;
const statsURL = process.env.COURSE03_STATS_URL;
const statsToken = process.env.COURSE03_STATS_TOKEN;
const authURL = passwordMode ? process.env.COURSE03_AUTH_URL : undefined;
delete process.env.COURSE03_STATS_TOKEN;
delete process.env.COURSE03_AUTH_URL;
if (passwordMode && !courseStack) {
  console.error('Course 03 password mode requires --course03-stack.');
  app.exit(2);
  process.exit(2);
}
if (courseStack) {
  if (!courseProfile || !isAbsolute(courseProfile) || openLandscapeDemo) {
    console.error('Course 03 stack requires a separate absolute profile and cannot use demo mode.');
    app.exit(2);
    process.exit(2);
  }
  await mkdir(courseProfile, { recursive: true });
  app.setPath('userData', courseProfile);
} else {
  const localCourseProfile = join(app.getPath('appData'), 'BFU-Course03-Landscape');
  await mkdir(localCourseProfile, { recursive: true });
  app.setPath('userData', localCourseProfile);
}
if (openLandscapeDemo) process.env.P3_WORKSPACE_MODE = 'demo';
if (!app.requestSingleInstanceLock({ openLandscapeDemo })) app.quit();
else {
  let desktop;
  app.on('second-instance', (_event, _argv, _cwd, data) => {
    desktop?.window?.show();
    desktop?.window?.focus();
    if (data?.openLandscapeDemo && process.env.P3_WORKSPACE_MODE !== 'grpc')
      void desktop?.action('surface:set', { surface: 'landscape' }).catch(() => {});
  });
  app.whenReady().then(async () => {
    if (!courseStack) {
      desktop = await createDesktopApp({ initialSurface: openLandscapeDemo ? 'landscape' : 'browser' });
      return;
    }
    const { createCourse03AgentProcess } = await import('./course03-agent-process.mjs');
    const { createCourse03WorkspaceProcess } = await import('./course03-workspace-process.mjs');
    const grpcEnv = Object.fromEntries(['P3_WORKSPACE_TOKEN', 'P3_WORKSPACE_ADDRESS', 'P3_WORKSPACE_PROTO_PATH']
      .filter(key => process.env[key] !== undefined && !(passwordMode && key === 'P3_WORKSPACE_TOKEN'))
      .map(key => [key, process.env[key]]));
    delete process.env.P3_WORKSPACE_TOKEN;
    if (!passwordMode && !grpcEnv.P3_WORKSPACE_TOKEN) throw new Error('Course 03 workspace token not set');
    if (passwordMode && !authURL) throw new Error('Course 03 auth URL not set');
    let workbench;
    desktop = await createDesktopApp({
      initialSurface: 'landscape', show: !verifyOnly,
      backendFactory: createCourse03AgentProcess,
      landscapeFactory: () => (workbench = createCourse03WorkspaceProcess(grpcEnv)),
      statisticsClient: statsMode ? createCourse03StatisticsClient(statsURL, statsToken) : null,
      passwordAuthURL: passwordMode ? authURL : null
    });
    if (verifyStats) {
      const { verifyCourse03Stats } = await import('./course03-statistics-verify.mjs');
      await verifyCourse03Stats(desktop, workbench, courseProfile);
      await desktop.close();
      app.quit();
    } else if (verifyOnly) {
      const workspace = await workbench.describe();
      const sample = await workbench.list({ resource: 'work_orders', limit: 10, offset: 0 });
      const pids = [process.pid, desktop.backend.pid, workbench.pid];
      if (!pids.every(pid => Number.isSafeInteger(pid) && pid > 0) || new Set(pids).size !== 3 ||
          !workspace.resources?.some(item => item.key === 'work_orders') || !sample.records?.length)
        throw new Error('Course 03 runtime topology not ready');
      const sites = await workbench.list({ resource: 'sites', limit: 10, offset: 0 });
      const siteId = sites.records[0]?.id;
      if (!siteId) throw new Error('No seeded course site');
      const teams = await workbench.list({ resource: 'teams', siteId, limit: 10, offset: 0 });
      const teamId = teams.records[0]?.id;
      if (!teamId) throw new Error('No seeded course team');
      const order = await workbench.create({ resource: 'work_orders', siteId, teamId, maintenanceType: 'pruning',
        title: 'STACK8_CHECK_' + randomUUID(), dueAt: new Date(Date.now() + 86_400_000).toISOString(),
        detail: 'Synthetic Course 03 integration fixture' });
      const posted = await workbench.transition({ resource: 'work_orders', id: order.id, status: 'dispatched' });
      if (order.status !== 'pending_dispatch' || posted.status !== 'dispatched')
        throw new Error('Course 03 test order was not dispatched');
      await writeFile(join(courseProfile, 'course03-receipt.json'), JSON.stringify({
        p1: pids[0], p2: pids[1], p3: pids[2], workOrdersRead: sample.records.length,
        mode: 'grpc', testOrderId: posted.id, testOrderStatus: posted.status
      }) + '\n', { flag: 'wx' });
      await desktop.close();
      app.quit();
    }
  }).catch(error => {
    // Keep secrets, remote page text and private paths out of terminal output.
    if (verifyStats && /^[A-Z_0-9]+$/.test(error?.message ?? '')) console.error(error.message);
    console.error('mini-DSH Browser could not start. Check the private application-data directory and installed dependencies.');
    app.exit(1);
  });
}
