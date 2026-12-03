<!-- Hand-written sample page for table ptmj_bookmark. -->
<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';

import { useAccess } from '@vben/access';

import {
  ClearOutlined,
  DeleteOutlined,
  EditOutlined,
  EyeOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
} from '@ant-design/icons-vue';
import { type FormInstance, message, Modal } from 'ant-design-vue';

import {
  type Bookmark,
  type BookmarkPayload,
  type BookmarkStats,
  type BookmarkStatsFilters,
  createBookmark,
  deleteBookmark,
  getBookmarkList,
  getBookmarkStats,
  updateBookmark,
} from '#/api/kadmin/generated/bookmark';

type TablePagination = { current?: number; pageSize?: number };

const { hasAccessByCodes } = useAccess();
const route = useRoute();
const router = useRouter();
const canCreate = computed(() => hasAccessByCodes(['system:bookmark:create', '*']));
const canUpdate = computed(() => hasAccessByCodes(['system:bookmark:update', '*']));
const canDelete = computed(() => hasAccessByCodes(['system:bookmark:delete', '*']));

const resourceTypeOptions = [
  { label: '课程', value: 'course' },
  { label: '博客', value: 'blog' },
  { label: '论文', value: 'paper' },
  { label: '工具', value: 'tool' },
  { label: '娱乐', value: 'entertainment' },
  { label: '其他', value: 'other' },
];
const resourceTypeLabels: Record<string, string> = {
  blog: '博客',
  course: '课程',
  entertainment: '娱乐',
  other: '其他',
  paper: '论文',
  tool: '工具',
};
const resourceTypeColors: Record<string, string> = {
  blog: 'purple',
  course: 'blue',
  entertainment: 'magenta',
  other: 'default',
  paper: 'cyan',
  tool: 'geekblue',
};
const statusOptions = [
  { label: '未审核', value: 0 },
  { label: '已通过', value: 1 },
  { label: '未通过', value: 2 },
  { label: '被举报', value: 3 },
];
const delFlagOptions = [
  { label: '未删除', value: 0 },
  { label: '已删除', value: 1 },
];
const recentDayOptions = [
  { label: '7 天', value: 7 },
  { label: '30 天', value: 30 },
  { label: '90 天', value: 90 },
];

const loading = ref(false);
const statsLoading = ref(false);
const listError = ref('');
const statsError = ref('');
const items = ref<Bookmark[]>([]);
const total = ref(0);
const page = ref(1);
const pageSize = ref(20);
const recentDays = ref(7);
const moreActive = ref<string[]>([]);
const refreshing = computed(() => loading.value || statsLoading.value);
const stats = ref<BookmarkStats>({
  total: 0,
  enabled: 0,
  disabled: 0,
  recentCount: 0,
  recentDays: 7,
  resourceTypes: [],
});
const maxResourceTypeCount = computed(() =>
  Math.max(1, ...stats.value.resourceTypes.map((item) => item.count)),
);

const filters = reactive({
  title: '',
  url: '',
  subject: '',
  resourceType: undefined as string | undefined,
  createBy: '',
  dateRange: [] as unknown[],
  keyword: '',
  description: '',
  coverImage: '',
  collection: '',
  status: undefined as number | undefined,
  delFlag: undefined as number | undefined,
  updateBy: '',
  updateTime: '',
  remark: '',
});

