<!--
  BizSchoolView(超管/节点)— 商学院统一模块。

  把原先散落两处的商学院运营合并到一页:
    · 内容管理:商学院内容(category=biz_school 的公告)增删改查,进入企业门户「商学院」栏目;
    · 推送渠道:自有微信公众号(商学院 / 品牌推送号)配置,企业运营者扫码关注后收推送。
      中心配置的是平台号;独立节点配置的是节点自己的号(节点库里的 platform 行),
      节点客户的「运营学堂」可见性 = 节点已配置并启用公众号 ∧ 未开启系统设置「隐藏名下客户运营学堂」。
  公告管理页自此只管普通通知,职责单一。
-->
<template>
  <div class="biz-school-page">
    <PageHeader
      eyebrow="CUSTOMER ENABLEMENT"
      title="商学院"
      subtitle="向客户下发运营内容,并配置推送渠道(微信公众号);企业在门户「运营学堂」栏目消费这些内容"
    />
    <!-- 节点提示:学堂显隐/公众号板块两道总闸都在「系统设置 · 通用」里,与充值/兑换总闸同处 -->
    <a-alert
      v-if="isNode"
      type="info"
      show-icon
      class="biz-node-tip"
      :message="nodeMpOff
        ? '节点提示:「系统设置 · 通用」已开启「关闭商学院公众号推送渠道」——本页推送渠道配置已隐藏,名下客户的「运营学堂」整体不可见,扫码绑定与微信推送停发(表现同未配置公众号)。'
        : '节点提示:配置并启用公众号后,你名下客户的门户才会显示「运营学堂」;如需统一隐藏学堂或整体关闭公众号板块,请到「系统设置 · 通用」开启对应开关。'"
    />
    <a-tabs v-model:activeKey="tab" class="biz-tabs">
      <a-tab-pane key="content" tab="内容管理">
        <AnnouncementsView category="biz_school" embedded />
      </a-tab-pane>
      <!-- 节点平权(需求:运营学堂代理可控,两类代理都要能配置):节点也可配置自己的公众号
           (走同一套 /admin/wechat-mp 接口,落节点库 platform 行,节点客户 ResolveForTenant 即命中)。
           节点开启 node_wechat_mp_off(迁移0161)后,公众号板块整体隐藏,本配置标签也完全不显示。 -->
      <a-tab-pane v-if="!nodeMpOff" key="channel" tab="推送渠道(微信公众号)">
        <WechatMpView embedded />
      </a-tab-pane>
    </a-tabs>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import PageHeader from '@/components/PageHeader.vue'
import { useServerStore } from '@/stores/server'
import { settingsApi } from '@/api/settings'
import AnnouncementsView from './AnnouncementsView.vue'
import WechatMpView from './WechatMpView.vue'

const server = useServerStore()
const isNode = computed(() => server.isNode)
const tab = ref<'content' | 'channel'>('content')

// 节点级「商学院·公众号推送渠道」总闸(node_wechat_mp_off,迁移0161;仅节点形态存在此设置项):
// true=公众号板块整体隐藏(推送渠道标签不显示)。中心形态无此项,恒 false。读取失败按 false 处理
// (fail-open 只影响本端配置标签显隐;客户侧显隐与推送停发由后端闸兜底)。
const nodeMpOff = ref(false)
onMounted(async () => {
  if (!isNode.value) return
  try {
    const { data } = await settingsApi.list()
    const it = (data.items || []).find((x) => x.category === 'general' && x.key === 'node_wechat_mp_off')
    nodeMpOff.value = (it?.value || it?.default) === 'true'
    if (nodeMpOff.value && tab.value === 'channel') tab.value = 'content'
  } catch {
    nodeMpOff.value = false
  }
})
</script>

<style scoped>
.biz-school-page {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-2, 8px);
}
.biz-node-tip {
  margin-bottom: 4px;
}
</style>
