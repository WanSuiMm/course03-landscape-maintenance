const resources = [
  { key: 'sites', label: '绿地台账' },
  { key: 'assets', label: '古树名木' },
  { key: 'work_orders', label: '养护工单', canCreate: true, canTransition: true, canReview: true, canRework: true },
  { key: 'pests', label: '病虫害监测' },
  { key: 'irrigation', label: '灌溉设施' },
  { key: 'inspections', label: '设施巡检' },
  { key: 'adoptions', label: '认建认养' },
  { key: 'feedback', label: '公众反馈' },
  { key: 'teams', label: '养护班组' },
  { key: 'reviewers', label: '验收人员' }
];

const typeNames = new Map([
  ['pruning', '修剪'], ['weeding', '除草'], ['fertilizing', '施肥'],
  ['replanting', '补植'], ['cleaning', '保洁'], ['winterizing', '越冬防护']
]);
const nextState = new Map([
  ['pending_dispatch', 'dispatched'], ['dispatched', 'in_progress'], ['in_progress', 'completed']
]);
const fixtureTime = '2026-11-28T02:30:00.000Z';
const record = (id, title, status, site, detail) => ({ id, title, status, site, detail, updatedAt: fixtureTime });
const north = '北岸口袋公园';
const east = '晨曦社区绿地';
const south = '南门林荫步道';
const fixture = {
  sites: [
    record('1', north, 'level_1', '示范北区', '公园绿地 · 4,200 m²'),
    record('2', east, 'level_2', '示范东区', '附属绿地 · 2,150 m²'),
    record('3', south, 'level_1', '示范南区', '防护绿地 · 1,380 m²')
  ],
  assets: [record('1', '古槐 A-01', 'good', north, '树龄约 115 年；围栏完好')],
  pests: [record('1', '月季蚜虫监测', 'mild', east, '记录 4 株；复查新梢')],
  irrigation: [record('1', '南段滴灌支线', 'normal', south, '覆盖 720 m²；流量读数稳定')],
  inspections: [record('1', '北岸喷灌阀门巡检', 'transfer_repair', north, '阀门接头轻微渗水，已转设施检修')],
  adoptions: [record('1', '示范认养申请 #1', 'pending', east, '绿地认养 · 1 年')],
  feedback: [record('1', '步道落叶堆积', 'in_progress', south, '南入口台阶附近')],
  reviewers: [record('41', '示范验收员 · 林工', 'active', '', ''), record('42', '示范验收员 · 周工', 'active', '', '')],
  work_orders: [
    record('demo-1001', '补植东侧空缺花带', 'pending_dispatch', east, '补植 · 东区花木班'),
    record('demo-1002', '修剪步道低垂枝条', 'dispatched', south, '修剪 · 南区巡护班'),
    record('demo-1003', '北岸入口清扫', 'in_progress', north, '保洁 · 北区养护班')
  ]
};
const teams = [
  { siteId: '1', item: record('11', '北区养护班', 'active', north, '常规绿地养护') },
  { siteId: '1', item: record('12', '北区机动班', 'active', north, '临时支援') },
  { siteId: '2', item: record('21', '东区花木班', 'active', east, '花木与地被养护') },
  { siteId: '3', item: record('31', '南区巡护班', 'active', south, '步道及行道树养护') }
];

