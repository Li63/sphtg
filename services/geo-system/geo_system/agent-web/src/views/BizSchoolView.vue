<!--
  BizSchoolView(代理)— 商学院统一模块。
    · 内容管理:商学院内容(category=biz_school 的公告)增删改查,进入旗下企业门户「商学院」栏目;
    · 推送渠道:代理自有微信公众号(商学院 / 品牌推送号)配置,旗下企业运营者扫码关注后收推送。
      「推送渠道」标签仅在超管已授权本代理该能力(wechat_mp_agent_enabled,迁移0161,默认不开放)
      时显示;未授权则完全不显示(后端 /agent/wechat-mp* 整组另有 403 门禁)。
  公告管理页自此只管普通通知,职责单一。
  顶部策略条:代理级「运营学堂」总闸(迁移0153)——统一管控名下全部客户门户是否显示运营学堂;
  关闭即全部隐藏;开着也须获授权并在「推送渠道」里配置启用公众号后客户才真正可见。
-->
<template>
  <div class="biz-school-page">
    <PageHeader title="商学院" description="向企业客户下发运营内容，并在获授权后配置代理微信公众号推送渠道。" eyebrow="CONTENT ACADEMY" />

    <!-- 代理级总闸:统一管控名下【全部】客户门户的「运营学堂」显隐(非逐客户) -->
    <div
      class="policy-bar"
      :class="!academyLoaded ? 'policy-bar--unknown' : academyEnabled === 1 ? 'policy-bar--open' : 'policy-bar--closed'"
    >
      <div class="policy-bar__main">
        <span class="policy-bar__title">名下客户「运营学堂」显示</span>
        <a-tooltip :title="canEditAcademy ? '' : '仅代理管理员可修改'">
          <a-switch
            :checked="academyEnabled === 1"
            :loading="academyBusy"
            :disabled="!canEditAcademy || !academyLoaded"
            checked-children="显示"
            un-checked-children="隐藏"
            @change="(v: boolean) => toggleAcademy(v ? 1 : 0)"
          />
        </a-tooltip>
      </div>
      <div class="policy-bar__hint">
        {{
          !academyLoaded
            ? '运营学堂开关状态读取失败,请刷新页面重试(当前显示可能不准)。'
            : academyEnabled === 1
              ? mpGranted
                ? '已开启:在下方「推送渠道」配置并启用公众号后,名下所有客户的门户才会出现「运营学堂」;未配置前客户不可见。'
                : '已开启:但「公众号推送渠道」能力未由平台开通,名下客户暂不可见「运营学堂」;请联系平台开通后再配置公众号。'
              : '已统一隐藏:名下所有客户的门户不显示「运营学堂」(菜单/页面/接口全部隐藏);已绑定关注者的微信推送不受影响。'
        }}
      </div>
    </div>

    <SectionCard flush><a-tabs v-model:activeKey="tab" class="school-tabs">
      <a-tab-pane key="content" tab="内容管理">
        <AnnouncementsView category="biz_school" embedded />
      </a-tab-pane>
      <!-- 超管未授权「公众号推送渠道」能力(迁移0161,默认不开放)时,配置标签完全不显示 -->
      <a-tab-pane v-if="mpGranted" key="channel" tab="推送渠道(微信公众号)">
        <WechatMpView embedded />
      </a-tab-pane>
    </a-tabs></SectionCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import AnnouncementsView from './AnnouncementsView.vue'
import WechatMpView from './WechatMpView.vue'
import { agentApi } from '@/api/agent'
import { useAuthStore } from '@/stores/auth'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'

const tab = ref<'content' | 'channel'>('content')

// ── 代理级「运营学堂」总闸(与客户管理页充值/兑换总闸同构) ────────────────
const auth = useAuthStore()
const canEditAcademy = computed(() => auth.me?.role === 'agent_admin')
const academyEnabled = ref<0 | 1>(1)
const academyLoaded = ref(false)
const academyBusy = ref(false)

async function loadAcademy() {
  try {
    const { data } = await agentApi.getCustomerAcademy()
    academyEnabled.value = data.enabled === 0 ? 0 : 1
    academyLoaded.value = true
  } catch {
    academyLoaded.value = false
  }
}

async function toggleAcademy(val: 0 | 1) {
  if (academyBusy.value) return
  academyBusy.value = true
  try {
    await agentApi.saveCustomerAcademy(val)
    academyEnabled.value = val
    message.success(val === 1 ? '已开启:配置公众号后名下客户将显示「运营学堂」' : '已统一隐藏名下客户的「运营学堂」')
  } catch (e) {
    const err = e as { response?: { data?: { error?: string } } }
    message.error(err.response?.data?.error || '操作失败')
  } finally {
    academyBusy.value = false
  }
}

// 「公众号推送渠道」能力位(迁移0161,超管逐代理授权,默认不开放):未授权时「推送渠道」标签
// 完全不显示(接口另有 403 门禁)。取自 AgentMe 下发,登录即有,无需单独请求。
const mpGranted = computed(() => auth.me?.tenant?.wechat_mp_agent_enabled === 1)

onMounted(loadAcademy)
</script>

<style scoped>
.biz-school-page {
  min-width: 0;
}
.school-tabs { padding: 0 var(--g-space-5) var(--g-space-5); }
.bs-head {
  margin-bottom: 12px;
}
.bs-head h2 {
  margin: 0 0 4px;
  font-size: 18px;
}
.bs-head .sub {
  margin: 0;
  color: var(--g-text-3, #999);
  font-size: 13px;
}
/* 策略条:与客户管理页充值/兑换总闸同一视觉语言(开=绿 关=橙 未知=灰) */
.policy-bar {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 14px;
  margin-bottom: 16px;
  border: 1px solid transparent;
  border-radius: 8px;
}
.policy-bar--open {
  background: #f6ffed;
  border-color: #d9f7be;
}
.policy-bar--closed {
  background: #fff7e6;
  border-color: #ffd591;
}
.policy-bar--unknown {
  background: var(--g-tone-surface);
  border-color: var(--g-tone-border);
}
.policy-bar__main {
  display: flex;
  align-items: center;
  gap: 12px;
}
.policy-bar__title {
  font-weight: 600;
  color: var(--g-tone-heading);
}
.policy-bar__hint {
  font-size: 12px;
  color: var(--g-tone-muted);
}
@media (max-width: 520px) { .school-tabs { padding: 0 var(--g-space-3) var(--g-space-3); } }
</style>
