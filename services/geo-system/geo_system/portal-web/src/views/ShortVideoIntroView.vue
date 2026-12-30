<template>
  <div class="short-video-page page-wrap">
    <section class="hero">
      <div class="hero__glow hero__glow--one" />
      <div class="hero__glow hero__glow--two" />
      <div class="hero__grid" />

      <div class="hero__content">
        <div class="hero__eyebrow"><VideoCameraOutlined /> 07 · AI 短视频生产</div>
        <h1>{{ pageTitle }}</h1>
        <p class="hero__lead">一站式 AI 短视频生成工作台</p>
        <p class="hero__description">
          从素材、人设、音色与行业模板出发，完成 AI 文案、智能素材匹配、配音编排、视频混剪和成品交付，
          把分散的制作环节收进一套清晰、可复用的生产流程。
        </p>
        <div class="hero__actions">
          <a class="primary-cta" :href="workbenchUrl" target="_blank" rel="noopener noreferrer">
            点击进入 <ArrowRightOutlined />
          </a>
          <span class="hero__login-note">进入后使用短视频工作台账号登录</span>
        </div>
        <div class="hero__badges">
          <span><CheckCircleFilled /> AI 智能编排</span>
          <span><CheckCircleFilled /> FFmpeg 稳定渲染</span>
          <span><CheckCircleFilled /> Web / Android / 桌面工具</span>
        </div>
      </div>

      <div class="hero__visual" aria-hidden="true">
        <div class="video-stage">
          <div class="video-stage__top">
            <span class="video-stage__dot" />
            <span>AI VIDEO WORKBENCH</span>
          </div>
          <div class="video-stage__screen">
            <div class="video-stage__play"><VideoCameraOutlined /></div>
            <div class="video-stage__caption">品牌内容 · 智能成片</div>
          </div>
          <div class="video-stage__timeline">
            <span class="track track--one" />
            <span class="track track--two" />
            <span class="track track--three" />
          </div>
        </div>
        <div class="floating-card floating-card--top"><ThunderboltOutlined /> AI 匹配素材</div>
        <div class="floating-card floating-card--bottom"><SoundOutlined /> 智能配音</div>
      </div>
    </section>

    <section class="section-block workflow-section">
      <div class="section-heading">
        <span class="section-heading__eyebrow">PRODUCTION FLOW</span>
        <h2>从素材到成品，五步完成生产</h2>
        <p>每一步都可沉淀为可复用的企业内容资产，让批量制作更稳定。</p>
      </div>

      <div class="workflow-grid">
        <article v-for="(step, index) in workflow" :key="step.title" class="workflow-card">
          <div class="workflow-card__number">{{ String(index + 1).padStart(2, '0') }}</div>
          <div class="workflow-card__icon"><component :is="step.icon" /></div>
          <h3>{{ step.title }}</h3>
          <p>{{ step.description }}</p>
          <ArrowRightOutlined v-if="index < workflow.length - 1" class="workflow-card__arrow" />
        </article>
      </div>
    </section>

    <section class="section-block">
      <div class="section-heading section-heading--left">
        <span class="section-heading__eyebrow">CORE CAPABILITIES</span>
        <h2>覆盖短视频生产的核心环节</h2>
        <p>素材、文案、声音、画面与任务进度统一管理，减少跨工具重复操作。</p>
      </div>

      <div class="feature-grid">
        <article v-for="feature in features" :key="feature.title" class="feature-card">
          <div class="feature-card__icon" :style="{ '--feature-color': feature.color, '--feature-bg': feature.bg }">
            <component :is="feature.icon" />
          </div>
          <div>
            <h3>{{ feature.title }}</h3>
            <p>{{ feature.description }}</p>
            <ul>
              <li v-for="item in feature.items" :key="item"><span />{{ item }}</li>
            </ul>
          </div>
        </article>
      </div>
    </section>

    <section class="section-block clients-section">
      <div class="section-heading">
        <span class="section-heading__eyebrow">MULTI-DEVICE</span>
        <h2>一套账号，多端协同</h2>
        <p>制作、审核和发布各有适合的使用终端，团队可以按场景灵活衔接。</p>
      </div>

      <div class="client-grid">
        <article v-for="client in clients" :key="client.title" class="client-card">
          <div class="client-card__icon"><component :is="client.icon" /></div>
          <div class="client-card__tag">{{ client.tag }}</div>
          <h3>{{ client.title }}</h3>
          <p>{{ client.description }}</p>
        </article>
      </div>
    </section>

    <section class="bottom-cta">
      <div>
        <span class="bottom-cta__eyebrow">READY TO CREATE</span>
        <h2>开始生产你的下一条品牌短视频</h2>
        <p>进入独立短视频生成工作台，使用你的工作台账号登录。</p>
      </div>
      <a class="primary-cta primary-cta--light" :href="workbenchUrl" target="_blank" rel="noopener noreferrer">
        点击进入 <ArrowRightOutlined />
      </a>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import {
  AppstoreOutlined,
  ArrowRightOutlined,
  CheckCircleFilled,
  ControlOutlined,
  DesktopOutlined,
  FieldTimeOutlined,
  FileTextOutlined,
  FolderOpenOutlined,
  LaptopOutlined,
  MobileOutlined,
  ScissorOutlined,
  SoundOutlined,
  ThunderboltOutlined,
  UserOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons-vue'
import { useBrandingStore } from '@/stores/branding'

const workbenchUrl = 'https://cg.shanxiqilaike.com/'
const branding = useBrandingStore()
const pageTitle = computed(() => branding.navName('short_video', '短视频制作'))

const workflow = [
  { icon: FolderOpenOutlined, title: '准备素材', description: '上传视频和图片，按行业模板需要的维度与标签分类沉淀。' },
  { icon: UserOutlined, title: '选择创作基线', description: '选定品牌人设、复刻音色和行业模板，统一内容表达。' },
  { icon: FileTextOutlined, title: '生成文案与匹配', description: 'AI 生成口播与发布文案，并为镜头智能匹配可用素材。' },
  { icon: ScissorOutlined, title: '配音与混剪', description: 'TTS 生成配音，AI 编排镜头，再由 FFmpeg 完成稳定渲染。' },
  { icon: DesktopOutlined, title: '审核与交付', description: '跟踪任务进度，预览、下载成品，并衔接桌面发布工具。' },
]

const features = [
  {
    icon: FolderOpenOutlined,
    title: '素材资产管理',
    description: '把零散的视频和图片整理成可持续复用的企业素材库。',
    items: ['视频与图片统一上传', '行业维度与内容标签', '模板缺口提示与素材补充'],
    color: '#2563eb', bg: '#dbeafe',
  },
  {
    icon: SoundOutlined,
    title: '人设与品牌音色',
    description: '固定品牌表达、服务信息和声音特征，让批量内容保持一致。',
    items: ['达人 / 品牌人设档案', '核心卖点与转化目标', 'CosyVoice 音色复刻'],
    color: '#0d9488', bg: '#ccfbf1',
  },
  {
    icon: AppstoreOutlined,
    title: '行业模板与 AI 文案',
    description: '基于行业模板约束内容结构，快速产出可用于口播和发布的文案。',
    items: ['多行业内置模板', 'AI 口播文案生成', '标题与发布描述同步准备'],
    color: '#7c3aed', bg: '#ede9fe',
  },
  {
    icon: ThunderboltOutlined,
    title: '多模式智能混剪',
    description: '按素材条件和创作需求选择合适的编排方式，兼顾效率与可控性。',
    items: ['智能混剪', '自动混剪', '顺序拼接'],
    color: '#d97706', bg: '#fef3c7',
  },
  {
    icon: ControlOutlined,
    title: '精细渲染配置',
    description: '为不同渠道配置画面比例、字幕、声音与封面表现。',
    items: ['9:16 / 16:9 / 1:1 比例', '字幕、标题与关键词高亮', 'BGM、音效与音量控制'],
    color: '#db2777', bg: '#fce7f3',
  },
  {
    icon: FieldTimeOutlined,
    title: '任务与成品闭环',
    description: '生产过程清晰可追踪，成片可直接预览、审核、下载和归档。',
    items: ['生成队列与阶段进度', '成品视频预览和下载', '文案及素材来源追溯'],
    color: '#0284c7', bg: '#e0f2fe',
  },
]

const clients = [
  { icon: LaptopOutlined, tag: 'WEB', title: 'Web 生产工作台', description: '适合完整配置素材、人设、模板、任务参数与批量生产。' },
  { icon: MobileOutlined, tag: 'ANDROID', title: 'Android 客户端', description: '在手机上进行素材管理、视频生产、进度跟踪与成品审核。' },
  { icon: DesktopOutlined, tag: 'MACOS / WINDOWS', title: '桌面发布工具', description: '用于短视频平台账号管理和成品发布，衔接生产后的投放环节。' },
]
</script>

<style scoped>
.short-video-page {
  display: flex;
  flex-direction: column;
  gap: var(--g-space-6);
  min-width: 0;
}

.hero {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1.18fr) minmax(340px, 0.82fr);
  gap: clamp(32px, 5vw, 72px);
  align-items: center;
  min-height: 470px;
  overflow: hidden;
  padding: clamp(36px, 5vw, 68px);
  border-radius: var(--g-radius-2xl);
  color: #fff;
  background: linear-gradient(135deg, #0f172a 0%, #172554 54%, #1e3a8a 100%);
  box-shadow: var(--g-shadow-lg);
}

.hero__glow,
.hero__grid {
  position: absolute;
  pointer-events: none;
}
.hero__glow { border-radius: 50%; filter: blur(12px); opacity: 0.42; }
.hero__glow--one { width: 360px; height: 360px; top: -190px; right: 9%; background: #38bdf8; }
.hero__glow--two { width: 300px; height: 300px; bottom: -190px; left: 28%; background: #14b8a6; }
.hero__grid {
  inset: 0;
  opacity: 0.12;
  background-image: linear-gradient(rgba(255,255,255,.16) 1px, transparent 1px), linear-gradient(90deg, rgba(255,255,255,.16) 1px, transparent 1px);
  background-size: 42px 42px;
  mask-image: linear-gradient(to right, transparent, #000 42%, #000);
}

.hero__content,
.hero__visual { position: relative; z-index: 1; }
.hero__eyebrow,
.section-heading__eyebrow,
.bottom-cta__eyebrow {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: var(--g-fs-xs);
  font-weight: var(--g-fw-bold);
  letter-spacing: .14em;
}
.hero__eyebrow { color: #7dd3fc; }
.hero h1 {
  margin: 18px 0 8px;
  color: #fff;
  font-size: clamp(38px, 5vw, 64px);
  line-height: 1.05;
  letter-spacing: -.045em;
}
.hero__lead { margin: 0; color: #bfdbfe; font-size: clamp(20px, 2.2vw, 28px); font-weight: var(--g-fw-semibold); }
.hero__description { max-width: 680px; margin: 22px 0 0; color: #cbd5e1; font-size: var(--g-fs-md); line-height: 1.85; }
.hero__actions { display: flex; align-items: center; flex-wrap: wrap; gap: 16px; margin-top: 30px; }
.hero__login-note { color: #94a3b8; font-size: var(--g-fs-sm); }
.primary-cta {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  min-height: 46px;
  padding: 0 24px;
  border-radius: var(--g-radius-pill);
  color: #0f172a;
  background: #fff;
  box-shadow: 0 12px 30px rgba(0, 0, 0, .2);
  font-weight: var(--g-fw-bold);
  text-decoration: none;
  transition: transform var(--g-trans-base), box-shadow var(--g-trans-base);
}
.primary-cta:hover { color: #0f172a; transform: translateY(-2px); box-shadow: 0 16px 34px rgba(0, 0, 0, .26); }
.hero__badges { display: flex; flex-wrap: wrap; gap: 12px 22px; margin-top: 28px; color: #cbd5e1; font-size: var(--g-fs-sm); }
.hero__badges span { display: inline-flex; align-items: center; gap: 7px; }
.hero__badges :deep(.anticon) { color: #5eead4; }

.hero__visual { min-height: 340px; display: flex; align-items: center; justify-content: center; }
.video-stage {
  width: min(100%, 390px);
  padding: 14px;
  border: 1px solid rgba(255,255,255,.18);
  border-radius: 22px;
  background: rgba(15, 23, 42, .72);
  box-shadow: 0 30px 70px rgba(0,0,0,.34), inset 0 1px 0 rgba(255,255,255,.12);
  backdrop-filter: blur(14px);
  transform: perspective(900px) rotateY(-5deg) rotateX(2deg);
}
.video-stage__top { display: flex; align-items: center; gap: 8px; padding: 0 2px 12px; color: #94a3b8; font-size: 10px; letter-spacing: .12em; }
.video-stage__dot { width: 7px; height: 7px; border-radius: 50%; background: #2dd4bf; box-shadow: 0 0 0 5px rgba(45,212,191,.12); }
.video-stage__screen {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  aspect-ratio: 16 / 10;
  overflow: hidden;
  border-radius: 14px;
  background: linear-gradient(145deg, #1d4ed8, #0f766e);
}
.video-stage__screen::before { content: ''; position: absolute; inset: 0; background: radial-gradient(circle at 25% 15%, rgba(255,255,255,.3), transparent 38%), linear-gradient(35deg, transparent 52%, rgba(255,255,255,.1) 52%); }
.video-stage__play { position: relative; display: grid; place-items: center; width: 66px; height: 66px; border: 1px solid rgba(255,255,255,.3); border-radius: 50%; background: rgba(255,255,255,.16); font-size: 27px; }
.video-stage__caption { position: absolute; right: 14px; bottom: 13px; left: 14px; padding: 8px 10px; border-radius: 8px; background: rgba(15,23,42,.68); font-size: 12px; text-align: center; }
.video-stage__timeline { display: flex; gap: 5px; height: 44px; margin-top: 12px; padding: 9px; border-radius: 10px; background: #111827; }
.track { display: block; height: 100%; border-radius: 5px; }
.track--one { flex: 1.1; background: #3b82f6; }
.track--two { flex: 1.7; background: #14b8a6; }
.track--three { flex: .8; background: #f59e0b; }
.floating-card { position: absolute; display: flex; align-items: center; gap: 8px; padding: 10px 14px; border: 1px solid rgba(255,255,255,.2); border-radius: var(--g-radius-md); background: rgba(255,255,255,.92); color: #0f172a; box-shadow: var(--g-shadow-lg); font-size: var(--g-fs-sm); font-weight: var(--g-fw-semibold); }
.floating-card--top { top: 12px; right: -6px; }
.floating-card--bottom { bottom: 5px; left: -12px; }
.floating-card :deep(.anticon) { color: var(--g-primary); }

.section-block { padding: clamp(30px, 4vw, 52px); border: 1px solid var(--g-border-light); border-radius: var(--g-radius-xl); background: var(--g-bg-card); box-shadow: var(--g-shadow-sm); }
.section-heading { max-width: 720px; margin: 0 auto 32px; text-align: center; }
.section-heading--left { max-width: none; margin-left: 0; text-align: left; }
.section-heading__eyebrow { color: var(--g-primary); }
.section-heading h2 { margin: 9px 0 10px; color: var(--g-text-1); font-size: clamp(24px, 3vw, 34px); line-height: var(--g-line-tight); }
.section-heading p { margin: 0; color: var(--g-text-3); font-size: var(--g-fs-md); line-height: 1.7; }

.workflow-section { overflow: hidden; }
.workflow-grid { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); gap: 14px; }
.workflow-card { position: relative; min-width: 0; padding: 20px 18px; border: 1px solid var(--g-border-light); border-radius: var(--g-radius-lg); background: var(--g-bg-subtle); }
.workflow-card__number { position: absolute; top: 15px; right: 15px; color: var(--g-text-5); font-size: var(--g-fs-xs); font-weight: var(--g-fw-bold); }
.workflow-card__icon { display: grid; place-items: center; width: 42px; height: 42px; margin-bottom: 18px; border-radius: 12px; color: var(--g-primary); background: var(--g-primary-bg); font-size: 19px; }
.workflow-card h3 { margin: 0 0 8px; color: var(--g-text-1); font-size: var(--g-fs-md); }
.workflow-card p { margin: 0; color: var(--g-text-3); font-size: var(--g-fs-sm); line-height: 1.65; }
.workflow-card__arrow { position: absolute; top: 50%; right: -12px; z-index: 2; display: grid; place-items: center; width: 22px; height: 22px; margin-top: -11px; border: 1px solid var(--g-border); border-radius: 50%; color: var(--g-text-4); background: var(--g-bg-card); font-size: 10px; }

.feature-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 18px; }
.feature-card { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 16px; min-width: 0; padding: 24px; border: 1px solid var(--g-border-light); border-radius: var(--g-radius-lg); background: var(--g-bg-card); transition: transform var(--g-trans-base), box-shadow var(--g-trans-base), border-color var(--g-trans-base); }
.feature-card:hover { transform: translateY(-3px); border-color: var(--g-primary-border); box-shadow: var(--g-shadow-md); }
.feature-card__icon { display: grid; place-items: center; width: 46px; height: 46px; border-radius: 13px; color: var(--feature-color); background: var(--feature-bg); font-size: 20px; }
.feature-card h3 { margin: 2px 0 8px; color: var(--g-text-1); font-size: var(--g-fs-lg); }
.feature-card p { margin: 0; color: var(--g-text-3); font-size: var(--g-fs-sm); line-height: 1.65; }
.feature-card ul { display: grid; gap: 7px; margin: 16px 0 0; padding: 0; list-style: none; }
.feature-card li { display: flex; align-items: flex-start; gap: 8px; color: var(--g-text-2); font-size: var(--g-fs-sm); }
.feature-card li span { flex: 0 0 auto; width: 5px; height: 5px; margin-top: 8px; border-radius: 50%; background: var(--g-primary); }

.clients-section { background: linear-gradient(180deg, var(--g-bg-card), var(--g-bg-subtle)); }
.client-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 18px; }
.client-card { position: relative; min-width: 0; padding: 28px; overflow: hidden; border: 1px solid var(--g-border); border-radius: var(--g-radius-lg); background: var(--g-bg-card); }
.client-card::after { content: ''; position: absolute; width: 120px; height: 120px; right: -55px; bottom: -65px; border-radius: 50%; background: var(--g-primary-bg-2); }
.client-card__icon { display: grid; place-items: center; width: 48px; height: 48px; margin-bottom: 22px; border-radius: 14px; color: #fff; background: var(--g-primary-gradient); box-shadow: var(--g-shadow-pop); font-size: 21px; }
.client-card__tag { position: absolute; top: 28px; right: 24px; color: var(--g-text-4); font-size: 10px; font-weight: var(--g-fw-bold); letter-spacing: .11em; }
.client-card h3 { margin: 0 0 9px; color: var(--g-text-1); font-size: var(--g-fs-lg); }
.client-card p { position: relative; z-index: 1; margin: 0; color: var(--g-text-3); font-size: var(--g-fs-sm); line-height: 1.7; }

.bottom-cta { display: flex; align-items: center; justify-content: space-between; gap: 28px; padding: clamp(30px, 4vw, 48px); border-radius: var(--g-radius-xl); color: #fff; background: var(--g-primary-gradient); box-shadow: var(--g-shadow-pop); }
.bottom-cta__eyebrow { color: #bfdbfe; }
.bottom-cta h2 { margin: 8px 0 7px; color: #fff; font-size: clamp(23px, 3vw, 32px); }
.bottom-cta p { margin: 0; color: #dbeafe; }
.primary-cta--light { flex: 0 0 auto; }

@media (max-width: 1180px) {
  .workflow-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .workflow-card__arrow { display: none; }
  .feature-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}

@media (max-width: 900px) {
  .hero { grid-template-columns: 1fr; }
  .hero__visual { min-height: 300px; }
  .client-grid { grid-template-columns: 1fr; }
}

@media (max-width: 680px) {
  .short-video-page { gap: var(--g-space-4); }
  .hero { min-height: auto; padding: 30px 22px; border-radius: var(--g-radius-xl); }
  .hero__description { font-size: var(--g-fs-base); }
  .hero__actions { align-items: flex-start; flex-direction: column; }
  .hero__visual { min-height: 245px; }
  .floating-card { font-size: 11px; }
  .floating-card--top { right: 0; }
  .floating-card--bottom { left: 0; }
  .section-block { padding: 28px 20px; }
  .workflow-grid,
  .feature-grid { grid-template-columns: 1fr; }
  .feature-card { padding: 20px; }
  .bottom-cta { align-items: flex-start; flex-direction: column; }
  .primary-cta--light { width: 100%; }
}
</style>
