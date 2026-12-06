const validKey = /^[a-z][a-z_]{0,39}$/;

export function createCourse03StatisticsClient(endpoint, token) {
  if (!/^http:\/\/127\.0\.0\.1:[1-9][0-9]{0,4}$/.test(endpoint ?? '') ||
      Number(new URL(endpoint).port || 80) > 65535 ||
      !/^[A-Za-z0-9_-]{32,96}$/.test(token ?? '')) {
    throw new Error('Invalid private Course 03 statistics tunnel configuration.');
  }
  const url = new URL('/statistics', endpoint);
  return async refresh => {
    let data;
    try {
      const response = await fetch(url, {
        method: refresh ? 'POST' : 'GET',
        headers: { authorization: `Bearer ${token}` },
        redirect: 'error',
        signal: AbortSignal.timeout(25_000)
      });
      if (response.status === 409 || response.status === 429)
        throw new Error('工单统计正在刷新，请稍后重试。');
      if (response.status === 401 || response.status === 403)
        throw new Error('工单统计认证失败。');
      if (!response.ok) throw new Error('暂时无法获取工单统计，请稍后重试。');
      data = await response.json();
    } catch (error) {
      if (/^[\u3400-\u9fff]/u.test(error?.message ?? '')) throw error;
      throw new Error('无法连接工单统计服务，请检查安全隧道后重试。');
    }
    if (!Array.isArray(data?.rows) || data.rows.length > 100 ||
        !Number.isSafeInteger(data.total) || data.total < 0 ||
        data.rows.some(row => !row || typeof row.status !== 'string' || !validKey.test(row.status) ||
          typeof row.maintenanceType !== 'string' || !validKey.test(row.maintenanceType) ||
          !Number.isSafeInteger(row.count) || row.count <= 0) ||
        data.rows.reduce((sum, row) => sum + row.count, 0) !== data.total) {
      throw new Error('工单统计返回格式无效。');
    }
    return {
      rows: data.rows.map(({ status, maintenanceType, count }) => ({ status, maintenanceType, count })),
      total: data.total
    };
  };
}
