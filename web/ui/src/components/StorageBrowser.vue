<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage, storagesApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import LoadingButton from '../components/LoadingButton.vue'
import { useConfirmStore } from '../stores/confirm'
import { useToastStore } from '../stores/toasts'
import type { StorageCapabilities, StorageFileEntry, StorageRecord } from '../types'

const props = defineProps<{ storage: StorageRecord }>()
const emit = defineEmits<{ close: [] }>()

const { t } = useI18n()
const toast = useToastStore()
const confirm = useConfirmStore()

const path = ref('')
const entries = ref<StorageFileEntry[]>([])
const total = ref(0)
const limit = ref(100)
const offset = ref(0)
const capabilities = ref<StorageCapabilities | null>(null)
const loading = ref(false)
const busyPath = ref('')
const error = ref('')

const transfer = ref<{ action: 'copy' | 'move'; source: string; target: string; overwrite: boolean } | null>(null)

const hasNext = computed(() => offset.value + entries.value.length < total.value)
const hasPrev = computed(() => offset.value > 0)
const canBrowse = computed(() => capabilities.value?.list ?? false)

async function load(nextOffset = 0) {
  loading.value = true
  error.value = ''
  try {
    const data = await storagesApi.files(props.storage.storage_id, {
      path: path.value.trim(),
      limit: limit.value,
      offset: nextOffset,
    })
    entries.value = data.entries ?? []
    total.value = data.total ?? 0
    offset.value = data.offset ?? 0
    capabilities.value = data.capabilities ?? null
  } catch (err) {
    error.value = errorMessage(err)
    entries.value = []
    total.value = 0
  } finally {
    loading.value = false
  }
}

onMounted(() => load(0))

function openDirectory(entry: StorageFileEntry) {
  path.value = entry.path
  load(0)
}

function parentDirectory() {
  const parts = path.value.split('/').filter(Boolean)
  parts.pop()
  path.value = parts.join('/')
  load(0)
}

async function removeEntry(entry: StorageFileEntry) {
  const confirmed = await confirm.ask({
    title: t('storages.browser.deleteTitle'),
    message: t('storages.browser.deleteMessage', { path: entry.path }),
    danger: true,
  })
  if (!confirmed) {
    return
  }
  busyPath.value = entry.path
  try {
    await storagesApi.deleteFile(props.storage.storage_id, entry.path)
    toast.push(t('storages.browser.deleted', { path: entry.path }), 'success')
    await load(offset.value)
  } catch (err) {
    toast.push(errorMessage(err), 'error', 6000)
  } finally {
    busyPath.value = ''
  }
}

function openTransfer(action: 'copy' | 'move', entry: StorageFileEntry) {
  transfer.value = { action, source: entry.path, target: entry.path, overwrite: false }
}

async function submitTransfer() {
  if (!transfer.value) {
    return
  }
  const { action, source, target, overwrite } = transfer.value
  if (!target.trim()) {
    return
  }
  busyPath.value = source
  try {
    const input = { source_path: source, target_path: target.trim(), overwrite }
    const result =
      action === 'copy'
        ? await storagesApi.copyFile(props.storage.storage_id, input)
        : await storagesApi.moveFile(props.storage.storage_id, input)
    toast.push(t('storages.browser.transferred', { path: result.target_path ?? target }), 'success')
    transfer.value = null
    await load(offset.value)
  } catch (err) {
    toast.push(errorMessage(err), 'error', 6000)
  } finally {
    busyPath.value = ''
  }
}

