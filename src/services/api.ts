import { currentUser, pb } from '@/services/pocketbase'
import type {
  BookPageRecord,
  BookRecord,
  BookmarkRecord,
  NoteRecord,
  ReadingRecord,
} from '@/types/models'

export interface PageIllustration {
  top: number
  left: number
  width: number
  height: number
  src: string
}

export interface McpTokenSummary {
  id: string
  name: string
  prefix: string
  last_used_at: string
  created: string
}

export interface CreatedMcpToken extends McpTokenSummary {
  token: string
}

export interface AiStatus {
  provider: string
  configured: boolean
  source: 'user' | 'server' | 'none'
  has_user_key: boolean
  key_preview: string
  model: string
  base_url: string
  server_fallback_configured: boolean
}

export interface AiModelsResponse {
  models: string[]
  live: boolean
  warning?: string
}

export interface GuestLoginStatus {
  enabled: boolean
  email?: string
}

export interface AiChatMessage {
  role: 'user' | 'assistant'
  content: string
}

export interface AiChatResponse {
  answer: string
  model: string
  context_pages: number[]
  chapter?: string
}

async function authedJsonFetch<T>(path: string, init: RequestInit = {}, retry = true): Promise<T> {
  const headers = new Headers(init.headers)
  headers.set('Authorization', `Bearer ${pb.authStore.token}`)
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const response = await fetch(`${pb.baseUrl}${path}`, { ...init, headers })
  if (response.status === 401 && retry) {
    await pb.collection('users').authRefresh()
    return authedJsonFetch<T>(path, init, false)
  }
  if (response.status === 204) {
    return undefined as T
  }
  const data = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      (data && typeof data === 'object' && ('error' in data || 'message' in data)
        ? String(
            (data as { error?: string; message?: string }).error ||
              (data as { message?: string }).message,
          )
        : '') || `Request failed: ${response.status}`
    const err = new Error(message) as Error & { code?: string; status?: number }
    if (data && typeof data === 'object' && 'code' in data) {
      err.code = String((data as { code?: string }).code)
    }
    err.status = response.status
    throw err
  }
  return data as T
}

const requireUser = () => {
  const user = currentUser()
  if (!user) throw new Error('Not authenticated')
  return user
}

export const authApi = {
  login(email: string, password: string) {
    return pb.collection('users').authWithPassword(email, password)
  },
  async register(name: string, email: string, password: string) {
    await pb.collection('users').create({ name, email, password, passwordConfirm: password })
    return this.login(email, password)
  },
  async guestStatus(): Promise<GuestLoginStatus> {
    const response = await fetch(`${pb.baseUrl}/api/auth/guest`)
    if (!response.ok) return { enabled: false }
    return response.json()
  },
  async loginAsGuest() {
    const response = await fetch(`${pb.baseUrl}/api/auth/guest`, { method: 'POST' })
    const data = await response.json().catch(() => null)
    if (!response.ok || !data?.token || !data?.record) {
      throw new Error(data?.message || data?.error || `Guest login failed: ${response.status}`)
    }
    pb.authStore.save(data.token, data.record)
    return data
  },
}