const columns = [
  { title: 'ID', dataIndex: 'id', key: 'id', width: 80, ellipsis: true },
  { title: '用户 ID', dataIndex: 'userId', key: 'userId', width: 90, ellipsis: true },
  { title: 'URL', dataIndex: 'url', key: 'url', width: 220, ellipsis: true },
  { title: '标题', dataIndex: 'title', key: 'title', width: 180, ellipsis: true },
  { title: '描述', dataIndex: 'description', key: 'description', width: 200, ellipsis: true },
  { title: '封面', dataIndex: 'coverImage', key: 'coverImage', width: 160, ellipsis: true },
  { title: '科目', dataIndex: 'subject', key: 'subject', width: 110, ellipsis: true },
  { title: '资源类型', dataIndex: 'resourceType', key: 'resourceType', width: 110 },
  { title: '集合', dataIndex: 'collection', key: 'collection', width: 120, ellipsis: true },
  { title: '状态', dataIndex: 'status', key: 'status', width: 100 },
  { title: '删除标记', dataIndex: 'delFlag', key: 'delFlag', width: 100 },
  { title: '创建人', dataIndex: 'createBy', key: 'createBy', width: 120, ellipsis: true },
  { title: '创建时间', dataIndex: 'createTime', key: 'createTime', width: 170, ellipsis: true },
  { title: '更新人', dataIndex: 'updateBy', key: 'updateBy', width: 120, ellipsis: true },
  { title: '更新时间', dataIndex: 'updateTime', key: 'updateTime', width: 170, ellipsis: true },
  { title: '备注', dataIndex: 'remark', key: 'remark', width: 180, ellipsis: true },
  { title: '操作', key: 'action', width: 120, fixed: 'right' as const },
];

const pagination = computed(() => ({
  current: page.value,
  pageSize: pageSize.value,
  pageSizeOptions: ['10', '20', '50', '100'],
  showSizeChanger: true,
  showTotal: (value: number) => `共 ${value} 条`,
  total: total.value,
}));

function resourceTypeLabel(value: string | undefined) {
  if (!value) {
    return '其他';
  }
  return resourceTypeLabels[value] ?? value;
}

function resourceTypeColor(value: string | undefined) {
  if (!value) {
    return 'default';
  }
  return resourceTypeColors[value] ?? 'blue';
}

function statusMeta(value: number | undefined) {
  switch (value) {
    case 1: {
      return { color: 'green', label: '已通过' };
    }
    case 2: {
      return { color: 'red', label: '未通过' };
    }
    case 3: {
      return { color: 'orange', label: '被举报' };
    }
    default: {
      return { color: 'blue', label: '未审核' };
    }
  }
}

function typeBarWidth(count: number) {
  return `${Math.max(4, Math.round((count / maxResourceTypeCount.value) * 100))}%`;
}

function dateRangeValue() {
  const value = filters.dateRange as string[];
  return {
    createTimeStart: value[0] || undefined,
    createTimeEnd: value[1] || undefined,
  };
}

function buildListFilters() {
  return {
    page: page.value,
    pageSize: pageSize.value,
    title: filters.title.trim() || undefined,
    url: filters.url.trim() || undefined,
    subject: filters.subject.trim() || undefined,
    resourceType: filters.resourceType || undefined,
    createBy: filters.createBy.trim() || undefined,
    ...dateRangeValue(),
    keyword: filters.keyword.trim() || undefined,
    description: filters.description.trim() || undefined,
    coverImage: filters.coverImage.trim() || undefined,
    collection: filters.collection.trim() || undefined,
    status: filters.status,
    delFlag: filters.delFlag,
    updateBy: filters.updateBy.trim() || undefined,
    updateTime: filters.updateTime.trim() || undefined,
    remark: filters.remark.trim() || undefined,
  };
}

function buildStatsFilters(): BookmarkStatsFilters {
  const { page: _page, pageSize: _pageSize, ...rest } = buildListFilters();
  return rest;
}

const queryFields = [
  'title',
  'url',
  'subject',
  'resourceType',
  'createBy',
  'createTimeStart',
  'createTimeEnd',
  'keyword',
  'description',
  'coverImage',
  'collection',
  'status',
  'delFlag',
  'updateBy',
  'updateTime',
  'remark',
] as const;

function buildQuery() {
  const source = buildListFilters();
  const query: Record<string, string> = {};
  for (const key of queryFields) {
    const value = source[key];
    if (value !== undefined && value !== '') {
      query[key] = String(value);
    }
  }
  if (page.value > 1) {
    query.page = String(page.value);
  }
  if (pageSize.value !== 20) {
    query.pageSize = String(pageSize.value);
  }
  if (recentDays.value !== 7) {
    query.recentDays = String(recentDays.value);
  }
  return query;
}

function normalizeQuery(source: Record<string, unknown>) {
  const result: Record<string, string> = {};
  for (const [key, value] of Object.entries(source)) {
    if (typeof value === 'string' && value !== '') result[key] = value;
  }
  return result;
}

