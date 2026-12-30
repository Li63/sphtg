import { defineStore } from 'pinia'
import { ref } from 'vue'
import { installApi } from '@/api/install'

// 独立节点(node 构建)不该出现的中心专属菜单/路由:
//   payment-config 支付配置、pricing 差价分账、node-deploy 独立部署(发license/打包)、agents 代理管理、
//   audit 代理操作审计(节点无代理体系)、providers AI Provider(模型由中心代理,节点无法本地配)、
//   metric-rules 平台规则(节点用中心内置默认规则,只读)。
// 节点保留:仪表盘/企业客户/用户/系统设置/代理池/系统状态/自动评测审核/媒体审核/文章/提示词模板 等。
//   提示词模板中心节点也保留:节点代理有自己的模板中心(自建 + 从中心拉取系统模板,正文均可见可编辑;防复刻锁已取消 0164)。
export const CENTRAL_ONLY_KEYS = [
  'payment-config',
  'pricing',
  'b2b-shop',
  'node-deploy',
  'agents',
  'audit',
  'providers',
  'metric-rules',
  'desktop-acceptance',
  'article-prompts',
]
// 仅独立节点(node 构建)可见:代理钱包(中心额度)、差价配置(对客户加价)、数据迁入(从中心迁企业数据)、系统更新(一键拉中心最新版)。
export const NODE_ONLY_KEYS = ['node-account', 'node-pricing', 'migration-import', 'system-update']

export const useServerStore = defineStore('server', () => {
  const isNode = ref(false)
  const loaded = ref(false)

  async function load() {
    if (loaded.value) return
    try {
      const { data } = await installApi.status()
      isNode.value = !!data.is_node
    } catch {
      // 读取失败按中心处理(更安全:不会误隐藏)
    } finally {
      loaded.value = true
    }
  }

  return { isNode, loaded, load }
})
