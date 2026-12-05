<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowLeft,
  BookmarkPlus,
  BookMarked,
  BookOpenText,
  ChevronLeft,
  ChevronRight,
  Info,
  ListTree,
  Loader2,
  NotebookPen,
  Palette,
  RefreshCw,
  RotateCcw,
  Send,
  Sparkles,
  X,
  ZoomIn,
  ZoomOut,
} from '@lucide/vue'
import { aiApi, bookmarksApi, booksApi, notesApi, pagesApi, readingApi } from '@/services/api'
import type { AiChatMessage, AiStatus, PageIllustration } from '@/services/api'
import { installCachedCjkFont } from '@/services/font-cache'
import Viewer from 'viewerjs'
import 'viewerjs/dist/viewer.css'
import { parseLayoutPreference, reflowText, resolveLayoutMode } from '@/lib/reflow'
import type { LayoutPreference } from '@/lib/reflow'
import type {
  BookPageRecord,
  BookRecord,
  BookmarkRecord,
  BookTocItem,
  NoteRecord,
} from '@/types/models'
import Button from '@/components/ui/Button.vue'
import Textarea from '@/components/ui/Textarea.vue'
import Badge from '@/components/ui/Badge.vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const props = defineProps<{ id: string }>()
const router = useRouter()
const route = useRoute()
const book = ref<BookRecord | null>(null)
const pages = ref<BookPageRecord[]>([])
const bookmarks = ref<BookmarkRecord[]>([])
const notes = ref<NoteRecord[]>([])
const page = ref(1)
const pageJump = ref('')
const noteText = ref('')
const activeSidePanel = ref<'index' | 'bookmarks' | 'notes' | 'grok' | null>(null)
const aiStatus = ref<AiStatus | null>(null)
const aiAccountKeyInput = ref('')
const aiSavingKey = ref(false)
const aiQuestion = ref('')
const aiLoading = ref(false)
const aiError = ref('')
const aiSavedIdx = ref<number | null>(null)
interface GrokTurn {
  role: 'user' | 'assistant'
  content: string
  pages?: number[]
  model?: string
}
const aiMessages = ref<GrokTurn[]>([])
const loading = ref(true)
const error = ref('')
const ZOOM_STORAGE_KEY = 'ebook-reader-zoom'
const LAYOUT_STORAGE_KEY = 'ebook-reader-layout'
const THEME_STORAGE_KEY = 'ebook-reader-theme'

type ReaderTheme = 'paper' | 'ink' | 'midnight' | 'coffee' | 'oled'
interface ReaderThemeOption {
  id: ReaderTheme
  name: string
  description: string
  page: string
  text: string
}

const readerThemes: ReaderThemeOption[] = [
  {
    id: 'paper',
    name: t('theme.paper'),
    description: t('theme.paperDesc'),
    page: '#ffffff',
    text: '#142217',
  },
  {
    id: 'ink',
    name: t('theme.ink'),
    description: t('theme.inkDesc'),
    page: '#1b211d',
    text: '#dbe5dc',
  },
  {
    id: 'midnight',
    name: t('theme.midnight'),
    description: t('theme.midnightDesc'),
    page: '#131c2b',
    text: '#dbe7f4',
  },
  {
    id: 'coffee',
    name: t('theme.coffee'),
    description: t('theme.coffeeDesc'),
    page: '#29201b',
    text: '#eadaca',
  },
  {
    id: 'oled',
    name: t('theme.oled'),
    description: t('theme.oledDesc'),
    page: '#050505',
    text: '#d8d8d8',
  },
]

function storedReaderTheme(): ReaderTheme {
  const value = window.localStorage.getItem(THEME_STORAGE_KEY)
  return readerThemes.some((theme) => theme.id === value) ? (value as ReaderTheme) : 'paper'
}

function storedZoom() {
  const value = Number(window.localStorage.getItem(ZOOM_STORAGE_KEY))
  return Number.isFinite(value) && value >= 1 && value <= 4 ? value : 1
}
function storedLayoutPreference(): LayoutPreference {
  return parseLayoutPreference(window.localStorage.getItem(LAYOUT_STORAGE_KEY))
}
const narrowViewportQuery = window.matchMedia('(max-width: 768px)')
const narrowViewport = ref(narrowViewportQuery.matches)
const layoutPreference = ref<LayoutPreference>(storedLayoutPreference())
const effectiveLayoutMode = computed(() =>
  resolveLayoutMode(layoutPreference.value, narrowViewport.value),
)
const reflowEnabled = computed(() => effectiveLayoutMode.value === 'reflow')
const zoom = ref(storedZoom())
const readerTheme = ref<ReaderTheme>(storedReaderTheme())
const themeMenuOpen = ref(false)
const startedAt = Date.now()
const parsePollTimer = ref<number | null>(null)
const canAutoSave = ref(false)
const saveTimer = ref<number | null>(null)
const saveQueued = ref(false)
const readerFrame = ref<HTMLIFrameElement | null>(null)
const rawPageHtml = ref('')
const pageHtml = ref('')
const pageHtmlLoading = ref(false)
const pageBackdropUrl = ref('')
const staleBackdropUrls: string[] = []
let backdropRequestId = 0
let mediaRequestId = 0
const pageIllustrations = ref<PageIllustration[]>([])
const illustrationsLoading = ref(false)
const imagePreviewEl = ref<HTMLImageElement | null>(null)
const expandedImage = ref('')
let imageViewer: Viewer | null = null
let pageHtmlRequestId = 0
let illustrationsRequestId = 0

const chromeVisible = ref(true)
const pageViewport = ref<HTMLElement | null>(null)
let touchStartX = 0
let touchStartY = 0

function isInteractiveReaderTarget(target: EventTarget | null) {
  const el = target as HTMLElement | null
  return !!el?.closest('a, button, input, textarea, select, aside, .reader-chrome')
}

function toggleChrome() {
  chromeVisible.value = !chromeVisible.value
}

