<!--
  共享文件预览组件（试卷文件页 / 审核工作台通用）。

  用法：
    <FilePreview :file-url="record.previewUrl" :file-name="record.fileName" :file-format="record.fileFormat" />

  - 入参只有文件 URL、文件名、格式，不依赖审核或试卷领域对象；
  - PDF 复用 FilePreviewPager 的 pdfjs 分页按需渲染，图片单页展示，txt/md 拉取文本；
  - 预览前先做 HEAD 探测：超过大小上限直接提示下载，不发正文请求；
  - 文本读取与 PDF 加载都有超时提示，避免后台小水管被单文件拖死。
-->
<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';

import { DownloadOutlined, FileTextOutlined } from '@ant-design/icons-vue';

import FilePreviewPager from './FilePreviewPager.vue';

type PreviewKind = 'image' | 'pdf' | 'text' | 'unsupported';

const props = defineProps<{
  fileFormat: string;
  fileName: string;
  fileUrl?: string;
}>();

/** 二进制预览上限：超过后交给下载，避免浏览器整份拉取。 */
const BINARY_MAX_BYTES = 50 * 1024 * 1024;
/** 文本预览上限：与 datum 文本预览接口保持一致。 */
const TEXT_MAX_BYTES = 10 * 1024 * 1024;
const PROBE_TIMEOUT_MS = 8_000;
const TEXT_TIMEOUT_MS = 15_000;
const SLOW_HINT_MS = 15_000;

function previewKindOf(format: string): PreviewKind {
  const ext = format.toLowerCase();
  if (['gif', 'jpeg', 'jpg', 'png', 'webp'].includes(ext)) return 'image';
  if (ext === 'pdf') return 'pdf';
  if (ext === 'txt' || ext === 'md') return 'text';
  return 'unsupported';
}

const kind = computed(() => previewKindOf(props.fileFormat));
const limitBytes = computed(() =>
  kind.value === 'text' ? TEXT_MAX_BYTES : BINARY_MAX_BYTES,
);

const probing = ref(false);
const probed = ref(false);
const oversize = ref(false);
const probeFailed = ref(false);
const probeHttpError = ref('');
const textLoading = ref(false);
const textContent = ref('');
const textError = ref('');
const slowHint = ref(false);

let probeController: AbortController | undefined;
let textController: AbortController | undefined;
let slowTimer: ReturnType<typeof setTimeout> | undefined;

function clearSlowTimer() {
  if (slowTimer) {
    clearTimeout(slowTimer);
    slowTimer = undefined;
  }
}

function startSlowTimer() {
  clearSlowTimer();
  slowHint.value = false;
  slowTimer = setTimeout(() => {
    slowHint.value = true;
  }, SLOW_HINT_MS);
}

function stopSlowTimer() {
  clearSlowTimer();
  slowHint.value = false;
}

function reset() {
  probeController?.abort();
  probeController = undefined;
  textController?.abort();
  textController = undefined;
  stopSlowTimer();
  probing.value = false;
  probed.value = false;
  oversize.value = false;
  probeFailed.value = false;
  probeHttpError.value = '';
  textLoading.value = false;
  textContent.value = '';
  textError.value = '';
}

