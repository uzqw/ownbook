<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  Check,
  Copy,
  KeyRound,
  Loader2,
  Plus,
  RefreshCw,
  Save,
  Sparkles,
  Terminal,
  Trash2,
} from '@lucide/vue'
import { aiApi, authApi, mcpTokensApi } from '@/services/api'
import type { AiStatus, CreatedMcpToken, McpTokenSummary } from '@/services/api'
import { currentUser, pb } from '@/services/pocketbase'
import Badge from '@/components/ui/Badge.vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const tokens = ref<McpTokenSummary[]>([])
const aiStatus = ref<AiStatus | null>(null)
const guestEmail = ref('')
const loading = ref(true)
const error = ref('')
const tokenName = ref('Grok Remote MCP')
const creating = ref(false)
const newlyCreated = ref<CreatedMcpToken | null>(null)
const copiedKey = ref('')
const activeSnippet = ref<'grok-python' | 'grok-vercel' | 'mcp-json'>('grok-python')

// Per-account xAI settings form
const xaiKeyInput = ref('')
const xaiModelInput = ref('grok-4.7')
const xaiBaseUrlInput = ref('https://api.x.ai/v1')
const savingAi = ref(false)
const savedAiFeedback = ref(false)
const loadingModels = ref(false)
const liveModelsLoaded = ref(false)
const presetModels = ref<string[]>([
  'grok-4.7',
  'grok-4.20-non-reasoning',
  'grok-4.20-reasoning',
  'grok-4.20-multi-agent-0309',
])

const isGuestUser = computed(() => {
  const email = currentUser()?.email?.toLowerCase() || ''
  return Boolean(guestEmail.value && email === guestEmail.value.toLowerCase())
})

const mcpEndpoint = computed(() => {
  const base = (pb.baseUrl || window.location.origin).replace(/\/+$/, '')
  return `${base}/mcp`
})

const snippetTokenPlaceholder = computed(
  () => newlyCreated.value?.token || 'YOUR_OWNBOOK_MCP_TOKEN',
)

const grokPythonSnippet = computed(
  () => `import os
from openai import OpenAI

client = OpenAI(
    api_key=os.environ["XAI_API_KEY"],
    base_url="https://api.x.ai/v1",
)

response = client.responses.create(
    model="grok-4.7",
    input="List my books in ownbook and summarize chapter 1 of the most recent one.",
    tools=[
        {
            "type": "mcp",
            "server_label": "ownbook",
            "server_url": "${mcpEndpoint.value}",
            "authorization": "Bearer ${snippetTokenPlaceholder.value}",
        }
    ],
)
print(response.output_text)`,
)

const grokVercelSnippet = computed(
  () => `import { xai } from '@ai-sdk/xai'
import { generateText } from 'ai'

const result = await generateText({
  model: xai('grok-4.7'),
  prompt: 'Search my ownbook library for key notes and summarize what I read recently.',
  tools: {
    ownbook: xai.tools.mcpServer({
      serverUrl: '${mcpEndpoint.value}',
      serverLabel: 'ownbook',
      authorization: 'Bearer ${snippetTokenPlaceholder.value}',
    }),
  },
})

console.log(result.text)`,
)

const mcpJsonSnippet = computed(() =>
  JSON.stringify(
    {
      mcpServers: {
        ownbook: {
          url: mcpEndpoint.value,
          headers: {
            Authorization: `Bearer ${snippetTokenPlaceholder.value}`,
          },
        },
      },
    },
    null,
    2,
  ),
)

const activeSnippetText = computed(() => {
  if (activeSnippet.value === 'grok-python') return grokPythonSnippet.value
  if (activeSnippet.value === 'grok-vercel') return grokVercelSnippet.value
  return mcpJsonSnippet.value
})

async function copyText(key: string, value: string) {
  try {
    await navigator.clipboard.writeText(value)
    copiedKey.value = key
    window.setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 1800)
  } catch {
    error.value = 'Clipboard copy failed'
  }
}

async function refreshModels() {
  loadingModels.value = true
  try {
    const res = await aiApi.models()
    if (res.models?.length) {
      presetModels.value = res.models
      liveModelsLoaded.value = Boolean(res.live)
    }
  } catch {
    // Keep built-in latest defaults
  } finally {
    loadingModels.value = false
  }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [tokenItems, status, guest] = await Promise.all([
      mcpTokensApi.list(),
      aiApi.getSettings(),
      authApi.guestStatus().catch(() => ({ enabled: false, email: '' })),
    ])
    tokens.value = tokenItems
    aiStatus.value = status
    xaiModelInput.value = status.model || 'grok-4.7'
    xaiBaseUrlInput.value = status.base_url || 'https://api.x.ai/v1'
    guestEmail.value = guest.enabled && guest.email ? guest.email : ''
    void refreshModels()
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('integrations.loadFailed')
  } finally {
    loading.value = false
  }
}