function sameQuery(a: Record<string, string>, b: Record<string, string>) {
  const keys = Object.keys(a).sort();
  const otherKeys = Object.keys(b).sort();
  return (
    keys.join(',') === otherKeys.join(',') &&
    keys.every((key) => a[key] === b[key])
  );
}

/**
 * 筛选条件同步到地址栏。路由以 path 作为标签页 key，query 变化不会重挂载
 * 组件，也不会新增标签页，因此调用方需要主动拉取数据。
 */
function syncQuery() {
  const query = buildQuery();
  if (!sameQuery(query, normalizeQuery(route.query))) {
    void router.replace({ query });
  }
}

function queryString(key: string) {
  const value = route.query[key];
  return typeof value === 'string' && value !== '' ? value : undefined;
}

function queryNumber(key: string, allowed: number[]) {
  const value = Number(queryString(key));
  return allowed.includes(value) ? value : undefined;
}

function initFromQuery() {
  filters.title = queryString('title') ?? '';
  filters.url = queryString('url') ?? '';
  filters.subject = queryString('subject') ?? '';
  filters.resourceType = queryString('resourceType');
  filters.createBy = queryString('createBy') ?? '';
  filters.keyword = queryString('keyword') ?? '';
  filters.description = queryString('description') ?? '';
  filters.coverImage = queryString('coverImage') ?? '';
  filters.collection = queryString('collection') ?? '';
  filters.status = queryNumber('status', [0, 1, 2, 3]);
  filters.delFlag = queryNumber('delFlag', [0, 1]);
  filters.updateBy = queryString('updateBy') ?? '';
  filters.updateTime = queryString('updateTime') ?? '';
  filters.remark = queryString('remark') ?? '';
  const start = queryString('createTimeStart');
  const end = queryString('createTimeEnd');
  filters.dateRange = start && end ? [start, end] : [];
  const pageValue = Number(queryString('page'));
  page.value = Number.isInteger(pageValue) && pageValue > 0 ? pageValue : 1;
  pageSize.value = queryNumber('pageSize', [10, 20, 50, 100]) ?? 20;
  recentDays.value = queryNumber('recentDays', [7, 30, 90]) ?? 7;
  const secondaryActive = [
    filters.keyword,
    filters.description,
    filters.coverImage,
    filters.collection,
    filters.updateBy,
    filters.updateTime,
    filters.remark,
  ].some((value) => value !== '');
  if (secondaryActive || filters.status !== undefined || filters.delFlag !== undefined) {
    moreActive.value = ['more'];
  }
}

async function fetchList() {
  loading.value = true;
  listError.value = '';
  try {
    const result = await getBookmarkList(buildListFilters());
    items.value = result.items;
    total.value = result.total;
  } catch (error) {
    listError.value = error instanceof Error ? error.message : '加载失败';
  } finally {
    loading.value = false;
  }
}

async function fetchStats() {
  statsLoading.value = true;
  statsError.value = '';
  try {
    stats.value = await getBookmarkStats({
      ...buildStatsFilters(),
      recentDays: recentDays.value,
    });
  } catch (error) {
    statsError.value = error instanceof Error ? error.message : '统计加载失败';
  } finally {
    statsLoading.value = false;
  }
}

function refreshAll() {
  void fetchList();
  void fetchStats();
}

function search() {
  page.value = 1;
  syncQuery();
  refreshAll();
}

function resetSearch() {
  filters.title = '';
  filters.url = '';
  filters.subject = '';
  filters.resourceType = undefined;
  filters.createBy = '';
  filters.dateRange = [];
  filters.keyword = '';
  filters.description = '';
  filters.coverImage = '';
  filters.collection = '';
  filters.status = undefined;
  filters.delFlag = undefined;
  filters.updateBy = '';
  filters.updateTime = '';
  filters.remark = '';
  recentDays.value = 7;
  moreActive.value = [];
  search();
}

function handleTableChange(paginationValue: TablePagination) {
  page.value = paginationValue.current ?? 1;
  pageSize.value = paginationValue.pageSize ?? 20;
  syncQuery();
  void fetchList();
}