function formatSize(size: number): string {
  if (size <= 0) {
    return '—'
  }
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = size
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`
}
</script>

<template>
  <div class="storage-browser">
    <div class="storage-browser-head">
      <div class="storage-browser-title">
        <span class="storage-icon"><AppIcon name="folder" :size="16" /></span>
        <div>
          <h3>{{ t('storages.browser.title') }}</h3>
          <div class="storage-kind">{{ storage.name }}</div>
        </div>
      </div>
      <button class="btn ghost icon small" type="button" @click="emit('close')">
        <AppIcon name="close" :size="14" />
      </button>
    </div>

    <div class="storage-browser-path">
      <button class="btn small ghost" type="button" :disabled="!path" @click="parentDirectory">
        <AppIcon name="chevronDown" :size="14" />
      </button>
      <input v-model="path" class="input" type="text" :placeholder="t('storages.browser.pathPlaceholder')" />
      <button class="btn small" type="button" :disabled="loading" @click="load(0)">
        <AppIcon name="refresh" :size="14" />
        {{ t('storages.browser.open') }}
      </button>
    </div>

    <p v-if="!canBrowse && capabilities" class="storage-card-error">
      {{ t('storages.browser.notListable') }}
    </p>
    <p v-else-if="error" class="storage-card-error">{{ error }}</p>

    <div v-if="canBrowse" class="storage-browser-table-wrap">
      <table class="table">
        <thead>
          <tr>
            <th>{{ t('storages.browser.name') }}</th>
            <th>{{ t('storages.browser.size') }}</th>
            <th style="width: 180px">{{ t('storages.browser.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="entry in entries" :key="entry.path">
            <td>
              <button
                v-if="entry.is_dir"
                class="linkish"
                type="button"
                @click="openDirectory(entry)"
              >
                {{ entry.name }}
              </button>
              <span v-else>{{ entry.name }}</span>
            </td>
            <td class="muted">{{ entry.is_dir ? '—' : formatSize(entry.size) }}</td>
            <td>
              <div class="actions">
                <LoadingButton
                  v-if="entry.can_copy"
                  class="small ghost"
                  type="button"
                  :loading="busyPath === entry.path && transfer?.action === 'copy'"
                  @click="openTransfer('copy', entry)"
                >
                  {{ t('storages.browser.copy') }}
                </LoadingButton>
                <LoadingButton
                  v-if="entry.can_move"
                  class="small ghost"
                  type="button"
                  :loading="busyPath === entry.path && transfer?.action === 'move'"
                  @click="openTransfer('move', entry)"
                >
                  {{ t('storages.browser.move') }}
                </LoadingButton>
                <button
                  v-if="entry.can_delete"
                  class="btn small danger"
                  type="button"
                  :disabled="busyPath === entry.path"
                  @click="removeEntry(entry)"
                >
                  <AppIcon name="trash" :size="13" />
                </button>
              </div>
            </td>
          </tr>
          <tr v-if="entries.length === 0 && !loading">
            <td colspan="3" class="muted">{{ t('storages.browser.empty') }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="canBrowse" class="storage-browser-foot">
      <span class="muted">{{ t('storages.browser.count', { shown: entries.length, total }) }}</span>
      <div class="actions">
        <button class="btn small ghost" type="button" :disabled="!hasPrev || loading" @click="load(Math.max(0, offset - limit))">
          {{ t('storages.browser.prev') }}
        </button>
        <button class="btn small ghost" type="button" :disabled="!hasNext || loading" @click="load(offset + limit)">
          {{ t('storages.browser.next') }}
        </button>
      </div>
    </div>

    <div v-if="transfer" class="storage-browser-transfer">
      <h4>{{ transfer.action === 'copy' ? t('storages.browser.copyTitle') : t('storages.browser.moveTitle') }}</h4>
      <label class="field">
        <span>{{ t('storages.browser.target') }}</span>
        <input v-model="transfer.target" class="input" type="text" />
      </label>
      <label class="field checkbox">
        <input v-model="transfer.overwrite" type="checkbox" />
        <span>{{ t('storages.browser.overwrite') }}</span>
      </label>
      <div class="actions">
        <button class="btn small ghost" type="button" @click="transfer = null">
          {{ t('common.cancel') }}
        </button>
        <LoadingButton class="small primary" type="button" :loading="!!busyPath" @click="submitTransfer">
          {{ t('common.confirm') }}
        </LoadingButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
.storage-browser {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.storage-browser-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.storage-browser-title {
  display: flex;
  align-items: center;
  gap: 10px;
}

.storage-browser-title h3 {
  margin: 0;
  font-size: 15px;
}

.storage-browser-path {
  display: flex;
  align-items: center;
  gap: 8px;
}

.storage-browser-path .input {
  flex: 1;
}

.storage-browser-table-wrap {
  overflow-x: auto;
}

.storage-browser-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.storage-browser-transfer {
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.storage-browser-transfer h4 {
  margin: 0;
  font-size: 14px;
}

.linkish {
  background: none;
  border: none;
  padding: 0;
  color: var(--accent);
  cursor: pointer;
  font: inherit;
}

.muted {
  color: var(--text-2);
}

.checkbox {
  flex-direction: row;
  align-items: center;
  gap: 8px;
}
</style>
