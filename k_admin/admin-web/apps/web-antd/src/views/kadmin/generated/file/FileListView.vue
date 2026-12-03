<!--
  试卷文件管理（R2 手写列表页）。

  - 独立搜索栏按业务排布，支持文件 ID 精确检索、上传用户（ID/用户名）、类型、格式、
    学校、科目、年份、状态与创建时间范围；筛选条件同步到 URL query。
  - 列表列只保留管理需要的字段，操作列提供预览、编辑、删除；后端生成器 CRUD 端点不变。
  - 预览复用共享 FilePreview 组件，支持 PDF / 图片 / 文本并按需加载。
-->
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
  createFile,
  deleteFile,
  type File,
  type FileFilters,
  type FilePayload,
  getFileList,
  updateFile,
} from '#/api/kadmin/generated/file';

import FilePreview from '../../components/FilePreview.vue';

type TablePagination = { current?: number; pageSize?: number };
type SortOrder = 'asc' | 'desc';

const FILE_TYPE_OPTIONS = [
  { label: '期末', value: 1 },
  { label: '期中', value: 2 },
  { label: '资料', value: 3 },
  { label: '补考', value: 4 },
  { label: '其他学校', value: 5 },
];

const FILE_FORMAT_OPTIONS = [
  'pdf',
  'doc',
  'docx',
  'ppt',
  'pptx',
  'txt',
  'md',
  'jpg',
  'jpeg',
  'png',
  'webp',
].map((value) => ({ label: value, value }));

const STATUS_OPTIONS = [
  { label: '待审核', value: 'pending' },
  { label: '已通过', value: 'approved' },
  { label: '已拒绝', value: 'rejected' },
  { label: '已下架', value: 'offline' },
];

const SORTABLE_KEYS = ['fileId', 'fileName', 'fileSize', 'fileYear', 'createTime'];

const route = useRoute();
const router = useRouter();

const { hasAccessByCodes } = useAccess();
const canCreate = computed(() => hasAccessByCodes(['system:file:create', '*']));
const canUpdate = computed(() => hasAccessByCodes(['system:file:update', '*']));
const canDelete = computed(() => hasAccessByCodes(['system:file:delete', '*']));

const loading = ref(false);
const errorText = ref('');
const items = ref<File[]>([]);
const total = ref(0);
const page = ref(1);
const pageSize = ref(20);
const sortBy = ref('fileId');
const sortOrder = ref<SortOrder>('desc');

const filters = reactive<{
  fileFormat: string;
  fileId: string;
  fileName: string;
  fileType?: number;
  range?: [string, string];
  school: string;
  status?: string;
  subject: string;
  user: string;
  year?: number;
}>({
  fileId: '',
  fileName: '',
  user: '',
  fileType: undefined,
  fileFormat: '',
  status: undefined,
  school: '',
  subject: '',
  year: undefined,
  range: undefined,
});

function fileTypeText(value?: number) {
  return FILE_TYPE_OPTIONS.find((option) => option.value === value)?.label ?? '-';
}

function fileTypeColor(value?: number) {
  const colors = ['', 'blue', 'cyan', 'geekblue', 'purple', 'orange'];
  return colors[value ?? 0] || 'default';
}

function statusMeta(record: File) {
  if (record.delFlag === 1) return { color: 'default', text: '已下架' };
  switch (record.fileStatus) {
    case 0: return { color: 'gold', text: '待审核' };
    case 1: return { color: 'success', text: '已通过' };
    case 2: return { color: 'error', text: '已拒绝' };
    case 3: return { color: 'volcano', text: '被举报' };
    default: return { color: 'default', text: '-' };
  }
}