function handleRecentDaysChange() {
  syncQuery();
  void fetchStats();
}

const detailOpen = ref(false);
const detailRecord = ref<Bookmark | null>(null);

function openDetail(record: Bookmark) {
  detailRecord.value = record;
  detailOpen.value = true;
}

const modalOpen = ref(false);
const submitting = ref(false);
const editingId = ref<null | number>(null);
const formRef = ref<FormInstance>();
const dirty = ref(false);

const formState = reactive<Record<string, any>>({
  userId: undefined,
  url: '',
  title: '',
  description: '',
  coverImage: '',
  subject: '',
  resourceType: 'other',
  collection: '',
  status: 0,
  delFlag: 0,
  createBy: '',
  createTime: '',
  updateBy: '',
  updateTime: '',
  remark: '',
});

const rules: Record<string, unknown> = {
  userId: [{ required: true, message: '请输入用户 ID', trigger: 'blur' }],
  url: [{ required: true, message: '请输入 URL', trigger: 'blur' }],
  title: [{ required: true, message: '请输入标题', trigger: 'blur' }],
};

function openCreate() {
  editingId.value = null;
  dirty.value = false;
  formState.userId = undefined;
  formState.url = '';
  formState.title = '';
  formState.description = '';
  formState.coverImage = '';
  formState.subject = '';
  formState.resourceType = 'other';
  formState.collection = '';
  formState.status = 0;
  formState.delFlag = 0;
  formState.createBy = '';
  formState.createTime = '';
  formState.updateBy = '';
  formState.updateTime = '';
  formState.remark = '';
  modalOpen.value = true;
}

async function openEdit(record: Bookmark) {
  editingId.value = record.id;
  dirty.value = false;
  formState.userId = record.userId;
  formState.url = record.url;
  formState.title = record.title;
  formState.description = record.description;
  formState.coverImage = record.coverImage;
  formState.subject = record.subject;
  formState.resourceType = record.resourceType || 'other';
  formState.collection = record.collection;
  formState.status = record.status;
  formState.delFlag = record.delFlag;
  formState.createBy = record.createBy;
  formState.createTime = record.createTime;
  formState.updateBy = record.updateBy;
  formState.updateTime = record.updateTime;
  formState.remark = record.remark;
  modalOpen.value = true;
}

function requestClose() {
  if (!dirty.value) {
    modalOpen.value = false;
    return;
  }
  Modal.confirm({
    title: '放弃修改？',
    content: '当前表单有未保存的修改。',
    okText: '放弃',
    okType: 'danger',
    cancelText: '继续编辑',
    onOk: () => {
      dirty.value = false;
      modalOpen.value = false;
    },
  });
}

function markDirty() {
  if (modalOpen.value) {
    dirty.value = true;
  }
}

async function submit() {
  try {
    await formRef.value?.validate();
  } catch {
    return;
  }
  submitting.value = true;
  try {
    const payload = {
      userId: formState.userId,
      url: formState.url,
      title: formState.title,
      description: formState.description,
      coverImage: formState.coverImage,
      subject: formState.subject,
      resourceType: formState.resourceType,
      collection: formState.collection,
      status: formState.status ?? 0,
      delFlag: formState.delFlag ?? 0,
      createBy: formState.createBy,
      createTime: formState.createTime,
      updateBy: formState.updateBy,
      updateTime: formState.updateTime,
      remark: formState.remark,
    } as BookmarkPayload;
    if (editingId.value === null) {
      await createBookmark(payload);
      message.success('新增成功');
    } else {
      await updateBookmark(editingId.value, payload);
      message.success('修改成功');
    }
    modalOpen.value = false;
    dirty.value = false;
    refreshAll();
  } catch (error) {
    message.error(error instanceof Error ? error.message : '提交失败');
  } finally {
    submitting.value = false;
  }
}

async function remove(record: Bookmark) {
  try {
    await deleteBookmark(record.id);
    message.success('删除成功');
    refreshAll();
  } catch (error) {
    message.error(error instanceof Error ? error.message : '删除失败');
  }
}

onMounted(() => {
  initFromQuery();
  refreshAll();
});
</script>