function openExpandedImage(src: string) {
  const el = imagePreviewEl.value
  if (!el) return
  imageViewer?.destroy()
  expandedImage.value = src
  el.src = src
  imageViewer = new Viewer(el, {
    toolbar: false,
    navbar: false,
    title: false,
    transition: false,
    rotatable: false,
    scalable: false,
    keyboard: false,
  })
  el.addEventListener('hidden', () => (expandedImage.value = ''), { once: true })
  imageViewer.show()
}

function closeExpandedImage() {
  imageViewer?.hide()
  expandedImage.value = ''
}

function handlePageTap(event: MouseEvent) {
  if (!narrowViewport.value || isInteractiveReaderTarget(event.target)) return
  if (!window.getSelection()?.isCollapsed) return

  const bounds = pageViewport.value?.getBoundingClientRect()
  if (!bounds) return
  const relativeX = (event.clientX - bounds.left) / Math.max(bounds.width, 1)
  if (relativeX < 0.22) {
    prev()
  } else if (relativeX > 0.78) {
    next()
  } else {
    toggleChrome()
  }
}

function onTouchStart(event: TouchEvent) {
  if (!narrowViewport.value || isInteractiveReaderTarget(event.target)) return
  const touch = event.changedTouches[0]
  if (!touch) return
  touchStartX = touch.clientX
  touchStartY = touch.clientY
}

function onTouchEnd(event: TouchEvent) {
  if (!narrowViewport.value || isInteractiveReaderTarget(event.target)) return
  const touch = event.changedTouches[0]
  if (!touch) return

  const deltaX = touch.clientX - touchStartX
  const deltaY = touch.clientY - touchStartY
  if (Math.abs(deltaX) < 64 || Math.abs(deltaX) <= Math.abs(deltaY) * 1.25) return
  event.preventDefault()
  if (deltaX < 0) {
    next()
  } else {
    prev()
  }
}

interface TocDisplayItem {
  title: string
  page: number
  level: number
}

const currentPage = computed(() => pages.value.find((item) => item.page_number === page.value))
const reflowBlocks = computed(() => reflowText(currentPage.value?.text))
const reflowItems = computed(() => {
  const count = reflowBlocks.value.length
  return [
    ...reflowBlocks.value.map((block, index) => ({ ...block, order: (index + 1) / (count + 1) })),
    ...pageIllustrations.value.map((image, index) => ({
      kind: 'image' as const,
      image,
      order: image.top + index / 10000,
    })),
  ].sort((a, b) => a.order - b.order)
})
const pageCount = computed(() => book.value?.page_count || pages.value.length || 1)
const canRenderPage = computed(() => book.value?.parse_status === 'completed')
const iframeHeight = ref(800)
function handleMessage(event: MessageEvent) {
  if (event.data && event.data.type === 'ebook-reader-page-height') {
    iframeHeight.value = event.data.height
  }
}
async function applyCachedFontToFrame() {
  const frame = readerFrame.value
  const doc = frame?.contentDocument
  if (!frame || !doc) return
  doc.addEventListener('mousemove', onFrameMousemove)
  doc.addEventListener('keydown', onGlobalKeydown)
  try {
    await installCachedCjkFont(doc, true)
    window.setTimeout(() => frame.contentWindow?.dispatchEvent(new Event('resize')), 0)
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('reader.fontFailed')
  }
}
function clearPageBackdrop() {
  // Do not revoke yet: the iframe may still show the previous page until the
  // new document is composed. Revoke after the swap to avoid a blank flash.
  if (pageBackdropUrl.value) staleBackdropUrls.push(pageBackdropUrl.value)
  pageBackdropUrl.value = ''
}
function revokeStaleBackdrops() {
  while (staleBackdropUrls.length) URL.revokeObjectURL(staleBackdropUrls.pop()!)
}
// PDF.js-style text layer: the rendered page PNG supplies every visual
// (vector table rules, decorative glyphs, embedded subset fonts that MuPDF
// HTML cannot express) while the invisible text runs stay selectable.
// The invisible runs use fallback fonts, so selection shows only the
// highlight band; rendering the glyphs would expose the drift.
function composePageDocument() {
  const html = rawPageHtml.value
  if (!html) return ''
  const url = pageBackdropUrl.value
  if (!url) return html
  const style =
    '<style id="reader-backdrop-style">\n' +
    `div[id^="page"] { background: #fff url("${url}") no-repeat top left / 100% 100%; }\n` +
    'div[id^="page"] p, div[id^="page"] p * { color: transparent !important; }\n' +
    'div[id^="page"] ::selection { color: transparent; background: rgba(50, 100, 220, 0.35); }\n' +
    'div[id^="page"] img { opacity: 0; z-index: 5; }\n' +
    '</style>'
  const idx = html.indexOf('</head>')
  return idx === -1 ? style + html : html.slice(0, idx) + style + html.slice(idx)
}
async function loadPageBackdrop() {
  const requestId = ++backdropRequestId
  const currentBook = book.value
  if (!canRenderPage.value || !currentBook || reflowEnabled.value) {
    clearPageBackdrop()
    return
  }
  try {
    const blob = await booksApi.fetchPageImage(currentBook.id, page.value)
    if (requestId === backdropRequestId) {
      clearPageBackdrop()
      pageBackdropUrl.value = URL.createObjectURL(blob)
    }
  } catch {
    // No backdrop: the plain HTML text stays visible as a fallback.
    if (requestId === backdropRequestId) clearPageBackdrop()
  }
}
async function loadPageHtml() {
  const requestId = ++pageHtmlRequestId
  const currentBook = book.value
  if (!canRenderPage.value || !currentBook || reflowEnabled.value) {
    rawPageHtml.value = ''
    return
  }
  error.value = ''
  try {
    const html = await booksApi.fetchPageHtml(currentBook.id, page.value)
    if (requestId === pageHtmlRequestId) rawPageHtml.value = html
  } catch (err) {
    if (requestId === pageHtmlRequestId) {
      rawPageHtml.value = ''
      error.value = err instanceof Error ? err.message : t('reader.pageFailed')
    }
  }
}
async function loadPageIllustrations() {
  const requestId = ++illustrationsRequestId
  const currentBook = book.value
  if (!canRenderPage.value || !currentBook) {
    pageIllustrations.value = []
    illustrationsLoading.value = false
    return
  }
  illustrationsLoading.value = true
  try {
    const images = await booksApi.fetchPageIllustrations(currentBook.id, page.value)
    if (requestId === illustrationsRequestId) pageIllustrations.value = images
  } catch (err) {
    if (requestId === illustrationsRequestId) {
      pageIllustrations.value = []
      error.value = err instanceof Error ? err.message : t('reader.illustFailed')
    }
  } finally {
    if (requestId === illustrationsRequestId) illustrationsLoading.value = false
  }
}
async function loadPageMedia() {
  const requestId = ++mediaRequestId
  pageHtmlLoading.value = true
  await Promise.all([loadPageHtml(), loadPageIllustrations(), loadPageBackdrop()])
  if (requestId !== mediaRequestId) return
  // Assign the iframe document only after text layer and backdrop are both
  // ready, so the page paints fully formed instead of flashing raw text
  // first and snapping to the PNG-backed view when the image lands.
  pageHtml.value = reflowEnabled.value ? '' : composePageDocument()
  pageHtmlLoading.value = false
  revokeStaleBackdrops()
}
const tocItems = computed<TocDisplayItem[]>(() => {
  const result: TocDisplayItem[] = []
  const walk = (items: BookTocItem[] = [], fallbackLevel = 1) => {
    for (const item of items) {
      result.push({
        title: item.title || t('common.pageN', { n: item.page }),
        page: item.page || 1,
        level: item.level || fallbackLevel,
      })
      if (item.children?.length) walk(item.children, (item.level || fallbackLevel) + 1)
    }
  }
  walk(book.value?.toc || [])
  return result
})
const pageIndexItems = computed(() =>
  pages.value.map((item) => ({
    title:
      item.text?.replace(/\s+/g, ' ').trim().slice(0, 42) ||
      t('common.pageN', { n: item.page_number }),
    page: item.page_number,
    level: 1,
  })),
)
const navigationItems = computed(() =>
  tocItems.value.length ? tocItems.value : pageIndexItems.value,
)
const navigationTitle = computed(() =>
  tocItems.value.length ? t('reader.navToc') : t('reader.navPages'),
)
const sidePanelTitle = computed(() =>
  activeSidePanel.value === 'index'
    ? navigationTitle.value
    : activeSidePanel.value === 'bookmarks'
      ? t('reader.bookmarks')
      : activeSidePanel.value === 'notes'
        ? t('reader.notes')
        : activeSidePanel.value === 'grok'
          ? t('reader.grokTitle')
          : '',
)
function clampPage(target: number) {
  return Math.min(pageCount.value, Math.max(1, target))
}
const statusText = (status: string) =>
  ({
    pending: t('status.pending'),
    processing: t('status.processing'),
    completed: t('status.completed'),
    failed: t('status.failed'),
  })[status] || status
