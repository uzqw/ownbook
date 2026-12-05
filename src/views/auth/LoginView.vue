<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter, RouterLink } from 'vue-router'
import { BookOpen, Eye, EyeOff, Languages, Loader2, Sparkles } from '@lucide/vue'
import { authApi } from '@/services/api'
import { setAppLocale } from '@/i18n'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import { useI18n } from 'vue-i18n'

const { t, locale } = useI18n()
const router = useRouter()
const route = useRoute()
const email = ref('')
const password = ref('')
const showPassword = ref(false)
const loading = ref(false)
const guestLoading = ref(false)
const guestEnabled = ref(false)
const error = ref('')

function toggleLocale() {
  setAppLocale(locale.value === 'en' ? 'zh' : 'en')
}

async function submit() {
  loading.value = true
  error.value = ''
  try {
    await authApi.login(email.value, password.value)
    await router.push(String(route.query.redirect || '/books'))
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('auth.loginFailed')
  } finally {
    loading.value = false
  }
}

async function loginAsGuest() {
  guestLoading.value = true
  error.value = ''
  try {
    await authApi.loginAsGuest()
    await router.push(String(route.query.redirect || '/books'))
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('auth.guestFailed')
  } finally {
    guestLoading.value = false
  }
}

onMounted(async () => {
  try {
    const status = await authApi.guestStatus()
    guestEnabled.value = Boolean(status.enabled)
  } catch {
    guestEnabled.value = false
  }
})
</script>
<template>
  <main class="grid min-h-[100dvh] place-items-center bg-[#f4f7ee] p-6">
    <form class="auth-card w-full max-w-md p-8" @submit.prevent="submit">
      <div class="mb-8 flex items-start justify-between gap-3">
        <div class="flex items-center gap-3">
          <span
            class="grid size-11 place-items-center rounded-2xl bg-[#15803d] text-white shadow-sm"
            ><BookOpen class="size-6"
          /></span>
          <div>
            <p class="text-xs font-extrabold uppercase tracking-widest text-[#705c21]">ownbook</p>
            <h1 class="text-2xl font-extrabold text-[#142217]">{{ t('auth.loginTitle') }}</h1>
          </div>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          class="shrink-0 px-2.5 text-xs"
          @click="toggleLocale"
        >
          <Languages class="size-3.5" />
          {{ locale === 'en' ? '中文' : 'EN' }}
        </Button>
      </div>

      <div
        v-if="guestEnabled"
        class="mb-6 rounded-xl border border-emerald-500/20 bg-emerald-50/70 p-4"
      >
        <Button
          type="button"
          class="w-full"
          :disabled="guestLoading || loading"
          @click="loginAsGuest"
        >
          <Loader2 v-if="guestLoading" class="size-4 animate-spin" />
          <Sparkles v-else class="size-4" />
          {{ t('auth.guestLogin') }}
        </Button>
        <p class="mt-2 text-center text-xs text-[#384c3d]">
          {{ t('auth.guestHint') }}
        </p>
      </div>

      <div v-if="guestEnabled" class="relative mb-5 flex items-center justify-center">
        <div class="h-px w-full bg-[#d8e5d0]" />
        <span class="bg-white px-3 text-xs font-semibold uppercase tracking-wider text-[#64748b]">
          {{ t('auth.orContinue') }}
        </span>
        <div class="h-px w-full bg-[#d8e5d0]" />
      </div>

      <div class="space-y-4">
        <label class="grid gap-1.5 text-sm font-bold text-[#384c3d]"
          >{{ t('auth.email') }}<Input v-model="email" type="email" autocomplete="email" required
        /></label>
        <label class="grid gap-1.5 text-sm font-bold text-[#384c3d]"
          >{{ t('auth.password') }}
          <span class="relative block">
            <Input
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              autocomplete="current-password"
              class="pr-11"
              required
            />
            <button
              type="button"
              class="absolute right-1 top-1/2 grid size-9 -translate-y-1/2 place-items-center rounded-md text-[#384c3d] hover:bg-[#edf3e8]"
              :aria-label="showPassword ? t('auth.hidePassword') : t('auth.showPassword')"
              @click="showPassword = !showPassword"
            >
              <EyeOff v-if="showPassword" class="size-4" />
              <Eye v-else class="size-4" />
            </button>
          </span>
        </label>
        <p
          v-if="error"
          role="alert"
          class="rounded-lg border border-red-200 bg-red-50 p-3 text-sm font-semibold text-red-700"
        >
          {{ error }}
        </p>
        <Button
          type="submit"
          :variant="guestEnabled ? 'outline' : 'default'"
          class="w-full"
          :disabled="loading || guestLoading"
          ><Loader2 v-if="loading" class="size-4 animate-spin" />{{ t('auth.login') }}</Button
        >
      </div>
      <p class="mt-5 text-center text-sm text-[#384c3d]">
        {{ t('auth.noAccount') }}
        <RouterLink class="font-extrabold text-[#15803d]" to="/register">{{
          t('auth.registerNow')
        }}</RouterLink>
      </p>
    </form>
  </main>
</template>