<template>
  <div class="page-stack">
    <section class="page-heading">
      <div>
        <h1>书签</h1>
        <p>手写样板页 · 表 ptmj_bookmark · 统计按当前筛选聚合</p>
      </div>
      <a-space wrap>
        <a-button :loading="refreshing" @click="refreshAll">
          <ReloadOutlined />
          刷新
        </a-button>
        <a-button v-if="canCreate" type="primary" @click="openCreate">
          <PlusOutlined />
          新增
        </a-button>
      </a-space>
    </section>

    <section class="panel">
      <a-form :model="filters" layout="inline" class="search-form">
        <a-form-item label="标题">
          <a-input
            v-model:value="filters.title"
            allow-clear
            class="control-md"
            placeholder="标题关键词"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="URL">
          <a-input
            v-model:value="filters.url"
            allow-clear
            class="control-url"
            placeholder="URL 关键词"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="科目">
          <a-input
            v-model:value="filters.subject"
            allow-clear
            class="control-sm"
            placeholder="科目"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="资源类型">
          <a-select
            v-model:value="filters.resourceType"
            allow-clear
            class="control-sm"
            :options="resourceTypeOptions"
            placeholder="全部"
          />
        </a-form-item>
        <a-form-item label="创建人">
          <a-input
            v-model:value="filters.createBy"
            allow-clear
            class="control-sm"
            placeholder="创建人"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="创建时间">
          <a-range-picker
            v-model:value="filters.dateRange"
            class="control-lg"
            value-format="YYYY-MM-DD"
          />
        </a-form-item>
        <a-form-item>
          <a-space wrap>
            <a-button type="primary" @click="search"><SearchOutlined />查询</a-button>
            <a-button @click="resetSearch"><ClearOutlined />重置</a-button>
          </a-space>
        </a-form-item>
      </a-form>

      <a-collapse v-model:active-key="moreActive" ghost class="more-filters">
        <a-collapse-panel key="more" header="更多筛选">
          <a-form :model="filters" layout="inline" class="search-form">
            <a-form-item label="关键词">
              <a-input
                v-model:value="filters.keyword"
                allow-clear
                class="control-md"
                placeholder="全字段关键词"
                @press-enter="search"
              />
            </a-form-item>
            <a-form-item label="描述">
              <a-input
                v-model:value="filters.description"
                allow-clear
                class="control-md"
                placeholder="描述关键词"
                @press-enter="search"
              />
            </a-form-item>
            <a-form-item label="封面">
              <a-input
                v-model:value="filters.coverImage"
                allow-clear
                class="control-md"
                placeholder="封面链接关键词"
                @press-enter="search"
              />
            </a-form-item>
            <a-form-item label="集合">
              <a-input
                v-model:value="filters.collection"
                allow-clear
                class="control-md"
                placeholder="集合名称"
                @press-enter="search"
              />
            </a-form-item>
            <a-form-item label="状态">
              <a-select
                v-model:value="filters.status"
                allow-clear
                class="control-sm"
                :options="statusOptions"
                placeholder="全部"
              />
            </a-form-item>
            <a-form-item label="删除标记">
              <a-select
                v-model:value="filters.delFlag"
                allow-clear
                class="control-sm"
                :options="delFlagOptions"
                placeholder="全部"
              />
            </a-form-item>
            <a-form-item label="更新人">
              <a-input
                v-model:value="filters.updateBy"
                allow-clear
                class="control-md"
                placeholder="更新人"
                @press-enter="search"
              />
            </a-form-item>
            <a-form-item label="更新时间">
              <a-input
                v-model:value="filters.updateTime"
                allow-clear
                class="control-md"
                placeholder="更新时间关键词"
                @press-enter="search"
              />
            </a-form-item>
            <a-form-item label="备注">
              <a-input
                v-model:value="filters.remark"
                allow-clear
                class="control-md"
                placeholder="备注关键词"
                @press-enter="search"
              />
            </a-form-item>
          </a-form>
        </a-collapse-panel>
      </a-collapse>
    </section>

    <a-alert
      v-if="listError"
      class="form-alert"
      type="error"
      show-icon
      closable
      :message="listError"
      @close="listError = ''"
    />

    <section class="panel stats-panel">
      <div class="stats-head">
        <div>
          <h2>统计概览</h2>
          <p>启用 = 审核通过且未删除，其余计为停用；数据随当前筛选条件变化。</p>
        </div>
        <a-space>
          <span class="muted-text">最近新增</span>
          <a-select
            v-model:value="recentDays"
            class="recent-select"
            :options="recentDayOptions"
            @change="handleRecentDaysChange"
          />
        </a-space>
      </div>
      <a-alert
        v-if="statsError"
        class="stats-alert"
        type="warning"
        show-icon
        closable
        :message="statsError"
        @close="statsError = ''"
      />
      <a-spin :spinning="statsLoading">
        <div class="stats-grid">
          <div class="stat-box stat-card">
            <span>总数</span>
            <strong>{{ stats.total }}</strong>
          </div>
          <div class="stat-box stat-card enabled">
            <span>启用</span>
            <strong>{{ stats.enabled }}</strong>
          </div>
          <div class="stat-box stat-card disabled">
            <span>停用</span>
            <strong>{{ stats.disabled }}</strong>
          </div>
          <div class="stat-box stat-card recent">
            <span>最近 {{ stats.recentDays }} 天新增</span>
            <strong>{{ stats.recentCount }}</strong>
          </div>
        </div>
        <div class="distribution">
          <div class="distribution-head">
            <strong>资源类型分布</strong>
            <span class="muted-text">按当前筛选聚合</span>
          </div>
          <div v-if="stats.resourceTypes.length > 0" class="distribution-grid">
            <div
              v-for="item in stats.resourceTypes"
              :key="item.resourceType"
              class="distribution-row"
            >
              <span class="distribution-label">{{ resourceTypeLabel(item.resourceType) }}</span>
              <div class="distribution-bar">
                <span :style="{ width: typeBarWidth(item.count) }"></span>
              </div>
              <span class="distribution-count">{{ item.count }}</span>
            </div>
          </div>
          <span v-else class="muted-text">暂无分布数据</span>
        </div>
      </a-spin>
    </section>

    <section class="panel">
      <div class="table-toolbar">
        <a-tag color="blue">共 {{ total }} 条</a-tag>
      </div>
      <a-table
        row-key="id"
        class="compact-user-table"
        size="small"
        :columns="columns"
        :data-source="items"
        :loading="loading"
        :pagination="pagination"
        :scroll="{ x: 2260 }"
        @change="handleTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'id'">
            <span class="cell-ellipsis" :title="String(record.id ?? '-')">
              {{ record.id ?? '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'userId'">
            <span class="cell-ellipsis" :title="String(record.userId ?? '-')">
              {{ record.userId ?? '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'url'">
            <a
              v-if="record.url"
              class="table-link"
              :href="record.url"
              target="_blank"
              rel="noopener noreferrer"
              :title="record.url"
            >
              {{ record.url }}
            </a>
            <span v-else>-</span>
          </template>
          <template v-else-if="column.key === 'title'">
            <span class="cell-ellipsis" :title="record.title || '-'">
              {{ record.title || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'description'">
            <span class="cell-ellipsis" :title="record.description || '-'">
              {{ record.description || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'coverImage'">
            <span class="cell-ellipsis" :title="record.coverImage || '-'">
              {{ record.coverImage || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'subject'">
            <span class="cell-ellipsis" :title="record.subject || '-'">
              {{ record.subject || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'resourceType'">
            <a-tag :color="resourceTypeColor(record.resourceType)">
              {{ resourceTypeLabel(record.resourceType) }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'collection'">
            <span class="cell-ellipsis" :title="record.collection || '-'">
              {{ record.collection || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusMeta(record.status).color">
              {{ statusMeta(record.status).label }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'delFlag'">
            <a-tag :color="record.delFlag === 1 ? 'red' : 'green'">
              {{ record.delFlag === 1 ? '已删除' : '未删除' }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'createBy'">
            <span class="cell-ellipsis" :title="record.createBy || '-'">
              {{ record.createBy || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'createTime'">
            <span class="cell-ellipsis" :title="record.createTime || '-'">
              {{ record.createTime || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'updateBy'">
            <span class="cell-ellipsis" :title="record.updateBy || '-'">
              {{ record.updateBy || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'updateTime'">
            <span class="cell-ellipsis" :title="record.updateTime || '-'">
              {{ record.updateTime || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'remark'">
            <span class="cell-ellipsis" :title="record.remark || '-'">
              {{ record.remark || '-' }}
            </span>
          </template>
          <template v-else-if="column.key === 'action'">
            <a-space :size="2">
              <a-tooltip title="查看">
                <a-button type="text" shape="circle" @click="openDetail(record)">
                  <EyeOutlined />
                </a-button>
              </a-tooltip>
              <a-tooltip v-if="canUpdate" title="编辑">
                <a-button type="text" shape="circle" @click="openEdit(record)">
                  <EditOutlined />
                </a-button>
              </a-tooltip>
              <a-popconfirm
                v-if="canDelete"
                title="确认删除该记录？"
                @confirm="remove(record)"
              >
                <a-tooltip title="删除">
                  <a-button type="text" shape="circle" danger>
                    <DeleteOutlined />
                  </a-button>
                </a-tooltip>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </section>

    <a-drawer
      :open="detailOpen"
      title="书签详情"
      width="520"
      @close="detailOpen = false"
    >
      <a-descriptions
        v-if="detailRecord"
        :column="1"
        bordered
        size="small"
        :label-style="{ width: '96px' }"
      >
        <a-descriptions-item label="ID">{{ detailRecord.id }}</a-descriptions-item>
        <a-descriptions-item label="用户 ID">{{ detailRecord.userId }}</a-descriptions-item>
        <a-descriptions-item label="标题">{{ detailRecord.title || '-' }}</a-descriptions-item>
        <a-descriptions-item label="URL">
          <a
            v-if="detailRecord.url"
            class="table-link"
            :href="detailRecord.url"
            target="_blank"
            rel="noopener noreferrer"
          >
            {{ detailRecord.url }}
          </a>
          <span v-else>-</span>
        </a-descriptions-item>
        <a-descriptions-item label="描述">
          <span class="detail-text">{{ detailRecord.description || '-' }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="封面">
          <span class="detail-text">{{ detailRecord.coverImage || '-' }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="科目">{{ detailRecord.subject || '-' }}</a-descriptions-item>
        <a-descriptions-item label="资源类型">
          {{ resourceTypeLabel(detailRecord.resourceType) }}
        </a-descriptions-item>
        <a-descriptions-item label="集合">{{ detailRecord.collection || '-' }}</a-descriptions-item>
        <a-descriptions-item label="状态">
          <a-tag :color="statusMeta(detailRecord.status).color">
            {{ statusMeta(detailRecord.status).label }}
          </a-tag>
        </a-descriptions-item>
        <a-descriptions-item label="删除标记">
          <a-tag :color="detailRecord.delFlag === 1 ? 'red' : 'green'">
            {{ detailRecord.delFlag === 1 ? '已删除' : '未删除' }}
          </a-tag>
        </a-descriptions-item>
        <a-descriptions-item label="创建人">{{ detailRecord.createBy || '-' }}</a-descriptions-item>
        <a-descriptions-item label="创建时间">{{ detailRecord.createTime || '-' }}</a-descriptions-item>
        <a-descriptions-item label="更新人">{{ detailRecord.updateBy || '-' }}</a-descriptions-item>
        <a-descriptions-item label="更新时间">{{ detailRecord.updateTime || '-' }}</a-descriptions-item>
        <a-descriptions-item label="备注">
          <span class="detail-text">{{ detailRecord.remark || '-' }}</span>
        </a-descriptions-item>
      </a-descriptions>
    </a-drawer>

    <a-modal
      :open="modalOpen"
      :title="editingId ? '编辑书签' : '新增书签'"
      :confirm-loading="submitting"
      :mask-closable="false"
      :destroy-on-close="true"
      width="560px"
      @ok="submit"
      @cancel="requestClose"
    >
      <a-form ref="formRef" :model="formState" :rules="rules" layout="vertical">
        <a-form-item name="userId" label="用户 ID">
          <a-input-number
            v-model:value="formState.userId"
            style="width: 100%"
            :min="1"
            placeholder="请输入用户 ID"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="url" label="URL">
          <a-textarea
            v-model:value="formState.url"
            :rows="2"
            placeholder="请输入 URL"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="title" label="标题">
          <a-textarea
            v-model:value="formState.title"
            :rows="2"
            placeholder="请输入标题"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="description" label="描述">
          <a-textarea
            v-model:value="formState.description"
            :rows="3"
            placeholder="请输入描述"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="coverImage" label="封面链接">
          <a-textarea
            v-model:value="formState.coverImage"
            :rows="2"
            placeholder="请输入封面图片链接"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="subject" label="科目">
          <a-input
            v-model:value="formState.subject"
            placeholder="请输入科目"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="resourceType" label="资源类型">
          <a-select
            v-model:value="formState.resourceType"
            :options="resourceTypeOptions"
            placeholder="请选择资源类型"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="collection" label="集合">
          <a-input
            v-model:value="formState.collection"
            placeholder="请输入集合名称"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="status" label="状态">
          <a-select
            v-model:value="formState.status"
            :options="statusOptions"
            placeholder="请选择状态"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="delFlag" label="删除标记">
          <a-select
            v-model:value="formState.delFlag"
            :options="delFlagOptions"
            placeholder="请选择删除标记"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="createBy" label="创建人">
          <a-input
            v-model:value="formState.createBy"
            placeholder="请输入创建人"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="createTime" label="创建时间">
          <a-date-picker
            v-model:value="formState.createTime"
            show-time
            value-format="YYYY-MM-DD HH:mm:ss"
            style="width: 100%"
            placeholder="请选择创建时间"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="updateBy" label="更新人">
          <a-input
            v-model:value="formState.updateBy"
            placeholder="请输入更新人"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="updateTime" label="更新时间">
          <a-date-picker
            v-model:value="formState.updateTime"
            show-time
            value-format="YYYY-MM-DD HH:mm:ss"
            style="width: 100%"
            placeholder="请选择更新时间"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="remark" label="备注">
          <a-textarea
            v-model:value="formState.remark"
            :rows="3"
            placeholder="请输入备注"
            @change="markDirty"
          />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<style scoped>
.control-sm {
  width: 130px;
}

.control-url {
  width: 210px;
}

.more-filters {
  margin-top: 4px;
}

.more-filters :deep(.ant-collapse-header) {
  padding: 8px 0;
}

.more-filters :deep(.ant-collapse-content-box) {
  padding: 4px 0 0;
}

.stats-panel {
  display: grid;
  gap: 12px;
}

.stats-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.stats-head h2 {
  margin: 0;
  font-size: 16px;
  line-height: 1.4;
}

.stats-head p {
  margin: 4px 0 0;
  color: var(--kadmin-muted);
  font-size: 12px;
}

.recent-select {
  width: 96px;
}

.stats-alert {
  margin-top: 0;
}

.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 12px;
}

.stat-card strong {
  font-variant-numeric: tabular-nums;
}

.stat-card.enabled strong {
  color: #389e0d;
}

.stat-card.disabled strong {
  color: #d46b08;
}

.stat-card.recent strong {
  color: #1677ff;
}

.distribution {
  display: grid;
  gap: 8px;
}

.distribution-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
}

.distribution-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 8px 20px;
}

.distribution-row {
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr) 36px;
  align-items: center;
  gap: 8px;
  font-size: 12px;
}

.distribution-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.distribution-bar {
  height: 6px;
  overflow: hidden;
  background: var(--kadmin-soft-bg);
  border-radius: 3px;
}

.distribution-bar span {
  display: block;
  height: 100%;
  background: hsl(var(--primary));
  border-radius: 3px;
}

.distribution-count {
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.muted-text {
  color: var(--kadmin-muted);
  font-size: 12px;
}

.cell-ellipsis {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.table-link {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  vertical-align: bottom;
  white-space: nowrap;
}

.detail-text {
  word-break: break-all;
  white-space: pre-wrap;
}
</style>
