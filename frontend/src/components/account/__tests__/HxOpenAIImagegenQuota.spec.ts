import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import HxOpenAIImagegenQuota from '../HxOpenAIImagegenQuota.vue'
import type { Account } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

function account(extra: Record<string, unknown>): Account {
  return { id: 33, name: 'hx-3', platform: 'openai', type: 'oauth', extra } as unknown as Account
}

describe('HxOpenAIImagegenQuota', () => {
  it('shows the image allowance, its reset time and when it was sampled', () => {
    const wrapper = mount(HxOpenAIImagegenQuota, {
      props: {
        account: account({
          codex_imagegen_used_percent: 99,
          codex_imagegen_reset_at: new Date(Date.now() + 20 * 3600_000).toISOString(),
          codex_imagegen_updated_at: '2026-12-08T15:11:32+08:00'
        })
      }
    })
    const text = wrapper.text()
    expect(text).toContain('图')
    expect(text).toContain('99%')
    expect(text).toContain('生图额度重置：')
    expect(text).toContain('生图采样时间：')
    expect(wrapper.findAll('time')).toHaveLength(2)
  })

  it('shows 0% once the reset time has passed', () => {
    const wrapper = mount(HxOpenAIImagegenQuota, {
      props: {
        account: account({
          codex_imagegen_used_percent: 100,
          codex_imagegen_reset_at: new Date(Date.now() - 60_000).toISOString(),
          codex_imagegen_updated_at: '2026-12-08T15:11:32+08:00'
        })
      }
    })
    expect(wrapper.text()).toContain('0%')
    expect(wrapper.text()).toContain('已过重置时间')
  })

  it('renders nothing without an image allowance sample', () => {
    const wrapper = mount(HxOpenAIImagegenQuota, { props: { account: account({ codex_7d_used_percent: 58 }) } })
    expect(wrapper.html()).not.toContain('生图')
  })
})
