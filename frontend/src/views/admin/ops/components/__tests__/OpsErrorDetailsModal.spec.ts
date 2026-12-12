import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import OpsErrorDetailsModal from '../OpsErrorDetailsModal.vue'

const mocks = vi.hoisted(() => ({
  listUpstreamErrors: vi.fn(),
  listRequestErrors: vi.fn()
}))

vi.mock('@/api/admin/ops', () => ({
  opsAPI: {
    listUpstreamErrors: mocks.listUpstreamErrors,
    listRequestErrors: mocks.listRequestErrors
  }
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

describe('OpsErrorDetailsModal deep-link mount', () => {
  beforeEach(() => {
    mocks.listUpstreamErrors.mockReset()
    mocks.listRequestErrors.mockReset()
    mocks.listUpstreamErrors.mockResolvedValue({ items: [], total: 0 })
    mocks.listRequestErrors.mockResolvedValue({ items: [], total: 0 })
  })

  it('fetches upstream errors with account_id and group_id immediately when mounted open via deep-link', async () => {
    const wrapper = mount(OpsErrorDetailsModal, {
      props: {
        show: true,
        timeRange: '30m',
        platform: 'anthropic',
        groupId: 1,
        accountId: 7,
        errorType: 'upstream'
      },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          Select: { template: '<div />' },
          OpsErrorLogTable: { template: '<div />' }
        }
      }
    })
    await flushPromises()

    expect(mocks.listUpstreamErrors).toHaveBeenCalledTimes(1)
    expect(mocks.listUpstreamErrors).toHaveBeenCalledWith(
      expect.objectContaining({
        platform: 'anthropic',
        group_id: 1,
        account_id: 7,
        time_range: '30m'
      })
    )
    wrapper.unmount()
  })
})