function initialPage() {
  const queryPage = Number(route.query.page)
  return clampPage(
    Number.isFinite(queryPage) && queryPage >= 1 ? queryPage : book.value?.current_page || 1,
  )
}

function updateChromeVisibility(clientY: number) {
  if (narrowViewport.value) return
  if (activeSidePanel.value) {
    chromeVisible.value = true
    return
  }
  const viewportHeight = window.innerHeight
  if (clientY < 72 || clientY > viewportHeight - 96) {
    chromeVisible.value = true
  } else {
    chromeVisible.value = false
  }
}
function onSectionMousemove(event: MouseEvent) {
  if (narrowViewport.value) return
  updateChromeVisibility(event.clientY)
}
function onFrameMousemove(event: MouseEvent) {
  const rect = readerFrame.value?.getBoundingClientRect()
  if (!rect) return
  updateChromeVisibility(rect.top + event.clientY)
}
function onWindowMouseLeave() {
  if (narrowViewport.value || activeSidePanel.value) return
  chromeVisible.value = false
}

async function load() {
  if (parsePollTimer.value !== null) {
    window.clearInterval(parsePollTimer.value)
    parsePollTimer.value = null
  }
  canAutoSave.value = false
  saveQueued.value = false
  if (saveTimer.value !== null) {
    window.clearTimeout(saveTimer.value)
    saveTimer.value = null
  }
  loading.value = true
  error.value = ''
  try {
    book.value = await booksApi.detail(props.id)
    pages.value = await pagesApi.list(props.id)
    bookmarks.value = await bookmarksApi.list(props.id)
    notes.value = await notesApi.list(props.id)
    page.value = initialPage()
    await loadPageMedia()
    if (book.value.parse_status === 'pending' || book.value.parse_status === 'processing') {
      parsePollTimer.value = window.setInterval(async () => {
        try {
          const latest = await booksApi.detail(props.id)
          book.value = latest
          if (latest.parse_status === 'completed' || latest.parse_status === 'failed') {
            if (parsePollTimer.value !== null) {
              window.clearInterval(parsePollTimer.value)
              parsePollTimer.value = null
            }
            pages.value = await pagesApi.list(props.id)
            bookmarks.value = await bookmarksApi.list(props.id)
            notes.value = await notesApi.list(props.id)
            await loadPageMedia()
          }
        } catch (err) {
          error.value = err instanceof Error ? err.message : t('reader.refreshStatusFailed')
        }
      }, 2000)
    }
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('reader.loadFailed')
  } finally {
    loading.value = false
    canAutoSave.value = true
  }
}
function goToPage(target: number) {
  page.value = clampPage(target)
}
function prev() {
  goToPage(page.value - 1)
}
function next() {
  goToPage(page.value + 1)
}
function jumpToPage() {
  const target = Number(pageJump.value)
  if (Number.isFinite(target) && target >= 1) goToPage(target)
  pageJump.value = ''
}
function isEditableTarget(target: EventTarget | null) {
  const el = target as HTMLElement | null
  return (
    !!el &&
    (el.tagName === 'INPUT' ||
      el.tagName === 'TEXTAREA' ||
      el.tagName === 'SELECT' ||
      el.isContentEditable)
  )
}
function onGlobalKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && expandedImage.value) {
    closeExpandedImage()
    return
  }
  if (event.key === 'Escape' && activeSidePanel.value) {
    activeSidePanel.value = null
    return
  }
  if (expandedImage.value) return
  if (isEditableTarget(event.target)) return
  if (event.key === 'ArrowLeft' || event.key === 'PageUp') {
    event.preventDefault()
    prev()
  } else if (event.key === 'ArrowRight' || event.key === 'PageDown' || event.key === ' ') {
    event.preventDefault()
    next()
  }
}
function toggleSidePanel(panel: 'index' | 'bookmarks' | 'notes' | 'grok') {
  activeSidePanel.value = activeSidePanel.value === panel ? null : panel
  if (activeSidePanel.value === 'grok' && !aiStatus.value) {
    void loadAiStatus()
  }
}

