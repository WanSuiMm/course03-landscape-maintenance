import { randomUUID } from 'node:crypto';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';

export async function verifyCourse03Stats(desktop, workbench, profile) {
  const wc = desktop.window.webContents;
  const js = source => wc.executeJavaScript(source);
  const click = selector => js(`document.querySelector(${JSON.stringify(selector)}).click()`);
  const until = async (code, expression) => {
    const deadline = Date.now() + 32_000;
    while (Date.now() < deadline) {
      if (await js(expression)) return;
      await new Promise(done => setTimeout(done, 100));
    }
    throw new Error(code);
  };
  const hasTotal = value => `document.querySelector('#stats-total').textContent.trim() === '${value}'
    && !document.querySelector('#stats-refresh').disabled && document.querySelector('#stats-error').hidden`;

  await until('STATS_TAB_NOT_READY', "document.querySelector('#stats-tab')");
  await click('#stats-tab');
  await until('STATS_BASELINE_NOT_10', hasTotal(10));
  if (!(await js("document.querySelector('.landscape-search').hidden"))) throw new Error('STATS_LIST_SEARCH_VISIBLE');
  const baselineGroups = await js("document.querySelector('#stats-rows').children.length");

  const { records: sites } = await workbench.list({ resource: 'sites', limit: 10, offset: 0 });
  const siteId = sites[0]?.id;
  if (!siteId) throw new Error('STATS_TEST_SITE_MISSING');
  const { records: teams } = await workbench.list({ resource: 'teams', siteId, limit: 10, offset: 0 });
  const teamId = teams[0]?.id;
  if (!teamId) throw new Error('STATS_TEST_TEAM_MISSING');
  const order = await workbench.create({ resource: 'work_orders', siteId, teamId, maintenanceType: 'pruning',
    title: 'STATS_DESKTOP_CHECK_' + randomUUID(), dueAt: new Date(Date.now() + 86_400_000).toISOString(), detail: '' });
  const posted = await workbench.transition({ resource: 'work_orders', id: order.id, status: 'dispatched' });
  if (posted.status !== 'dispatched' || posted.id !== order.id) throw new Error('STATS_TEST_DISPATCH_FAILED');
  if (!(await js(hasTotal(10)))) throw new Error('STATS_UPDATED_WITHOUT_REFRESH');

  await click('#stats-refresh');
  await until('STATS_AFTER_REFRESH_NOT_11', hasTotal(11));
  const finalGroups = await js("document.querySelector('#stats-rows').children.length");
  if (finalGroups !== baselineGroups + 1) throw new Error('STATS_NEW_GROUP_MISSING');
  await click('#stats-refresh');
  await until('STATS_REPEAT_CHANGED', hasTotal(11));
  const rows = await js(`[...document.querySelectorAll('#stats-rows tr')].map(row =>
    [...row.cells].map(cell => cell.textContent.trim()))`);
  if (rows.length !== finalGroups || rows.reduce((count, row) => count + Number(row[2]), 0) !== 11)
    throw new Error('STATS_TABLE_TOTAL_MISMATCH');

  desktop.window.showInactive();
  try {
    await js('new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))');
    const screenshot = await wc.capturePage();
    if (screenshot.isEmpty()) throw new Error('STATS_SCREENSHOT_EMPTY');
    await writeFile(join(profile, 'course03-statistics.png'), screenshot.toPNG());
  } finally {
    desktop.window.hide();
  }
  await writeFile(join(profile, 'course03-statistics-receipt.json'), JSON.stringify({
    baselineTotal: 10, baselineGroups, orderId: posted.id, orderStatus: posted.status,
    afterRefresh: 11, afterRepeat: 11, finalGroups, rows, agentTasks: desktop.snapshot().tasks.length
  }, null, 2) + '\n', { flag: 'wx' });
}