export const booksApi = {
  list() {
    const user = requireUser()
    return pb
      .collection('books')
      .getFullList<BookRecord>({ filter: `user = "${user.id}"`, sort: '-updated' })
  },
  detail(id: string) {
    return pb.collection('books').getOne<BookRecord>(id)
  },
  upload(payload: { title: string; author?: string; description?: string; file: File }) {
    const user = requireUser()
    const form = new FormData()
    form.append('title', payload.title)
    form.append('author', payload.author || '')
    form.append('description', payload.description || '')
    form.append('parse_status', 'pending')
    form.append('current_page', '1')
    form.append('user', user.id)
    form.append('file', payload.file)
    return pb.collection('books').create<BookRecord>(form)
  },
  async waitForParse(id: string, options?: { timeoutMs?: number; intervalMs?: number }) {
    const timeoutMs = options?.timeoutMs ?? 180000
    const intervalMs = options?.intervalMs ?? 1500
    const startedAt = Date.now()
    let latest = await this.detail(id)
    while (Date.now() - startedAt < timeoutMs) {
      if (latest.parse_status === 'completed' || latest.parse_status === 'failed') {
        return latest
      }
      await new Promise((resolve) => setTimeout(resolve, intervalMs))
      latest = await this.detail(id)
    }
    return latest
  },
  update(id: string, payload: Partial<BookRecord>) {
    return pb.collection('books').update<BookRecord>(id, payload)
  },
  remove(id: string) {
    return pb.collection('books').delete(id)
  },
  fileUrl(book: BookRecord) {
    return pb.files.getURL(book, book.file)
  },
  pageImageUrl(bookId: string, page: number) {
    return `${pb.baseUrl}/api/books/${bookId}/pages/${page}/image`
  },
  async fetchPageImage(bookId: string, page: number, retry = true): Promise<Blob> {
    const response = await fetch(this.pageImageUrl(bookId, page), {
      headers: { Authorization: `Bearer ${pb.authStore.token}` },
    })
    if (response.status === 401 && retry) {
      await pb.collection('users').authRefresh()
      return this.fetchPageImage(bookId, page, false)
    }
    if (!response.ok) throw new Error(`Page image failed: ${response.status}`)
    return response.blob()
  },
  async fetchPageIllustrations(
    bookId: string,
    page: number,
    retry = true,
  ): Promise<PageIllustration[]> {
    const response = await fetch(`${pb.baseUrl}/api/books/${bookId}/pages/${page}/illustrations`, {
      headers: { Authorization: `Bearer ${pb.authStore.token}` },
    })
    if (response.status === 401 && retry) {
      await pb.collection('users').authRefresh()
      return this.fetchPageIllustrations(bookId, page, false)
    }
    if (!response.ok) throw new Error(`Page illustrations failed: ${response.status}`)
    return response.json()
  },
  pageHtmlUrl(bookId: string, page: number) {
    return `${pb.baseUrl}/api/books/${bookId}/pages/${page}/html`
  },
  async fetchPageHtml(bookId: string, page: number, retry = true): Promise<string> {
    const response = await fetch(this.pageHtmlUrl(bookId, page), {
      headers: { Authorization: `Bearer ${pb.authStore.token}` },
    })
    if (response.status === 401 && retry) {
      await pb.collection('users').authRefresh()
      return this.fetchPageHtml(bookId, page, false)
    }
    if (!response.ok) throw new Error(`Page load failed: ${response.status}`)
    return response.text()
  },
  fontUrl() {
    return `${pb.baseUrl}/api/fonts/DroidSansFallback.ttf`
  },
}

export const pagesApi = {
  list(bookId: string) {
    return pb
      .collection('book_pages')
      .getFullList<BookPageRecord>({ filter: `book = "${bookId}"`, sort: 'page_number' })
  },
}

export const bookmarksApi = {
  list(bookId: string) {
    const user = requireUser()
    return pb.collection('bookmarks').getFullList<BookmarkRecord>({
      filter: `book = "${bookId}" && user = "${user.id}"`,
      sort: 'page_number',
    })
  },
  create(bookId: string, page: number, title: string, note = '') {
    const user = requireUser()
    return pb
      .collection('bookmarks')
      .create<BookmarkRecord>({ book: bookId, user: user.id, page_number: page, title, note })
  },
  remove(id: string) {
    return pb.collection('bookmarks').delete(id)
  },
}

export const notesApi = {
  list(bookId: string) {
    const user = requireUser()
    return pb.collection('notes').getFullList<NoteRecord>({
      filter: `book = "${bookId}" && user = "${user.id}"`,
      sort: '-updated',
    })
  },
  create(bookId: string, page: number, content: string) {
    const user = requireUser()
    return pb
      .collection('notes')
      .create<NoteRecord>({ book: bookId, user: user.id, page_number: page, content })
  },
  update(id: string, content: string) {
    return pb.collection('notes').update<NoteRecord>(id, { content })
  },
  remove(id: string) {
    return pb.collection('notes').delete(id)
  },
}