async function saveAiSettings() {
  savingAi.value = true
  error.value = ''
  savedAiFeedback.value = false
  try {
    const updated = await aiApi.saveSettings({
      api_key: xaiKeyInput.value.trim() || undefined,
      model: xaiModelInput.value.trim() || 'grok-4.7',
      base_url: xaiBaseUrlInput.value.trim() || 'https://api.x.ai/v1',
    })
    aiStatus.value = updated
    xaiKeyInput.value = ''
    savedAiFeedback.value = true
    void refreshModels()
    window.setTimeout(() => {
      savedAiFeedback.value = false
    }, 2000)
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('integrations.loadFailed')
  } finally {
    savingAi.value = false
  }
}

async function clearAiSettings() {
  savingAi.value = true
  error.value = ''
  try {
    await aiApi.clearSettings()
    const status = await aiApi.getSettings()
    aiStatus.value = status
    xaiKeyInput.value = ''
    xaiModelInput.value = status.model || 'grok-4.7'
    xaiBaseUrlInput.value = status.base_url || 'https://api.x.ai/v1'
    void refreshModels()
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('integrations.loadFailed')
  } finally {
    savingAi.value = false
  }
}

async function createToken() {
  creating.value = true
  error.value = ''
  try {
    const created = await mcpTokensApi.create(tokenName.value.trim() || 'Grok Remote MCP')
    newlyCreated.value = created
    tokens.value = [
      {
        id: created.id,
        name: created.name,
        prefix: created.prefix,
        last_used_at: '',
        created: created.created,
      },
      ...tokens.value,
    ]
    tokenName.value = ''
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('integrations.loadFailed')
  } finally {
    creating.value = false
  }
}

async function revokeToken(id: string) {
  error.value = ''
  try {
    await mcpTokensApi.revoke(id)
    tokens.value = tokens.value.filter((item) => item.id !== id)
    if (newlyCreated.value?.id === id) newlyCreated.value = null
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('integrations.loadFailed')
  }
}

onMounted(load)
</script>