async function loadAiStatus() {
  try {
    aiStatus.value = await aiApi.status()
  } catch {
    // Non-fatal: panel still works with BYOK session key
  }
}

async function saveAccountAiKey() {
  const key = aiAccountKeyInput.value.trim()
  if (!key || aiSavingKey.value) return
  aiSavingKey.value = true
  aiError.value = ''
  try {
    aiStatus.value = await aiApi.saveSettings({ api_key: key })
    aiAccountKeyInput.value = ''
  } catch (err) {
    aiError.value = err instanceof Error ? err.message : t('reader.grokFailed')
  } finally {
    aiSavingKey.value = false
  }
}

async function askGrok(presetPrompt?: string) {
  if (!book.value || aiLoading.value) return
  const question = (presetPrompt ?? aiQuestion.value).trim()
  if (!question) return
  if (!presetPrompt) aiQuestion.value = ''
  aiError.value = ''

  const selected = window.getSelection?.()?.toString().trim() || ''
  const history: AiChatMessage[] = aiMessages.value.slice(-10).map((m) => ({
    role: m.role,
    content: m.content,
  }))
  aiMessages.value.push({ role: 'user', content: question })
  aiLoading.value = true

  try {
    const res = await aiApi.chat({
      book_id: book.value.id,
      page_number: page.value,
      question,
      selected_text: selected || undefined,
      history,
      api_key: !aiStatus.value?.configured
        ? aiAccountKeyInput.value.trim() || undefined
        : undefined,
    })
    aiMessages.value.push({
      role: 'assistant',
      content: res.answer,
      pages: res.context_pages,
      model: res.model,
    })
  } catch (err) {
    aiError.value = err instanceof Error ? err.message : t('reader.grokFailed')
  } finally {
    aiLoading.value = false
  }
}

async function saveGrokReplyToNotes(content: string, idx: number) {
  if (!book.value) return
  try {
    const created = await notesApi.create(book.value.id, page.value, `[Ask Grok]\n${content}`)
    notes.value = [created, ...notes.value]
    aiSavedIdx.value = idx
    window.setTimeout(() => {
      if (aiSavedIdx.value === idx) aiSavedIdx.value = null
    }, 1800)
  } catch (err) {
    aiError.value = err instanceof Error ? err.message : t('reader.saveFailed')
  }
}
function resetZoom() {
  zoom.value = 1
}
function selectReaderTheme(theme: ReaderTheme) {
  readerTheme.value = theme
  themeMenuOpen.value = false
}
function toggleLayoutMode() {
  layoutPreference.value = reflowEnabled.value ? 'original' : 'reflow'
  window.localStorage.setItem(LAYOUT_STORAGE_KEY, layoutPreference.value)
}
function showOriginalPage() {
  layoutPreference.value = 'original'
  window.localStorage.setItem(LAYOUT_STORAGE_KEY, layoutPreference.value)
}
function zoomIn() {
  zoom.value = Math.min(4, Number((zoom.value + 0.25).toFixed(2)))
}
function zoomOut() {
  zoom.value = Math.max(1, Number((zoom.value - 0.25).toFixed(2)))
}
function onSectionClick(event: MouseEvent) {
  if (narrowViewport.value) return
  const target = event.target as HTMLElement
  if (
    target.closest('.reader-page') ||
    target.closest('.reader-chrome') ||
    target.closest('aside')
  ) {
    return
  }
  const clickX = event.clientX
  const middleX = window.innerWidth / 2
  if (clickX < middleX) {
    prev()
  } else {
    next()
  }
}
async function saveProgress() {
  if (!book.value) return
  const safePage = clampPage(page.value)
  if (safePage !== page.value) {
    page.value = safePage
  }
  await booksApi.update(book.value.id, {
    current_page: safePage,
    last_read_at: new Date().toISOString(),
  } as Partial<BookRecord>)
  await readingApi.upsert(
    book.value.id,
    safePage,
    pageCount.value,
    Math.round((Date.now() - startedAt) / 1000),
  )
}
function scheduleSaveProgress() {
  if (!canAutoSave.value || !book.value) return
  saveQueued.value = true
  if (saveTimer.value !== null) {
    window.clearTimeout(saveTimer.value)
  }
  saveTimer.value = window.setTimeout(async () => {
    saveTimer.value = null
    if (!saveQueued.value) return
    saveQueued.value = false
    try {
      await saveProgress()
    } catch (err) {
      error.value = err instanceof Error ? err.message : t('reader.progressFailed')
    }
  }, 350)
}
async function addBookmark() {
  if (!book.value) return
  try {
    await bookmarksApi.create(
      book.value.id,
      page.value,
      t('common.pageN', { n: page.value }),
      currentPage.value?.text?.slice(0, 80) || '',
    )
    bookmarks.value = await bookmarksApi.list(book.value.id)
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('reader.bookmarkFailed')
  }
}
async function addNote() {
  if (!book.value || !noteText.value.trim()) return
  try {
    await notesApi.create(book.value.id, page.value, noteText.value.trim())
    noteText.value = ''
    notes.value = await notesApi.list(book.value.id)
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('reader.saveFailed')
  }
}