function formatSize(size?: number) {
  if (!size) return '-';
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(0)} KB`;
  return `${(size / 1024 / 1024).toFixed(1)} MB`;
}

function queryText(value: unknown) {
  if (typeof value === 'string') return value;
  if (Array.isArray(value)) return String(value[0] ?? '');
  return '';
}

function positiveInt(value: string, fallback: number) {
  const parsed = Number.parseInt(value, 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : fallback;
}

function readQuery() {
  const query = route.query;
  filters.fileId = queryText(query.fileId);
  filters.fileName = queryText(query.fileName);
  filters.user = queryText(query.user);
  filters.fileFormat = queryText(query.fileFormat);
  filters.school = queryText(query.school);
  filters.subject = queryText(query.subject);
  filters.status = undefined;
  filters.fileType = undefined;
  filters.year = undefined;
  filters.range = undefined;

  const status = queryText(query.status);
  if (STATUS_OPTIONS.some((option) => option.value === status)) {
    filters.status = status;
  }
  const fileType = Number.parseInt(queryText(query.fileType), 10);
  if (Number.isFinite(fileType) && fileType > 0) filters.fileType = fileType;
  const year = Number.parseInt(queryText(query.year), 10);
  if (Number.isFinite(year) && year > 0) filters.year = year;
  const start = queryText(query.createdStart);
  const end = queryText(query.createdEnd);
  if (start && end) filters.range = [start, end];

  page.value = positiveInt(queryText(query.page), 1);
  pageSize.value = positiveInt(queryText(query.pageSize), 20);
  const requestedSort = queryText(query.sortBy);
  sortBy.value = SORTABLE_KEYS.includes(requestedSort) ? requestedSort : 'fileId';
  sortOrder.value = queryText(query.sortOrder) === 'asc' ? 'asc' : 'desc';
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
  const query: Record<string, string> = {};
  const textFields: Record<string, string> = {
    fileId: filters.fileId,
    fileName: filters.fileName,
    user: filters.user,
    fileFormat: filters.fileFormat,
    school: filters.school,
    subject: filters.subject,
    status: filters.status ?? '',
  };
  Object.entries(textFields).forEach(([key, value]) => {
    if (value) query[key] = value;
  });
  if (filters.fileType) query.fileType = String(filters.fileType);
  if (filters.year) query.year = String(filters.year);
  if (filters.range?.[0]) query.createdStart = filters.range[0];
  if (filters.range?.[1]) query.createdEnd = filters.range[1];
  if (page.value > 1) query.page = String(page.value);
  if (pageSize.value !== 20) query.pageSize = String(pageSize.value);
  if (sortBy.value !== 'fileId' || sortOrder.value !== 'desc') {
    query.sortBy = sortBy.value;
    query.sortOrder = sortOrder.value;
  }
  if (!sameQuery(query, normalizeQuery(route.query))) {
    void router.replace({ query });
  }
}

function buildListFilters(): FileFilters {
  const result: FileFilters = {
    page: page.value,
    pageSize: pageSize.value,
    sortBy: sortBy.value,
    sortOrder: sortOrder.value,
  };
  const fileId = Number.parseInt(filters.fileId, 10);
  if (filters.fileId && Number.isFinite(fileId) && fileId > 0) result.fileId = fileId;
  if (filters.fileName) result.fileName = filters.fileName;
  if (filters.user) result.user = filters.user;
  if (filters.fileType) result.fileType = filters.fileType;
  if (filters.fileFormat) result.fileFormat = filters.fileFormat;
  if (filters.school) result.fileSchool = filters.school;
  if (filters.subject) result.fileSubject = filters.subject;
  if (filters.year) result.fileYear = filters.year;
  if (filters.status === 'pending') result.fileStatus = 0;
  if (filters.status === 'approved') result.fileStatus = 1;
  if (filters.status === 'rejected') result.fileStatus = 2;
  if (filters.status === 'offline') result.delFlag = 1;
  if (filters.range?.[0]) result.createTimeStart = filters.range[0];
  if (filters.range?.[1]) result.createTimeEnd = filters.range[1];
  return result;
}

async function fetchList() {
  loading.value = true;
  errorText.value = '';
  try {
    const result = await getFileList(buildListFilters());
    items.value = result.items;
    total.value = result.total;
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : '加载失败';
  } finally {
    loading.value = false;
  }
}

function search() {
  if (filters.fileId.trim() && !/^\d+$/.test(filters.fileId.trim())) {
    message.warning('文件 ID 必须是数字');
    return;
  }
  page.value = 1;
  syncQuery();
  void fetchList();
}

function resetSearch() {
  filters.fileId = '';
  filters.fileName = '';
  filters.user = '';
  filters.fileType = undefined;
  filters.fileFormat = '';
  filters.status = undefined;
  filters.school = '';
  filters.subject = '';
  filters.year = undefined;
  filters.range = undefined;
  page.value = 1;
  sortBy.value = 'fileId';
  sortOrder.value = 'desc';
  syncQuery();
  void fetchList();
}

const columns = computed(() =>
  [
    {
      title: 'ID',
      dataIndex: 'fileId',
      key: 'fileId',
      width: 90,
      sorter: true,
      sortOrder: sortBy.value === 'fileId' ? (sortOrder.value === 'asc' ? 'ascend' : 'descend') : null,
    },
    {
      title: '文件名',
      dataIndex: 'fileName',
      key: 'fileName',
      width: 220,
      ellipsis: true,
      sorter: true,
      sortOrder: sortBy.value === 'fileName' ? (sortOrder.value === 'asc' ? 'ascend' : 'descend') : null,
    },
    { title: '上传用户', key: 'user', width: 150 },
    { title: '类型', key: 'fileType', width: 96 },
    { title: '学校 / 科目', key: 'schoolSubject', width: 190, ellipsis: true },
    {
      title: '年份',
      dataIndex: 'fileYear',
      key: 'fileYear',
      width: 90,
      sorter: true,
      sortOrder: sortBy.value === 'fileYear' ? (sortOrder.value === 'asc' ? 'ascend' : 'descend') : null,
    },
    {
      title: '大小',
      dataIndex: 'fileSize',
      key: 'fileSize',
      width: 100,
      sorter: true,
      sortOrder: sortBy.value === 'fileSize' ? (sortOrder.value === 'asc' ? 'ascend' : 'descend') : null,
    },
    { title: '状态', key: 'fileStatus', width: 100 },
    {
      title: '上传时间',
      dataIndex: 'createTime',
      key: 'createTime',
      width: 170,
      sorter: true,
      sortOrder: sortBy.value === 'createTime' ? (sortOrder.value === 'asc' ? 'ascend' : 'descend') : null,
    },
    { title: '操作', key: 'action', width: 150, fixed: 'right' as const },
  ]);

const pagination = computed(() => ({
  current: page.value,
  pageSize: pageSize.value,
  pageSizeOptions: ['10', '20', '50', '100'],
  showSizeChanger: true,
  showTotal: (value: number) => `共 ${value} 条`,
  total: total.value,
}));

type SortEvent =
  | Array<{
      columnKey?: string;
      field?: string;
      order?: 'ascend' | 'descend' | null;
    }>
  | undefined
  | {
      columnKey?: string;
      field?: string;
      order?: 'ascend' | 'descend' | null;
    };

function handleTableChange(
  paginationValue: TablePagination,
  _tableFilters: unknown,
  sorter: SortEvent,
) {
  const nextPage = paginationValue.current ?? 1;
  const nextPageSize = paginationValue.pageSize ?? 20;
  const single = Array.isArray(sorter) ? sorter[0] : sorter;
  const columnKey = String(single?.columnKey ?? single?.field ?? '');
  let nextSortBy = 'fileId';
  let nextSortOrder: SortOrder = 'desc';
  if (single?.order && SORTABLE_KEYS.includes(columnKey)) {
    nextSortBy = columnKey;
    nextSortOrder = single.order === 'ascend' ? 'asc' : 'desc';
  }
  // 受控 sortOrder 回写会让 antd 再发一次 change，参数没变时不重复请求。
  if (
    nextPage === page.value &&
    nextPageSize === pageSize.value &&
    nextSortBy === sortBy.value &&
    nextSortOrder === sortOrder.value
  ) {
    return;
  }
  page.value = nextPage;
  pageSize.value = nextPageSize;
  sortBy.value = nextSortBy;
  sortOrder.value = nextSortOrder;
  syncQuery();
  void fetchList();
}

const previewOpen = ref(false);
const previewRecord = ref<File>();

function openPreview(record: File) {
  previewRecord.value = record;
  previewOpen.value = true;
}

const modalOpen = ref(false);
const submitting = ref(false);
const editingId = ref<null | number>(null);
const formRef = ref<FormInstance>();
const dirty = ref(false);

const formState = reactive<Record<string, any>>({
  fileName: '',
  fileUrl: '',
  fileSize: undefined,
  fileFormat: '',
  fileYear: undefined,
  fileType: undefined,
  fileSchool: '',
  fileSubject: '',
  reviewer: '',
  fileStatus: undefined,
  delFlag: undefined,
  createBy: '',
  createTime: '',
  updateBy: '',
  updateTime: '',
  remark: '',
});

const rules: Record<string, unknown> = {
  fileName: [{ required: true, message: '请输入 File Name', trigger: 'blur' }],
  fileUrl: [{ required: true, message: '请输入文件 URL', trigger: 'blur' }],
  fileSubject: [{ required: true, message: '请输入 File Subject', trigger: 'blur' }],
};

function openCreate() {
  editingId.value = null;
  dirty.value = false;
  formState.fileName = '';
  formState.fileUrl = '';
  formState.fileSize = undefined;
  formState.fileFormat = '';
  formState.fileYear = undefined;
  formState.fileType = undefined;
  formState.fileSchool = '';
  formState.fileSubject = '';
  formState.reviewer = '';
  formState.fileStatus = undefined;
  formState.delFlag = undefined;
  formState.createBy = '';
  formState.createTime = '';
  formState.updateBy = '';
  formState.updateTime = '';
  formState.remark = '';
  modalOpen.value = true;
}

async function openEdit(record: File) {
  editingId.value = record.fileId;
  dirty.value = false;
  formState.fileName = record.fileName;
  formState.fileUrl = record.fileUrl;
  formState.fileSize = record.fileSize;
  formState.fileFormat = record.fileFormat;
  formState.fileYear = record.fileYear;
  formState.fileType = record.fileType;
  formState.fileSchool = record.fileSchool;
  formState.fileSubject = record.fileSubject;
  formState.reviewer = record.reviewer;
  formState.fileStatus = record.fileStatus;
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
      fileName: formState.fileName,
      fileUrl: formState.fileUrl,
      fileSize: formState.fileSize,
      fileFormat: formState.fileFormat,
      fileYear: formState.fileYear,
      fileType: formState.fileType,
      fileSchool: formState.fileSchool,
      fileSubject: formState.fileSubject,
      reviewer: formState.reviewer,
      fileStatus: formState.fileStatus,
      delFlag: formState.delFlag,
      createBy: formState.createBy,
      createTime: formState.createTime,
      updateBy: formState.updateBy,
      updateTime: formState.updateTime,
      remark: formState.remark,
    } as FilePayload;
    if (editingId.value === null) {
      await createFile(payload);
      message.success('新增成功');
    } else {
      await updateFile(editingId.value, payload);
      message.success('修改成功');
    }
    modalOpen.value = false;
    dirty.value = false;
    await fetchList();
  } catch (error) {
    message.error(error instanceof Error ? error.message : '提交失败');
  } finally {
    submitting.value = false;
  }
}

async function remove(record: File) {
  try {
    await deleteFile(record.fileId);
    message.success('删除成功');
    await fetchList();
  } catch (error) {
    message.error(error instanceof Error ? error.message : '删除失败');
  }
}

onMounted(() => {
  readQuery();
  void fetchList();
});
</script>

<template>
  <div class="page-stack">
    <section class="page-heading">
      <div>
        <h1>试卷文件</h1>
        <p>管理试卷文件检索、预览与上下架状态</p>
      </div>
      <a-space wrap>
        <a-button :loading="loading" @click="fetchList">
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
        <a-form-item label="文件 ID">
          <a-input
            v-model:value="filters.fileId"
            allow-clear
            class="control-sm"
            placeholder="精确 ID"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="文件名">
          <a-input
            v-model:value="filters.fileName"
            allow-clear
            class="control-md"
            placeholder="关键词"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="上传用户">
          <a-input
            v-model:value="filters.user"
            allow-clear
            class="control-md"
            placeholder="用户 ID 或用户名"
            @press-enter="search"
          />
        </a-form-item>
        <a-form-item label="类型">
          <a-select
            v-model:value="filters.fileType"
            allow-clear
            class="control-sm"
            :options="FILE_TYPE_OPTIONS"
            placeholder="全部"
          />
        </a-form-item>
        <a-form-item label="格式">
          <a-select
            v-model:value="filters.fileFormat"
            allow-clear
            class="control-sm"
            :options="FILE_FORMAT_OPTIONS"
            placeholder="全部"
            show-search
          />
        </a-form-item>
        <a-form-item label="状态">
          <a-select
            v-model:value="filters.status"
            allow-clear
            class="control-sm"
            :options="STATUS_OPTIONS"
            placeholder="全部"
          />
        </a-form-item>
        <a-form-item label="学校">
          <a-input
            v-model:value="filters.school"
            allow-clear
            class="control-md"
            placeholder="学校名称"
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
        <a-form-item label="年份">
          <a-input-number
            v-model:value="filters.year"
            class="control-sm"
            :min="2000"
            :max="2100"
            :controls="false"
            placeholder="如 2024"
          />
        </a-form-item>
        <a-form-item label="创建时间">
          <a-range-picker
            v-model:value="filters.range"
            class="control-lg"
            value-format="YYYY-MM-DD"
            :placeholder="['开始日期', '结束日期']"
          />
        </a-form-item>
        <a-form-item>
          <a-space wrap>
            <a-button type="primary" @click="search">
              <SearchOutlined />
              查询
            </a-button>
            <a-button @click="resetSearch">
              <ClearOutlined />
              重置
            </a-button>
          </a-space>
        </a-form-item>
      </a-form>
    </section>

    <a-alert
      v-if="errorText"
      class="form-alert"
      type="error"
      show-icon
      closable
      :message="errorText"
      @close="errorText = ''"
    />

    <section class="panel">
      <div class="table-toolbar">
        <a-tag color="blue">共 {{ total }} 条</a-tag>
        <span class="muted-text">筛选条件会同步到地址栏，可直接复制排障</span>
      </div>
      <a-table
        row-key="fileId"
        class="compact-user-table"
        size="small"
        :columns="columns"
        :data-source="items"
        :loading="loading"
        :pagination="pagination"
        :scroll="{ x: 1380 }"
        :locale="{ emptyText: '暂无符合条件的试卷文件' }"
        @change="handleTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'fileId'">
            <a-typography-text
              :content="`#${record.fileId}`"
              :ellipsis="{ tooltip: record.fileId }"
            />
          </template>
          <template v-else-if="column.key === 'fileName'">
            <a-typography-text
              :content="record.fileName || '-'"
              :ellipsis="{ tooltip: record.fileName || '-' }"
            />
          </template>
          <template v-else-if="column.key === 'user'">
            <div class="user-cell">
              <span>{{ record.createBy || '-' }}</span>
              <span class="muted-text">#{{ record.userId ?? '-' }}</span>
            </div>
          </template>
          <template v-else-if="column.key === 'fileType'">
            <a-tag :color="fileTypeColor(record.fileType)">
              {{ fileTypeText(record.fileType) }}
            </a-tag>
          </template>
          <template v-else-if="column.key === 'schoolSubject'">
            <a-typography-text
              :content="[record.fileSchool, record.fileSubject].filter(Boolean).join(' / ') || '-'"
              :ellipsis="{ tooltip: [record.fileSchool, record.fileSubject].filter(Boolean).join(' / ') || '-' }"
            />
          </template>
          <template v-else-if="column.key === 'fileYear'">
            {{ record.fileYear || '-' }}
          </template>
          <template v-else-if="column.key === 'fileSize'">
            {{ formatSize(record.fileSize) }}
          </template>
          <template v-else-if="column.key === 'fileStatus'">
            <a-tag :color="statusMeta(record).color">{{ statusMeta(record).text }}</a-tag>
          </template>
          <template v-else-if="column.key === 'createTime'">
            {{ record.createTime || '-' }}
          </template>
          <template v-else-if="column.key === 'action'">
            <a-space :size="2">
              <a-tooltip title="预览">
                <a-button type="text" shape="circle" @click="openPreview(record)">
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

    <a-modal
      v-model:open="previewOpen"
      :title="previewRecord?.fileName || '文件预览'"
      width="920px"
      :footer="null"
      destroy-on-close
    >
      <FilePreview
        v-if="previewRecord"
        :file-url="previewRecord.previewUrl || previewRecord.fileUrl"
        :file-name="previewRecord.fileName"
        :file-format="previewRecord.fileFormat"
      />
    </a-modal>

    <a-modal
      :open="modalOpen"
      :title="editingId ? '编辑试卷文件' : '新增试卷文件'"
      :confirm-loading="submitting"
      :mask-closable="false"
      :destroy-on-close="true"
      width="620px"
      @ok="submit"
      @cancel="requestClose"
    >
      <a-form ref="formRef" :model="formState" :rules="rules" layout="vertical">
        <a-form-item name="fileName" label="文件名">
          <a-input
            v-model:value="formState.fileName"
            placeholder="请输入文件名"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="fileUrl" label="文件 URL（minio://bucket/object 或 http 直链）">
          <a-textarea
            v-model:value="formState.fileUrl"
            :rows="2"
            placeholder="请输入文件 URL"
            @change="markDirty"
          />
        </a-form-item>
        <a-row :gutter="12">
          <a-col :span="12">
            <a-form-item name="fileSize" label="大小（字节）">
              <a-input-number
                v-model:value="formState.fileSize"
                style="width: 100%"
                placeholder="文件大小"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="fileFormat" label="格式">
              <a-input
                v-model:value="formState.fileFormat"
                placeholder="pdf / txt ..."
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="fileType" label="文件类型">
              <a-select
                v-model:value="formState.fileType"
                :options="FILE_TYPE_OPTIONS"
                placeholder="选择类型"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="fileYear" label="年份">
              <a-input-number
                v-model:value="formState.fileYear"
                style="width: 100%"
                :min="2000"
                :max="2100"
                placeholder="如 2024"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="fileSchool" label="学校">
              <a-input
                v-model:value="formState.fileSchool"
                placeholder="学校名称"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="fileSubject" label="科目">
              <a-input
                v-model:value="formState.fileSubject"
                placeholder="科目"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="fileStatus" label="状态">
              <a-select
                v-model:value="formState.fileStatus"
                :options="[
                  { label: '未审核', value: 0 },
                  { label: '通过', value: 1 },
                  { label: '未通过', value: 2 },
                  { label: '被举报', value: 3 },
                ]"
                placeholder="选择状态"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item name="delFlag" label="删除标记">
              <a-select
                v-model:value="formState.delFlag"
                :options="[
                  { label: '未删除', value: 0 },
                  { label: '已删除', value: 1 },
                ]"
                placeholder="选择标记"
                @change="markDirty"
              />
            </a-form-item>
          </a-col>
        </a-row>
        <a-form-item name="createBy" label="创建人">
          <a-input
            v-model:value="formState.createBy"
            placeholder="创建人"
            @change="markDirty"
          />
        </a-form-item>
        <a-form-item name="remark" label="备注（MinIO 文件夹相对路径）">
          <a-textarea
            v-model:value="formState.remark"
            :rows="2"
            placeholder="备注"
            @change="markDirty"
          />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<style scoped>
.search-form :deep(.ant-form-item) {
  margin-bottom: 8px;
}

.control-sm {
  width: 120px;
}

.control-md {
  width: 170px;
}

.control-lg {
  width: 240px;
}

.user-cell {
  display: flex;
  flex-direction: column;
  line-height: 1.35;
}

.muted-text {
  color: var(--kadmin-muted, hsl(var(--muted-foreground)));
  font-size: 12px;
}
</style>