function formatBytes(value: number) {
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(0)} KB`;
  return `${(value / 1024 / 1024).toFixed(1)} MB`;
}

async function probeSize(url: string) {
  probeController?.abort();
  const controller = new AbortController();
  probeController = controller;
  const timer = setTimeout(() => controller.abort(), PROBE_TIMEOUT_MS);
  probing.value = true;
  oversize.value = false;
  probeFailed.value = false;
  probeHttpError.value = '';
  try {
    const response = await fetch(url, {
      method: 'HEAD',
      signal: controller.signal,
    });
    if (response.status === 405) {
      // 服务端不支持 HEAD 时继续走实际加载，不误判为坏链。
      probeFailed.value = true;
    } else if (response.status >= 400) {
      probeHttpError.value = `文件无法访问（HTTP ${response.status}）`;
      return;
    }
    const length = Number(response.headers.get('content-length') ?? '');
    if (Number.isFinite(length) && length > limitBytes.value) {
      oversize.value = true;
    }
  } catch {
    // HEAD 失败（CORS 预检、网关拒绝等）不阻断预览，交给实际加载暴露问题。
    probeFailed.value = true;
  } finally {
    clearTimeout(timer);
    if (probeController === controller) {
      probing.value = false;
      probed.value = true;
    }
  }
}

async function loadText(url: string) {
  textController?.abort();
  const controller = new AbortController();
  textController = controller;
  textLoading.value = true;
  textError.value = '';
  textContent.value = '';
  const timer = setTimeout(() => controller.abort(), TEXT_TIMEOUT_MS);
  try {
    const response = await fetch(url, { signal: controller.signal });
    if (!response.ok) {
      throw new Error(`读取失败（HTTP ${response.status}）`);
    }
    const declared = Number(response.headers.get('content-length') ?? '');
    if (Number.isFinite(declared) && declared > TEXT_MAX_BYTES) {
      oversize.value = true;
      return;
    }
    const body = response.body;
    if (!body) {
      textContent.value = await response.text();
      return;
    }
    const reader = body.getReader();
    const chunks: Uint8Array[] = [];
    let received = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value) continue;
      received += value.byteLength;
      if (received > TEXT_MAX_BYTES) {
        await reader.cancel();
        oversize.value = true;
        return;
      }
      chunks.push(value);
    }
    const merged = new Uint8Array(received);
    let offset = 0;
    for (const chunk of chunks) {
      merged.set(chunk, offset);
      offset += chunk.byteLength;
    }
    textContent.value = new TextDecoder('utf-8').decode(merged);
  } catch (error) {
    if (controller.signal.aborted) {
      textError.value = '文本加载超时，请下载后查看';
      return;
    }
    textError.value = error instanceof Error ? error.message : '文本加载失败';
  } finally {
    clearTimeout(timer);
    if (textController === controller) {
      textLoading.value = false;
      stopSlowTimer();
    }
  }
}

function handlePreviewLoaded() {
  stopSlowTimer();
}

async function load() {
  reset();
  const url = props.fileUrl ?? '';
  if (kind.value === 'unsupported' || !url) return;
  // 图片由浏览器直接加载，不显示慢加载提示，避免加载完成后仍残留提示。
  if (kind.value !== 'image') {
    startSlowTimer();
  }
  await probeSize(url);
  if (oversize.value || probeHttpError.value) return;
  if (kind.value === 'text') {
    await loadText(url);
  }
}

watch(
  () => [props.fileUrl, props.fileFormat],
  () => load(),
  { immediate: true },
);

onBeforeUnmount(reset);
</script>

<template>
  <div class="file-preview-shell">
    <div v-if="kind === 'unsupported' || !fileUrl" class="file-preview-empty">
      <FileTextOutlined class="file-preview-empty-icon" />
      <p>{{ fileUrl ? '该格式暂不支持在线预览' : '文件地址不可用' }}</p>
      <a-button v-if="fileUrl" :href="fileUrl" download target="_blank" type="primary">
        <DownloadOutlined />
        下载查看
      </a-button>
    </div>

    <div v-else-if="oversize" class="file-preview-empty">
      <FileTextOutlined class="file-preview-empty-icon" />
      <p>文件超过 {{ formatBytes(limitBytes) }}，请下载后查看</p>
      <a-button :href="fileUrl" download target="_blank" type="primary">
        <DownloadOutlined />
        下载查看
      </a-button>
    </div>

    <div v-else-if="probeHttpError" class="file-preview-empty">
      <FileTextOutlined class="file-preview-empty-icon" />
      <p>{{ probeHttpError }}</p>
      <a-button :href="fileUrl" download target="_blank" type="primary">
        <DownloadOutlined />
        下载查看
      </a-button>
    </div>

    <template v-else-if="kind === 'text'">
      <div class="file-preview-text-stage">
        <a-spin :spinning="textLoading">
          <pre v-if="textContent" class="file-preview-text">{{ textContent }}</pre>
          <div v-else-if="textError" class="file-preview-empty">
            <FileTextOutlined class="file-preview-empty-icon" />
            <p>{{ textError }}</p>
            <a-button :href="fileUrl" download target="_blank" type="primary">
              <DownloadOutlined />
              下载查看
            </a-button>
          </div>
        </a-spin>
      </div>
      <div class="file-preview-caption">
        <span class="file-preview-name" :title="fileName">{{ fileName }}</span>
        <span v-if="slowHint" class="file-preview-slow">
          加载较慢，可先下载查看
        </span>
      </div>
    </template>

    <div v-else-if="!probed" class="file-preview-empty">
      <a-spin />
      <p>正在检查文件大小…</p>
    </div>

    <template v-else>
      <FilePreviewPager
        :file-format="fileFormat"
        :file-name="fileName"
        :file-url="fileUrl"
        :height="540"
        @loaded="handlePreviewLoaded"
      />
      <div v-if="slowHint" class="file-preview-slow">
        加载较慢，可下载后查看
        <a-button size="small" :href="fileUrl" download target="_blank">
          <DownloadOutlined />
          下载
        </a-button>
      </div>
      <div v-if="probeFailed && probing === false" class="file-preview-hint">
        未能预检文件大小，加载可能较慢
      </div>
    </template>
  </div>
</template>

<style scoped>
.file-preview-shell {
  display: grid;
  gap: 8px;
  min-width: 0;
}

.file-preview-empty {
  display: grid;
  gap: 10px;
  justify-items: center;
  align-content: center;
  min-height: 220px;
  padding: 24px;
  border: 1px solid var(--kadmin-border, hsl(var(--border)));
  border-radius: 8px;
  background: hsl(var(--muted) / 40%);
  color: var(--kadmin-muted, hsl(var(--muted-foreground)));
  text-align: center;
}

.file-preview-empty-icon {
  font-size: 42px;
  opacity: 0.5;
}

.file-preview-empty p {
  margin: 0;
}

.file-preview-text-stage {
  max-height: 540px;
  overflow: auto;
  padding: 12px;
  border: 1px solid var(--kadmin-border, hsl(var(--border)));
  border-radius: 8px;
  background: hsl(var(--muted) / 40%);
}

.file-preview-text {
  margin: 0;
  overflow: visible;
  color: var(--kadmin-text, hsl(var(--foreground)));
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.file-preview-caption {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.file-preview-name {
  min-width: 0;
  overflow: hidden;
  color: var(--kadmin-muted, hsl(var(--muted-foreground)));
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-preview-slow,
.file-preview-hint {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--kadmin-muted, hsl(var(--muted-foreground)));
  font-size: 12px;
}
</style>