watch(page, () => {
  scheduleSaveProgress()
  closeExpandedImage()
  if (!loading.value) void loadPageMedia()
  if (narrowViewport.value) {
    window.scrollTo({ top: 0, left: 0, behavior: 'auto' })
  }
  if (String(page.value) !== String(route.query.page || '')) {
    void router.replace({ query: { ...route.query, page: String(page.value) } })
  }
})
watch(zoom, (value) => {
  window.localStorage.setItem(ZOOM_STORAGE_KEY, String(value))
})
watch(readerTheme, (value) => {
  window.localStorage.setItem(THEME_STORAGE_KEY, value)
})
watch(effectiveLayoutMode, () => {
  void loadPageMedia()
})
watch(activeSidePanel, (panel) => {
  if (panel) {
    chromeVisible.value = true
  }
})
function onViewportChange(event: MediaQueryListEvent) {
  narrowViewport.value = event.matches
}

onMounted(() => {
  void load()
  narrowViewportQuery.addEventListener('change', onViewportChange)
  window.addEventListener('message', handleMessage)
  window.addEventListener('keydown', onGlobalKeydown)
  window.addEventListener('mouseleave', onWindowMouseLeave)
})
onBeforeUnmount(() => {
  pageHtmlRequestId += 1
  illustrationsRequestId += 1
  if (parsePollTimer.value !== null) window.clearInterval(parsePollTimer.value)
  if (saveTimer.value !== null) window.clearTimeout(saveTimer.value)
  if (saveQueued.value) {
    void saveProgress().catch((err) => {
      error.value = err instanceof Error ? err.message : t('reader.progressFailed')
    })
  }
  narrowViewportQuery.removeEventListener('change', onViewportChange)
  imageViewer?.destroy()
  backdropRequestId += 1
  clearPageBackdrop()
  window.removeEventListener('message', handleMessage)
  window.removeEventListener('keydown', onGlobalKeydown)
  window.removeEventListener('mouseleave', onWindowMouseLeave)
})
</script>