export function createLandscapeDemo({ now = Date.now } = {}) {
  const orders = fixture.work_orders.map(item => ({ ...item }));
  const assignments = new Map([
    ['demo-1001', { siteId: '2', teamId: '21', maintenanceType: 'replanting' }],
    ['demo-1002', { siteId: '3', teamId: '31', maintenanceType: 'pruning' }],
    ['demo-1003', { siteId: '1', teamId: '11', maintenanceType: 'cleaning' }]
  ]);
  let sequence = 1003;
  const touch = () => new Date(now()).toISOString();
  const createOrder = ({ title, siteId, teamId, maintenanceType, dueAt, detail = '', reworkOfId = '' }) => {
    const site = fixture.sites.find(item => item.id === siteId);
    const team = teams.find(entry => entry.siteId === siteId && entry.item.id === teamId);
    if (!site || !team) throw new Error('请选择该场地的班组。');
    const type = typeNames.get(maintenanceType);
    const deadline = Date.parse(dueAt);
    if (!title.trim() || !type || !Number.isFinite(deadline) || deadline <= now())
      throw new Error('请填写标题和养护类型，完成时间必须晚于当前时间。');
    const formattedDeadline = new Intl.DateTimeFormat('zh-CN', {
      dateStyle: 'short', timeStyle: 'short', hour12: false
    }).format(deadline);
    const order = record(`demo-${++sequence}`, title.trim(), 'pending_dispatch', site.title,
      [type, team.item.title, `截止 ${formattedDeadline}`, detail.trim()].filter(Boolean).join(' · '));
    order.updatedAt = touch();
    order.reworkOfId = reworkOfId;
    assignments.set(order.id, { siteId, teamId, maintenanceType });
    orders.unshift(order);
    return { ...order };
  };
  return Object.freeze({
    mode: 'demo',
    async describe() {
      return { workspace: 'landscape', title: '城市园林绿化智慧养护系统',
        resources: resources.map(item => ({ ...item })) };
    },
    async list({ resource, query = '', limit = 30, offset = 0, siteId = '' }) {
      const rows = resource === 'work_orders' ? orders :
        resource === 'teams' ? teams.filter(team => team.siteId === siteId).map(team => team.item) :
          Object.hasOwn(fixture, resource) ? fixture[resource] : null;
      if (!rows) throw new Error('没有找到该演示资源。');
      if (!Number.isInteger(limit) || limit < 1 || limit > 100 || !Number.isInteger(offset) || offset < 0)
        throw new Error('列表分页参数无效。');
      const needle = query.trim().toLowerCase();
      const filtered = rows.filter(item => [item.id, item.title, item.site, item.status, item.detail,
        item.reworkOfId ?? '', item.reworkId ?? '', item.reviewNote ?? '']
        .some(value => value.toLowerCase().includes(needle)));
      return { records: filtered.slice(offset, offset + limit).map(item => ({ ...item })),
        hasMore: filtered.length > offset + limit };
    },
    async create({ resource, ...input }) {
      if (resource !== 'work_orders') throw new Error('该资源不能创建。');
      return createOrder(input);
    },
    async transition({ resource, id, status }) {
      if (resource !== 'work_orders') throw new Error('该资源不能流转。');
      const index = orders.findIndex(item => item.id === id);
      if (index < 0) throw new Error('没有找到该演示工单。');
      const order = orders[index];
      if (nextState.get(order.status) !== status || !status)
        throw new Error('不允许跳过状态或回退。');
      orders.splice(index, 1);
      const updated = { ...order, status, updatedAt: touch() };
      orders.unshift(updated);
      return { ...updated };
    },
    async review({ resource, id, reviewerId, result, note = '' }) {
      const order = resource === 'work_orders' && orders.find(item => item.id === id);
      if (!order || order.status !== 'completed' || order.acceptanceResult)
        throw new Error('只有未验收的已完工工单才能验收。');
      const reviewer = fixture.reviewers.find(item => item.id === reviewerId);
      const reviewNote = note.trim();
      if (!reviewer || !['passed', 'rejected'].includes(result) || (result === 'rejected' && !reviewNote) || reviewNote.length > 1000)
        throw new Error('请选择验收人员和结论；不通过时须填写原因。');
      Object.assign(order, { acceptanceResult: result, reviewer: reviewer.title, reviewNote,
        status: result === 'passed' ? 'accepted' : 'completed', updatedAt: touch() });
      return { ...order };
    },
    async rework({ resource, id, dueAt }) {
      const parent = resource === 'work_orders' && orders.find(item => item.id === id);
      if (!parent || parent.status !== 'completed' || parent.acceptanceResult !== 'rejected' || parent.reworkId)
        throw new Error('仅验收不通过且尚未建立返工的工单可发起返工。');
      const child = createOrder({ ...assignments.get(id), title: `返工：${parent.title}`, dueAt,
        detail: parent.reviewNote, reworkOfId: id });
      parent.reworkId = child.id;
      parent.updatedAt = touch();
      return child;
    },
    close() {}
  });
}