<template>
  <section class="max-w-5xl mx-auto py-2">
    <div class="page-header">
      <div>
        <p class="text-xs font-extrabold uppercase tracking-widest text-[#0f7643] hidden sm:block">
          {{ t('integrations.eyebrow') }}
        </p>
        <h1 class="text-xl sm:text-3xl font-black text-[#0f1e14] tracking-tight">
          {{ t('integrations.title') }}
        </h1>
        <p class="mt-1 text-sm text-[#4a5c50] hidden sm:block">
          {{ t('integrations.subtitle') }}
        </p>
      </div>
    </div>

    <div
      v-if="error"
      role="alert"
      class="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-red-200 bg-red-50 p-3 text-sm font-semibold text-red-700"
    >
      <span>{{ error }}</span>
      <Button size="sm" variant="outline" @click="load">{{ t('common.retry') }}</Button>
    </div>

    <div v-if="loading" class="panel flex items-center gap-2 text-[#4a5c50]">
      <Loader2 class="size-4 animate-spin text-[#0f7643]" />{{ t('common.loading') }}...
    </div>

    <div v-else class="flex flex-col gap-5">
      <!-- Per-Account xAI (Grok) Settings -->
      <div class="library-card rounded-2xl p-4 sm:p-5">
        <div class="flex flex-wrap items-center justify-between gap-2 mb-1">
          <div class="flex items-center gap-2">
            <Sparkles class="size-4 text-[#0f7643]" />
            <h2 class="text-base font-extrabold text-[#0f1e14]">
              {{ t('integrations.aiStatusTitle') }}
            </h2>
          </div>
          <Badge
            :tone="
              aiStatus?.source === 'user'
                ? 'green'
                : aiStatus?.source === 'server'
                  ? 'slate'
                  : 'amber'
            "
          >
            {{
              aiStatus?.source === 'user'
                ? t('integrations.aiUserConfigured')
                : aiStatus?.source === 'server'
                  ? t('integrations.aiServerFallback')
                  : t('integrations.aiNotConfigured')
            }}
          </Badge>
        </div>
        <p class="text-xs text-[#4a5c50] mb-4">{{ t('integrations.aiStatusHint') }}</p>

        <div
          v-if="isGuestUser"
          class="mb-4 rounded-xl border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900"
        >
          {{ t('integrations.aiGuestNotice') }}
        </div>

        <form class="space-y-3" @submit.prevent="saveAiSettings">
          <div class="grid gap-3 grid-cols-1 md:grid-cols-2">
            <label class="grid gap-1 text-xs font-bold text-[#384c3d]">
              <span>{{ t('integrations.aiKeyLabel') }}</span>
              <Input
                v-model="xaiKeyInput"
                type="password"
                autocomplete="off"
                :placeholder="t('integrations.aiKeyPlaceholder')"
              />
              <span v-if="aiStatus?.has_user_key" class="text-[11px] font-semibold text-[#0f7643]">
                {{ t('integrations.aiKeySavedPreview', { preview: aiStatus.key_preview }) }}
              </span>
            </label>

            <label class="grid gap-1 text-xs font-bold text-[#384c3d]">
              <span class="flex items-center justify-between gap-2">
                <span>{{ t('integrations.aiModelLabel') }}</span>
                <button
                  type="button"
                  class="inline-flex items-center gap-1 text-[11px] font-semibold text-[#0f7643] hover:underline"
                  :disabled="loadingModels"
                  @click="refreshModels"
                >
                  <RefreshCw class="size-3" :class="{ 'animate-spin': loadingModels }" />
                  {{
                    liveModelsLoaded
                      ? t('integrations.aiModelsLive')
                      : t('integrations.aiRefreshModels')
                  }}
                </button>
              </span>
              <Input v-model="xaiModelInput" placeholder="grok-4.7" />
              <div class="flex flex-wrap gap-1 pt-0.5">
                <button
                  v-for="preset in presetModels"
                  :key="preset"
                  type="button"
                  class="rounded-md border px-2 py-0.5 text-[11px] font-semibold transition"
                  :class="
                    xaiModelInput === preset
                      ? 'border-[#0f7643] bg-emerald-50 text-[#0f7643]'
                      : 'border-emerald-500/15 text-[#4a5c50] hover:bg-[#f4f8f5]'
                  "
                  @click="xaiModelInput = preset"
                >
                  {{ preset }}
                </button>
              </div>
            </label>
          </div>

          <label class="grid gap-1 text-xs font-bold text-[#384c3d]">
            <span>{{ t('integrations.aiBaseUrlLabel') }}</span>
            <Input v-model="xaiBaseUrlInput" placeholder="https://api.x.ai/v1" />
          </label>

          <div class="flex flex-wrap items-center gap-2 pt-1">
            <Button type="submit" size="sm" :disabled="savingAi">
              <Loader2 v-if="savingAi" class="size-3.5 animate-spin" />
              <Check v-else-if="savedAiFeedback" class="size-3.5" />
              <Save v-else class="size-3.5" />
              {{
                savingAi
                  ? t('integrations.aiSaving')
                  : savedAiFeedback
                    ? t('integrations.aiSaved')
                    : t('integrations.aiSave')
              }}
            </Button>
            <Button
              v-if="aiStatus?.has_user_key"
              type="button"
              size="sm"
              variant="outline"
              class="text-red-700 hover:bg-red-50"
              :disabled="savingAi"
              @click="clearAiSettings"
            >
              <Trash2 class="size-3.5" />
              {{ t('integrations.aiClear') }}
            </Button>
          </div>
        </form>
      </div>

      <!-- Streamable HTTP MCP Endpoint -->
      <div class="library-card rounded-2xl p-4 sm:p-5">
        <div class="flex items-center gap-2 mb-2">
          <Terminal class="size-4 text-[#0f7643]" />
          <h2 class="text-sm font-extrabold text-[#0f1e14]">
            {{ t('integrations.endpointTitle') }}
          </h2>
        </div>
        <p class="text-xs text-[#4a5c50] mb-3">{{ t('integrations.endpointHint') }}</p>
        <div class="flex items-center gap-2">
          <code
            class="flex-1 truncate rounded-lg border border-emerald-500/15 bg-[#f4f8f5] px-3 py-2 text-xs font-semibold text-[#0f1e14]"
            >{{ mcpEndpoint }}</code
          >
          <Button size="sm" variant="outline" @click="copyText('endpoint', mcpEndpoint)">
            <Check v-if="copiedKey === 'endpoint'" class="size-3.5 text-[#0f7643]" />
            <Copy v-else class="size-3.5" />
            {{ copiedKey === 'endpoint' ? t('integrations.copied') : t('integrations.copy') }}
          </Button>
        </div>
      </div>

      <!-- Personal MCP Tokens -->
      <div class="library-card rounded-2xl p-4 sm:p-5">
        <div class="flex items-center gap-2 mb-1">
          <KeyRound class="size-4 text-[#0f7643]" />
          <h2 class="text-base font-extrabold text-[#0f1e14]">
            {{ t('integrations.tokensTitle') }}
          </h2>
        </div>
        <p class="text-xs text-[#4a5c50] mb-4">{{ t('integrations.tokensHint') }}</p>

        <form class="flex flex-col sm:flex-row gap-2 mb-4" @submit.prevent="createToken">
          <Input
            v-model="tokenName"
            :placeholder="t('integrations.tokenNamePlaceholder')"
            class="flex-1"
          />
          <Button type="submit" :disabled="creating">
            <Loader2 v-if="creating" class="size-4 animate-spin" />
            <Plus v-else class="size-4" />
            {{ creating ? t('integrations.creating') : t('integrations.createToken') }}
          </Button>
        </form>

        <div
          v-if="newlyCreated"
          class="mb-4 rounded-xl border border-emerald-500/30 bg-emerald-50/70 p-3.5"
        >
          <p class="text-xs font-bold text-[#0f5132] mb-2">
            {{ t('integrations.newTokenBanner') }}
          </p>
          <div class="flex items-center gap-2">
            <code
              class="flex-1 break-all rounded-lg border border-emerald-500/20 bg-white px-3 py-2 text-xs font-bold text-[#0f1e14]"
              >{{ newlyCreated.token }}</code
            >
            <Button size="sm" @click="copyText('new-token', newlyCreated.token)">
              <Check v-if="copiedKey === 'new-token'" class="size-3.5" />
              <Copy v-else class="size-3.5" />
              {{ copiedKey === 'new-token' ? t('integrations.copied') : t('integrations.copy') }}
            </Button>
          </div>
        </div>

        <div v-if="!tokens.length" class="text-xs text-[#4a5c50]/75 italic py-2">
          {{ t('integrations.noTokens') }}
        </div>

        <div v-else class="divide-y divide-emerald-500/10">
          <div
            v-for="item in tokens"
            :key="item.id"
            class="flex flex-col sm:flex-row sm:items-center justify-between gap-2 py-3 text-sm"
          >
            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <strong class="font-bold text-[#0f1e14] truncate">{{ item.name }}</strong>
                <code class="rounded bg-[#f1f5f3] px-2 py-0.5 text-xs font-semibold text-[#384c3d]"
                  >{{ item.prefix }}…</code
                >
              </div>
              <p class="text-xs text-[#4a5c50] mt-0.5">
                {{
                  item.last_used_at
                    ? t('integrations.lastUsed', {
                        time: item.last_used_at.slice(0, 19).replace('T', ' '),
                      })
                    : t('integrations.neverUsed')
                }}
              </p>
            </div>
            <Button
              size="sm"
              variant="outline"
              class="text-red-700 hover:bg-red-50 self-start sm:self-center"
              @click="revokeToken(item.id)"
            >
              <Trash2 class="size-3.5" />
              {{ t('integrations.revoke') }}
            </Button>
          </div>
        </div>
      </div>

      <!-- Quick-connect Snippets -->
      <div class="library-card rounded-2xl p-4 sm:p-5">
        <div class="flex flex-wrap items-center justify-between gap-2 mb-3">
          <h2 class="text-base font-extrabold text-[#0f1e14]">
            {{ t('integrations.snippetsTitle') }}
          </h2>
          <Button size="sm" variant="outline" @click="copyText('snippet', activeSnippetText)">
            <Check v-if="copiedKey === 'snippet'" class="size-3.5 text-[#0f7643]" />
            <Copy v-else class="size-3.5" />
            {{ copiedKey === 'snippet' ? t('integrations.copied') : t('integrations.copy') }}
          </Button>
        </div>

        <div class="flex flex-wrap gap-1.5 mb-3">
          <Button
            size="sm"
            :variant="activeSnippet === 'grok-python' ? 'default' : 'outline'"
            @click="activeSnippet = 'grok-python'"
            >{{ t('integrations.tabGrokPython') }}</Button
          >
          <Button
            size="sm"
            :variant="activeSnippet === 'grok-vercel' ? 'default' : 'outline'"
            @click="activeSnippet = 'grok-vercel'"
            >{{ t('integrations.tabGrokVercel') }}</Button
          >
          <Button
            size="sm"
            :variant="activeSnippet === 'mcp-json' ? 'default' : 'outline'"
            @click="activeSnippet = 'mcp-json'"
            >{{ t('integrations.tabMcpJson') }}</Button
          >
        </div>

        <pre
          class="overflow-x-auto rounded-xl border border-emerald-500/15 bg-[#0f1e14] p-4 text-xs leading-relaxed text-[#e6f2ea]"
        ><code>{{ activeSnippetText }}</code></pre>
      </div>
    </div>
  </section>
</template>