<template>
  <section
    class="reader-surface min-h-dvh select-none"
    :data-reader-theme="readerTheme"
    @mousemove="onSectionMousemove"
    @click="onSectionClick"
  >
    <div
      v-if="error"
      role="alert"
      class="fixed left-1/2 top-4 z-[60] flex w-[calc(100%-2rem)] max-w-lg -translate-x-1/2 items-center justify-between gap-2 rounded-xl border border-red-200 bg-red-50 p-3 text-sm font-semibold text-red-700 shadow-lg"
    >
      <span>{{ error }}</span>
      <Button size="sm" variant="outline" @click="load">{{ t('common.retry') }}</Button>
    </div>

    <Transition name="reader-chrome">
      <header
        v-if="chromeVisible"
        class="reader-chrome reader-chrome--top fixed left-1/2 top-3 z-40 flex w-[calc(100%-1.5rem)] max-w-5xl -translate-x-1/2 flex-wrap items-center gap-x-1 gap-y-2 px-2 py-1.5"
      >
        <Button variant="ghost" size="sm" @click="router.push('/books')"
          ><ArrowLeft data-icon="inline-start" />{{ t('reader.backToLibrary') }}</Button
        >
        <strong class="reader-title min-w-0 flex-1 truncate px-1 text-sm text-[#142217]">{{
          book?.title || t('reader.bookReading')
        }}</strong>
        <Button
          variant="ghost"
          size="sm"
          class="reader-theme-trigger px-2 md:hidden"
          :title="t('reader.theme')"
          :aria-label="t('reader.pickTheme')"
          :aria-expanded="themeMenuOpen"
          @click="themeMenuOpen = !themeMenuOpen"
          ><Palette data-icon="inline-start"
        /></Button>
        <Badge
          v-if="book"
          class="reader-status"
          :tone="
            book.parse_status === 'completed'
              ? 'green'
              : book.parse_status === 'failed'
                ? 'red'
                : 'amber'
          "
          >{{ statusText(book.parse_status) }}</Badge
        >
        <div class="reader-tools flex items-center gap-1">
          <Button
            variant="ghost"
            size="sm"
            class="px-2"
            :title="t('reader.refresh')"
            :aria-label="t('reader.refresh')"
            @click="load"
            ><RefreshCw data-icon="inline-start"
          /></Button>
          <Button
            v-if="book"
            variant="ghost"
            size="sm"
            class="px-2"
            :title="t('reader.bookInfo')"
            :aria-label="t('reader.bookInfo')"
            @click="router.push(`/books/${book.id}/info`)"
            ><Info data-icon="inline-start"
          /></Button>
        </div>
        <div class="flex items-center">
          <Button
            variant="ghost"
            size="sm"
            class="px-2"
            :title="t('reader.zoomOut')"
            :aria-label="t('reader.zoomOut')"
            @click="zoomOut"
            ><ZoomOut data-icon="inline-start"
          /></Button>
          <span class="reader-zoom-value w-10 text-center text-xs font-bold text-[#384c3d]"
            >{{ Math.round(zoom * 100) }}%</span
          >
          <Button
            variant="ghost"
            size="sm"
            class="px-2"
            :title="t('reader.zoomIn')"
            :aria-label="t('reader.zoomIn')"
            @click="zoomIn"
            ><ZoomIn data-icon="inline-start"
          /></Button>
          <Button
            variant="ghost"
            size="sm"
            class="reader-reset-zoom px-2"
            :title="t('reader.resetZoom')"
            :aria-label="t('reader.resetZoom')"
            @click="resetZoom"
            ><RotateCcw data-icon="inline-start"
          /></Button>
          <Button
            variant="ghost"
            size="sm"
            :class="reflowEnabled ? 'bg-[#dcebdc]' : ''"
            :aria-pressed="reflowEnabled"
            :title="reflowEnabled ? t('reader.toOriginal') : t('reader.toReflow')"
            @click="toggleLayoutMode"
            ><BookOpenText data-icon="inline-start" /><span class="reader-layout-label">{{
              reflowEnabled ? t('reader.reflow') : t('reader.original')
            }}</span></Button
          >
        </div>
        <div class="flex items-center gap-1">
          <Button
            variant="ghost"
            size="sm"
            :class="activeSidePanel === 'index' ? 'bg-[#dcebdc]' : ''"
            :aria-pressed="activeSidePanel === 'index'"
            @click="toggleSidePanel('index')"
            ><ListTree data-icon="inline-start" />{{ t('reader.toc') }}</Button
          >
          <Button
            variant="ghost"
            size="sm"
            :class="activeSidePanel === 'bookmarks' ? 'bg-[#dcebdc]' : ''"
            :aria-pressed="activeSidePanel === 'bookmarks'"
            @click="toggleSidePanel('bookmarks')"
            ><BookMarked data-icon="inline-start" />{{ t('reader.bookmarks') }}</Button
          >
          <Button
            variant="ghost"
            size="sm"
            :class="activeSidePanel === 'notes' ? 'bg-[#dcebdc]' : ''"
            :aria-pressed="activeSidePanel === 'notes'"
            @click="toggleSidePanel('notes')"
            ><NotebookPen data-icon="inline-start" />{{ t('reader.notes') }}</Button
          >
          <Button
            variant="ghost"
            size="sm"
            :class="activeSidePanel === 'grok' ? 'bg-[#dcebdc]' : ''"
            :aria-pressed="activeSidePanel === 'grok'"
            @click="toggleSidePanel('grok')"
            ><Sparkles data-icon="inline-start" />{{ t('reader.grok') }}</Button
          >
        </div>
      </header>
    </Transition>

    <Transition name="reader-chrome">
      <div
        v-if="themeMenuOpen && narrowViewport"
        class="reader-chrome reader-theme-menu fixed left-1/2 top-[4.25rem] z-50 grid w-[calc(100%-1.5rem)] -translate-x-1/2 grid-cols-5 gap-1.5 p-2"
        role="group"
        :aria-label="t('reader.theme')"
      >
        <button
          v-for="theme in readerThemes"
          :key="theme.id"
          type="button"
          class="reader-theme-option"
          :class="{ 'reader-theme-option--active': readerTheme === theme.id }"
          :aria-pressed="readerTheme === theme.id"
          @click="selectReaderTheme(theme.id)"
        >
          <span
            class="reader-theme-swatch"
            :style="{ background: theme.page, color: theme.text }"
            aria-hidden="true"
            >{{ t('reader.themeSwatch') }}</span
          >
          <strong>{{ theme.name }}</strong>
          <small>{{ theme.description }}</small>
        </button>
      </div>
    </Transition>

    <div v-if="loading" class="reader-column px-3 pt-24">
      <div class="panel flex items-center gap-2 text-[#384c3d]">
        <Loader2 class="size-4 animate-spin" />{{ t('reader.opening') }}
      </div>
    </div>

    <main
      ref="pageViewport"
      v-else-if="book"
      class="reader-column px-3 pb-32 pt-20"
      @touchstart.passive="onTouchStart"
      @touchend="onTouchEnd"
      @click="handlePageTap"
    >
      <div v-if="book.parse_status !== 'completed'" class="panel mb-4 text-sm text-[#384c3d]">
        {{ t('reader.notParsed') }}
      </div>
      <article
        v-if="canRenderPage && reflowEnabled && (reflowItems.length || illustrationsLoading)"
        class="reader-page reader-reflow-page select-text"
        :style="{
          fontSize: `clamp(${16 * zoom}px, calc(${14 * zoom}px + 1vw), ${18 * zoom}px)`,
        }"
      >
        <template v-for="(item, index) in reflowItems" :key="`${item.kind}-${index}`">
          <button
            v-if="item.kind === 'image'"
            type="button"
            class="reader-reflow-image"
            :aria-label="t('reader.expandIllustration')"
            @click.stop="openExpandedImage(item.image.src)"
          >
            <img :src="item.image.src" :alt="t('reader.illustration')" />
          </button>
          <h2 v-else-if="item.kind === 'heading'" class="reader-reflow-heading">
            {{ item.text }}
          </h2>
          <p v-else class="reader-reflow-paragraph">{{ item.text }}</p>
        </template>
        <div
          v-if="illustrationsLoading"
          class="flex items-center justify-center gap-2 py-4 text-sm"
        >
          <Loader2 class="size-4 animate-spin" />{{ t('reader.loadingIllustrations') }}
        </div>
      </article>
      <div
        v-else-if="canRenderPage && reflowEnabled"
        class="reader-page reader-reflow-page flex min-h-72 select-text flex-col items-center justify-center gap-4 text-center"
      >
        <p class="text-sm text-[#384c3d]">{{ t('reader.noReflowText') }}</p>
        <Button variant="outline" size="sm" @click="showOriginalPage">{{
          t('reader.viewOriginal')
        }}</Button>
      </div>
      <div
        v-else-if="canRenderPage"
        class="reader-zoom-stage"
        :style="{ height: `${iframeHeight * zoom}px` }"
      >
        <div
          class="reader-page reader-image-frame"
          :style="{ transform: `scale(${zoom})`, transformOrigin: 'top center' }"
        >
          <iframe
            ref="readerFrame"
            :srcdoc="pageHtml"
            :title="t('reader.pageContent')"
            sandbox="allow-scripts allow-same-origin"
            class="w-full border-0 bg-white"
            :style="{ height: iframeHeight + 'px' }"
            @load="applyCachedFontToFrame"
          ></iframe>
          <button
            v-for="(illustration, index) in pageIllustrations"
            v-show="pageHtml"
            :key="index"
            type="button"
            class="reader-illustration-hotspot"
            :style="{
              left: `${illustration.left * 100}%`,
              top: `${illustration.top * 100}%`,
              width: `${illustration.width * 100}%`,
              height: `${illustration.height * 100}%`,
            }"
            :aria-label="t('reader.expandIllustration')"
            @click.stop="openExpandedImage(illustration.src)"
          />
          <div
            v-if="pageHtmlLoading"
            class="absolute inset-0 z-10 flex min-h-72 items-center justify-center gap-2 bg-white/75 text-sm font-semibold text-[#384c3d]"
          >
            <Loader2 class="size-4 animate-spin" />{{ t('reader.loadingPage') }}
          </div>
        </div>
      </div>
      <div v-else class="panel text-sm text-[#384c3d]">{{ t('reader.waitForParse') }}</div>
    </main>

    <img
      ref="imagePreviewEl"
      :alt="t('reader.zoomedImage')"
      class="reader-viewer-source"
      :src="expandedImage"
    />

    <Transition name="reader-chrome">
      <div
        v-if="chromeVisible && book && !loading"
        class="reader-chrome reader-chrome--bottom fixed bottom-[calc(1rem+env(safe-area-inset-bottom))] left-1/2 z-40 flex -translate-x-1/2 items-center gap-1.5 px-2 py-1.5"
      >
        <Button
          variant="ghost"
          size="sm"
          class="px-2"
          :disabled="page <= 1"
          :aria-label="t('reader.prevPage')"
          :title="t('reader.prevPage')"
          @click="prev"
          ><ChevronLeft data-icon="inline-start"
        /></Button>
        <strong class="whitespace-nowrap px-1 text-xs text-[#142217]"
          >{{ page }} / {{ pageCount }}</strong
        >
        <Button
          variant="ghost"
          size="sm"
          class="px-2"
          :disabled="page >= pageCount"
          :aria-label="t('reader.nextPage')"
          :title="t('reader.nextPage')"
          @click="next"
          ><ChevronRight data-icon="inline-start"
        /></Button>
        <input
          v-model="pageJump"
          type="number"
          min="1"
          :max="pageCount"
          class="h-8 w-16 rounded-md border border-input bg-white px-2 text-center text-xs"
          :placeholder="String(page)"
          :aria-label="t('reader.jumpTo')"
          @keyup.enter="jumpToPage"
        />
      </div>
    </Transition>

    <Transition name="reader-scrim">
      <div
        v-if="activeSidePanel"
        class="fixed inset-0 z-40 bg-slate-950/20"
        @click="activeSidePanel = null"
      />
    </Transition>

    <Transition name="reader-drawer">
      <aside
        v-if="activeSidePanel"
        class="reader-side-panel fixed inset-y-0 right-0 z-50 flex w-[min(340px,92vw)] select-text flex-col border-l border-[#cbe0bf] bg-[#f8faf4] p-4 shadow-2xl"
      >
        <div class="mb-3 flex items-center justify-between gap-2">
          <h2 class="font-extrabold text-[#142217]">{{ sidePanelTitle }}</h2>
          <Button
            variant="ghost"
            size="sm"
            class="px-2"
            :title="t('reader.collapsePanel')"
            :aria-label="t('reader.collapsePanelAria')"
            @click="activeSidePanel = null"
            ><X data-icon="inline-start"
          /></Button>
        </div>
        <div class="min-h-0 flex-1 overflow-y-auto">
          <template v-if="activeSidePanel === 'index'">
            <div class="mb-3 flex items-center justify-between gap-2">
              <p class="text-xs text-[#384c3d]">
                {{ tocItems.length ? t('reader.tocBuiltin') : t('reader.tocGenerated') }}
              </p>
              <Badge tone="slate">{{ navigationItems.length }}</Badge>
            </div>
            <div v-if="!navigationItems.length" class="text-sm text-[#384c3d]">
              {{ t('reader.tocEmpty') }}
            </div>
            <div v-else class="flex flex-col gap-1.5">
              <button
                v-for="item in navigationItems"
                :key="`${item.page}-${item.title}`"
                class="rounded-lg border border-transparent px-3 py-2 text-left text-sm transition hover:border-[#cbe0bf] hover:bg-[#edf3e8]"
                :class="
                  item.page === page
                    ? 'border-[#15803d] bg-[#edf3e8] font-extrabold text-[#14532d]'
                    : 'text-[#384c3d]'
                "
                :style="{ paddingLeft: `${Math.min(item.level - 1, 4) * 14 + 12}px` }"
                @click="goToPage(item.page)"
              >
                <span class="block truncate">{{ item.title }}</span>
                <span class="text-xs text-[#64748b]">{{
                  t('common.pageN', { n: item.page })
                }}</span>
              </button>
            </div>
          </template>

          <template v-else-if="activeSidePanel === 'bookmarks'">
            <div class="mb-3 flex items-center justify-end">
              <Button size="sm" @click="addBookmark"
                ><BookmarkPlus data-icon="inline-start" />{{ t('reader.addBookmark') }}</Button
              >
            </div>
            <div v-if="!bookmarks.length" class="text-sm text-[#384c3d]">
              {{ t('reader.noBookmarks') }}
            </div>
            <div v-else class="flex flex-col gap-2">
              <button
                v-for="mark in bookmarks"
                :key="mark.id"
                class="block w-full rounded-lg border border-[#cbe0bf] bg-white p-3 text-left text-sm hover:bg-[#edf3e8]"
                @click="goToPage(mark.page_number)"
              >
                <strong>{{ t('common.pageN', { n: mark.page_number }) }}</strong>
                <p class="line-clamp-2 text-[#384c3d]">{{ mark.note }}</p>
              </button>
            </div>
          </template>

          <template v-else-if="activeSidePanel === 'notes'">
            <Textarea v-model="noteText" :placeholder="t('reader.notePlaceholder')" />
            <Button class="mt-2 w-full" size="sm" @click="addNote">{{
              t('reader.saveNote')
            }}</Button>
            <div class="mt-4 flex flex-col gap-2">
              <article
                v-for="note in notes"
                :key="note.id"
                class="rounded-lg border border-[#cbe0bf] bg-white p-3 text-sm"
              >
                <strong>{{ t('common.pageN', { n: note.page_number }) }}</strong>
                <p class="mt-1 whitespace-pre-wrap text-[#384c3d]">{{ note.content }}</p>
              </article>
            </div>
          </template>

          <template v-else>
            <div class="flex h-full flex-col gap-3">
              <div class="flex items-center justify-between gap-2 text-xs text-[#384c3d]">
                <span>{{ t('reader.grokSubtitle', { n: page }) }}</span>
                <button
                  v-if="aiMessages.length"
                  type="button"
                  class="font-semibold text-[#0f7643] hover:underline"
                  @click="aiMessages = []"
                >
                  {{ t('reader.grokClearChat') }}
                </button>
              </div>

              <div
                v-if="aiStatus && !aiStatus.configured"
                class="rounded-lg border border-amber-200 bg-amber-50 p-2.5 text-xs text-amber-900"
              >
                <p class="mb-1.5">{{ t('reader.grokKeyNeeded') }}</p>
                <div class="flex items-center gap-1.5">
                  <input
                    v-model="aiAccountKeyInput"
                    type="password"
                    :placeholder="t('reader.grokKeyPlaceholder')"
                    class="h-8 min-w-0 flex-1 rounded-md border border-amber-300 bg-white px-2 text-xs text-[#142217]"
                    @keyup.enter="saveAccountAiKey"
                  />
                  <Button
                    size="sm"
                    type="button"
                    :disabled="aiSavingKey || !aiAccountKeyInput.trim()"
                    @click="saveAccountAiKey"
                  >
                    {{ aiSavingKey ? t('reader.grokSavingKey') : t('reader.grokSaveKey') }}
                  </Button>
                </div>
              </div>
              <div
                v-else-if="aiStatus?.configured"
                class="flex items-center justify-between gap-2 text-[11px] font-semibold text-[#0f7643]"
              >
                <span>{{
                  aiStatus.source === 'user'
                    ? t('reader.grokUserReady', { model: aiStatus.model })
                    : t('reader.grokServerReady', { model: aiStatus.model })
                }}</span>
                <button
                  type="button"
                  class="text-[#384c3d] hover:underline"
                  @click="router.push('/integrations')"
                >
                  {{ t('reader.grokManageSettings') }}
                </button>
              </div>

              <div class="flex flex-wrap gap-1.5">
                <Button
                  size="sm"
                  variant="outline"
                  :disabled="aiLoading"
                  @click="askGrok(t('reader.grokSummarize'))"
                  >{{ t('reader.grokSummarize') }}</Button
                >
                <Button
                  size="sm"
                  variant="outline"
                  :disabled="aiLoading"
                  @click="askGrok(t('reader.grokExplain'))"
                  >{{ t('reader.grokExplain') }}</Button
                >
                <Button
                  size="sm"
                  variant="outline"
                  :disabled="aiLoading"
                  @click="askGrok(t('reader.grokQuestions'))"
                  >{{ t('reader.grokQuestions') }}</Button
                >
              </div>

              <div
                v-if="aiError"
                role="alert"
                class="rounded-lg border border-red-200 bg-red-50 p-2.5 text-xs font-semibold text-red-700"
              >
                {{ aiError }}
              </div>

              <div class="min-h-0 flex-1 space-y-2.5 overflow-y-auto pr-1">
                <p v-if="!aiMessages.length && !aiLoading" class="text-xs text-[#4a5c50]">
                  {{ t('reader.grokEmpty') }}
                </p>
                <div
                  v-for="(msg, idx) in aiMessages"
                  :key="idx"
                  class="rounded-xl p-3 text-xs leading-relaxed"
                  :class="
                    msg.role === 'user'
                      ? 'ml-6 bg-[#dcebdc] font-semibold text-[#142217]'
                      : 'border border-[#cbe0bf] bg-white text-[#142217]'
                  "
                >
                  <p class="whitespace-pre-wrap">{{ msg.content }}</p>
                  <div
                    v-if="msg.role === 'assistant'"
                    class="mt-2 flex items-center justify-between gap-2 border-t border-[#edf3e8] pt-1.5 text-[11px] text-[#4a5c50]"
                  >
                    <span v-if="msg.pages?.length"
                      >p.{{ msg.pages.join(', ') }}{{ msg.model ? ` · ${msg.model}` : '' }}</span
                    >
                    <button
                      type="button"
                      class="font-semibold text-[#0f7643] hover:underline"
                      @click="saveGrokReplyToNotes(msg.content, idx)"
                    >
                      {{
                        aiSavedIdx === idx ? t('reader.grokSavedNote') : t('reader.grokSaveToNotes')
                      }}
                    </button>
                  </div>
                </div>
                <div
                  v-if="aiLoading"
                  class="flex items-center gap-2 rounded-xl border border-[#cbe0bf] bg-white p-3 text-xs text-[#384c3d]"
                >
                  <Loader2 class="size-3.5 animate-spin text-[#0f7643]" />
                  {{ t('reader.grokThinking') }}
                </div>
              </div>

              <form class="flex items-end gap-1.5 pt-1" @submit.prevent="askGrok()">
                <Textarea
                  v-model="aiQuestion"
                  :placeholder="t('reader.grokPlaceholder')"
                  class="min-h-[42px] max-h-24 flex-1 text-xs"
                  @keydown.enter.exact.prevent="askGrok()"
                />
                <Button size="sm" type="submit" :disabled="aiLoading || !aiQuestion.trim()">
                  <Send class="size-3.5" />
                </Button>
              </form>
            </div>
          </template>
        </div>
      </aside>
    </Transition>
  </section>
</template>
