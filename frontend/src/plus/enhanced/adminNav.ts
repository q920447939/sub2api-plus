// [plus] 「增强配置」侧边栏分组；后续增强项在 children 里追加。
import { h } from 'vue'
import { ENHANCED_BASE, FIRST_FRAME_PATH } from './routes'

const outline = (d: string) => ({
  render: () =>
    h('svg', { fill: 'none', viewBox: '0 0 24 24', stroke: 'currentColor', 'stroke-width': '1.5' }, [
      h('path', { 'stroke-linecap': 'round', 'stroke-linejoin': 'round', d })
    ])
})

const EnhancedIcon = outline(
  'M10.5 6h9.75M10.5 6a1.5 1.5 0 11-3 0m3 0a1.5 1.5 0 10-3 0M3.75 6H7.5m3 12h9.75m-9.75 0a1.5 1.5 0 11-3 0m3 0a1.5 1.5 0 10-3 0m-3.75 0H7.5m9-6h3.75m-3.75 0a1.5 1.5 0 11-3 0m3 0a1.5 1.5 0 10-3 0m-9.75 0h9.75'
)
// filter
const FirstFrameIcon = outline('M12 3c2.755 0 5.455.232 8.083.678.533.09.917.556.917 1.096v1.044a2.25 2.25 0 01-.659 1.591l-5.432 5.432a2.25 2.25 0 00-.659 1.591v2.927a2.25 2.25 0 01-1.244 2.013L9.75 21v-6.568a2.25 2.25 0 00-.659-1.591L3.659 7.409A2.25 2.25 0 013 5.818V4.774c0-.54.384-1.006.917-1.096A48.32 48.32 0 0112 3z')

export const enhancedAdminNav = {
  path: ENHANCED_BASE,
  label: '增强配置',
  icon: EnhancedIcon,
  expandOnly: true,
  children: [{ path: FIRST_FRAME_PATH, label: '首帧过滤', icon: FirstFrameIcon }]
}