export const readingApi = {
  recordIdCache: new Map<string, string>(),
  async upsert(bookId: string, page: number, totalPages = 1, readSeconds = 0) {
    const user = requireUser()
    const progress = totalPages > 0 ? Math.min(1, Math.max(0, page / totalPages)) : 0
    const cacheKey = `${user.id}:${bookId}`
    const collection = pb.collection('reading_records')

    const updateRecord = (recordId: string, previousReadSeconds = 0) =>
      collection.update<ReadingRecord>(recordId, {
        page_number: page,
        progress,
        read_seconds: previousReadSeconds + readSeconds,
      })

    const cachedRecordId = this.recordIdCache.get(cacheKey)
    if (cachedRecordId) {
      try {
        return await updateRecord(cachedRecordId)
      } catch (error) {
        this.recordIdCache.delete(cacheKey)
        if (!(
          error instanceof Error &&
          'status' in error &&
          (error as { status?: number }).status === 404
        )) {
          throw error
        }
      }
    }

    try {
      const existing = await collection.getFirstListItem<ReadingRecord>(
        `book = "${bookId}" && user = "${user.id}"`,
      )
      this.recordIdCache.set(cacheKey, existing.id)
      return updateRecord(existing.id, existing.read_seconds)
    } catch (error) {
      if (
        error instanceof Error &&
        'status' in error &&
        (error as { status?: number }).status !== 404
      ) {
        throw error
      }
      const created = await collection.create<ReadingRecord>({
        book: bookId,
        user: user.id,
        page_number: page,
        progress,
        read_seconds: readSeconds,
      })
      this.recordIdCache.set(cacheKey, created.id)
      return created
    }
  },
  list() {
    const user = requireUser()
    return pb.collection('reading_records').getFullList<ReadingRecord>({
      filter: `user = "${user.id}"`,
      sort: '-updated',
      expand: 'book',
    })
  },
}

export const mcpTokensApi = {
  async list(): Promise<McpTokenSummary[]> {
    const res = await authedJsonFetch<{ items: McpTokenSummary[] }>('/api/mcp-tokens')
    return res.items || []
  },
  create(name: string): Promise<CreatedMcpToken> {
    return authedJsonFetch<CreatedMcpToken>('/api/mcp-tokens', {
      method: 'POST',
      body: JSON.stringify({ name }),
    })
  },
  revoke(id: string): Promise<void> {
    return authedJsonFetch<void>(`/api/mcp-tokens/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    })
  },
}

export const aiApi = {
  status(): Promise<AiStatus> {
    return authedJsonFetch<AiStatus>('/api/ai/status')
  },
  getSettings(): Promise<AiStatus> {
    return authedJsonFetch<AiStatus>('/api/ai/settings')
  },
  saveSettings(payload: {
    api_key?: string
    clear_key?: boolean
    model?: string
    base_url?: string
  }): Promise<AiStatus> {
    return authedJsonFetch<AiStatus>('/api/ai/settings', {
      method: 'PUT',
      body: JSON.stringify(payload),
    })
  },
  clearSettings(): Promise<void> {
    return authedJsonFetch<void>('/api/ai/settings', {
      method: 'DELETE',
    })
  },
  models(): Promise<AiModelsResponse> {
    return authedJsonFetch<AiModelsResponse>('/api/ai/models')
  },
  chat(payload: {
    book_id: string
    page_number: number
    question: string
    selected_text?: string
    history?: AiChatMessage[]
    api_key?: string
    model?: string
  }): Promise<AiChatResponse> {
    return authedJsonFetch<AiChatResponse>('/api/ai/chat', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
}
