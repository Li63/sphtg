<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>店铺设计 · 麦当劳级 4 Tab 团购小程序可视化搭建</h2>
        <div class="page-subtitle">实时预览「首页 · 点单选购 · 订单券码 · 我的」完整商业小程序；支持【使用平台公共小程序】零门槛开店，或【接入自有小程序】填 AppID/小程序码与普通微信支付并一键下载代码包</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="showQrModal = true">手机扫码预览</button>
        <button class="btn btn-sm" @click="openCustomerPreview">新窗口打开实机页</button>
        <button class="btn btn-sm" @click="rollbackDraft">恢复已发布版</button>
        <button class="btn btn-sm" :disabled="saving" @click="saveDraft">{{ saving ? '保存中...' : '保存草稿' }}</button>
        <button class="btn btn-primary" :disabled="publishing" @click="publishShop">{{ publishing ? '同步中...' : '一键同步到小程序' }}</button>
        <button class="btn btn-soft btn-sm" :disabled="downloading" @click="downloadMiniappZip">
          {{ downloading ? '打包中...' : '下载统一小程序前端包 (.zip)' }}
        </button>
      </div>
    </div>

    <section class="card stack" aria-label="小程序接入三步流程">
      <div class="card-title">小程序接入 · 三步完成</div>
      <label>接入方式<select v-model="state.miniapp.access_mode" class="select"><option value="platform_public">平台公共小程序 · 商家专属路径</option><option value="merchant_own">商家自有小程序 · 填写凭据联通</option></select></label>
      <div class="miniapp-steps">
        <div class="stack"><h3>① 填写凭据 · 测试联通</h3><label>微信小程序 AppID<input v-model="state.miniapp.app_id" class="input mono" placeholder="wx 开头的 18 位 AppID" /></label><label>AppSecret<input v-model="secretInputs.app_secret" type="password" autocomplete="new-password" class="input mono" placeholder="已保存可留空，仅存于服务端" /></label><button class="btn" :disabled="verifying" @click="verifyMiniapp">{{ verifying ? '校验中…' : '测试联通' }}</button><p v-if="verifyResult" class="alert" :class="verifyResult.verified ? 'alert-green' : 'alert-info'" role="status">{{ verifyResult.message }}</p><p v-if="verifyError" class="alert alert-red" role="alert">{{ verifyError }}</p><span class="field-hint mono">{{ verifyResult?.miniapp_path || `pages/index/index?merchant_id=${state.merchant_id || 1}` }}</span></div>
        <div class="stack"><h3>② 装修店铺 · 一键同步</h3><p class="field-hint">在下方修改图片、商品展示与导航。同步后，已上线小程序再次打开首页即读取最新装修，无需重新审核装修内容。</p><button class="btn btn-primary" :disabled="publishing" @click="publishShop">{{ publishing ? '同步中…' : '一键同步到小程序' }}</button><strong>当前发布版本 v{{ state.version || 1 }}</strong><span class="field-hint">仅内容与装修更新可直接同步；小程序功能代码变更仍需微信审核。</span></div>
        <div class="stack"><h3>③ 平台首次发包 · 上传审核</h3><p class="field-hint">首次由平台下载统一前端包，导入微信开发者工具并提交审核。商家通过专属路径进入各自店铺。</p><button class="btn" :disabled="downloading" @click="downloadMiniappZip">{{ downloading ? '打包中…' : '下载统一小程序前端包 (.zip)' }}</button><span class="field-hint">代码包不包含 AppSecret 或支付私钥。</span></div>
      </div>
    </section>
    <!-- 主题模板一键切换栏 -->
    <div class="card row" style="flex-wrap: wrap; gap: 10px; padding: 12px 16px">
      <strong style="font-size: 13px">一键套用行业装修风格：</strong>
      <button
        v-for="p in presets"
        :key="p.key"
        class="btn btn-sm"
        :class="{ 'btn-primary': state.theme.preset === p.key }"
        @click="applyPreset(p)"
      >
        <span class="swatch" :style="{ background: p.theme.primary_color }"></span>
        {{ p.name }}
      </button>
      <div class="spacer"></div>
      <span class="badge" :class="state.miniapp.access_mode === 'merchant_own' ? 'badge-blue' : 'badge-green'">
        {{ state.miniapp.access_mode === 'merchant_own' ? '模式 B · 商家自有小程序' : '模式 A · 平台公共小程序' }}
      </span>
      <span class="field-hint mono">v{{ state.version || 1 }} ｜ {{ state.published_at ? `已发布 ${String(state.published_at).slice(0, 19).replace('T', ' ')}` : '草稿未发布' }}</span>
    </div>

    <!-- 三栏可视化装修器 -->
    <div class="designer-grid">
      <!-- 左栏：组件库 -->
      <div class="card stack panel-col">
        <div class="card-title">首页积木组件库（点击添加）</div>
        <div class="palette-grid">
          <button v-for="item in PALETTE" :key="item.type" class="palette-btn" @click="addComponent(item.type)">
            <span class="palette-ico">{{ item.icon }}</span>
            <span>{{ item.label }}</span>
          </button>
        </div>

        <div class="card-title" style="margin-top: 8px">首页模块排序（{{ components.length }} 个模块）</div>
        <div class="layer-list">
          <div
            v-for="(comp, idx) in components"
            :key="comp.id"
            class="layer-item"
            :class="{ active: selectedId === comp.id }"
            @click="selectedId = comp.id; previewPage = 'index'; rightTab = 'props'"
          >
            <span class="layer-name">{{ idx + 1 }}. {{ componentLabel(comp.type) }}</span>
            <div class="row" style="gap: 4px">
              <button class="mini-op" title="上移" :disabled="idx === 0" @click.stop="moveComponent(idx, -1)">↑</button>
              <button class="mini-op" title="下移" :disabled="idx === components.length - 1" @click.stop="moveComponent(idx, 1)">↓</button>
              <button class="mini-op" title="显隐" @click.stop="comp.visible = comp.visible === false ? true : false">
                {{ comp.visible === false ? '🙈' : '👁' }}
              </button>
              <button class="mini-op danger" title="删除" @click.stop="removeComponent(idx)">×</button>
            </div>
          </div>
        </div>
      </div>

      <!-- 中栏：麦当劳/肯德基级 4 Tab 微信小程序仿真真机预览 -->
      <div class="preview-col">
        <div class="row" style="justify-content: center; margin-bottom: 10px; gap: 6px; flex-wrap: wrap">
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'index' }" @click="previewPage = 'index'">🏠 首页</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'menu' }" @click="previewPage = 'menu'">🍔 点单选购</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'orders' }" @click="previewPage = 'orders'">🎟️ 订单券码</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'mine' }" @click="previewPage = 'mine'">👤 我的</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'product' }" @click="previewPage = 'product'">商品详情</button>
        </div>

        <div class="wx-phone">
          <!-- 微信状态栏 & 胶囊 -->
          <div class="wx-statusbar">
            <span class="mono" style="font-size: 11px; font-weight: 700">10:30</span>
            <span class="wx-title">{{ state.miniapp.nav_title || state.shop_name || '团购点单商城' }}</span>
            <div class="wx-capsule">
              <span>•••</span>
              <span class="wx-cap-div"></span>
              <span>◎</span>
            </div>
          </div>

          <!-- 手机主体视口 -->
          <div class="wx-viewport" :class="{ 'no-pad': previewPage === 'menu' }" :style="{ background: state.theme.bg_color || '#f6f7f9' }">
            <!-- Tab 1: 首页 -->
            <template v-if="previewPage === 'index'">
              <div class="wx-card row" style="justify-content: space-between; padding: 8px 12px">
                <div>
                  <div style="font-weight: 700; font-size: 13px">📍 {{ primaryStore?.name || state.shop_name }}</div>
                  <div class="wx-muted">{{ primaryStore?.address || '距您 500m · 营业中' }}</div>
                </div>
                <span class="wx-chip" @click="previewPage = 'menu'">去点单 →</span>
              </div>

              <!-- 麦当劳式快捷双大卡 -->
              <div class="wx-dual-entry">
                <div class="wx-dual-card" :style="{ borderColor: state.theme.primary_color }" @click="previewPage = 'menu'">
                  <div style="font-size: 20px">🛍️</div>
                  <div style="font-weight: 800; font-size: 13px; margin-top: 2px">到店团购选购</div>
                  <div class="wx-muted">分类点单 · 合并下单</div>
                </div>
                <div class="wx-dual-card" @click="previewPage = 'mine'">
                  <div style="font-size: 20px">👑</div>
                  <div style="font-weight: 800; font-size: 13px; margin-top: 2px">我的会员礼遇</div>
                  <div class="wx-muted">余额储值 · 积分兑礼</div>
                </div>
              </div>

              <div
                v-for="comp in visibleComponents"
                :key="comp.id"
                class="wx-block"
                :class="{ selected: selectedId === comp.id }"
                @click="selectedId = comp.id; rightTab = 'props'"
              >
                <div v-if="comp.type === 'search'" class="wx-search" @click.stop="previewPage = 'menu'">🔍 {{ comp.props.placeholder || '搜索门店热门团购套餐' }}</div>
                <div v-else-if="comp.type === 'banner'" class="wx-banner" @click.stop="previewPage = 'menu'" :style="bannerBgStyle(comp.props.items?.[0])">
                  <div class="wx-banner-tag">{{ comp.props.items?.[0]?.tag || '视频号团购专享' }}</div>
                  <div class="wx-banner-title">{{ comp.props.items?.[0]?.title || state.shop_name }}</div>
                  <div class="wx-banner-sub">{{ comp.props.items?.[0]?.subtitle || '到店扫码核销 · 随时退过期退' }}</div>
                  <div v-if="(comp.props.items || []).length > 1" class="wx-banner-dots">共 {{ comp.props.items.length }} 张轮播</div>
                </div>
                <div v-else-if="comp.type === 'notice'" class="wx-notice" :style="{ background: comp.props.bg_color || '#fff7ed', color: comp.props.text_color || '#c2410c' }">
                  <strong>公告</strong> {{ comp.props.text }}
                </div>
                <div v-else-if="comp.type === 'quick_nav'" class="wx-card wx-qgrid">
                  <div v-for="(it, i) in comp.props.items || []" :key="i" class="wx-qitem" @click.stop="jumpQuickTarget(it.target)">
                    <div class="wx-qico" :style="{ background: it.color || '#fff1f2' }">{{ it.icon }}</div>
                    <span>{{ it.label }}</span>
                  </div>
                </div>
                <div v-else-if="comp.type === 'store_card'" class="wx-card row" style="justify-content: space-between; align-items: flex-start">
                  <div>
                    <div style="font-weight: 700; font-size: 13px">{{ primaryStore?.name || state.shop_name }}</div>
                    <div class="wx-muted">营业：{{ primaryStore?.business_hours || '09:00-22:00' }}</div>
                    <div class="wx-muted">📍 {{ primaryStore?.address || '自动同步团购门店' }}</div>
                  </div>
                  <div class="stack" style="gap: 4px">
                    <button class="wx-chip" @click.stop="openSimPanel('contact')">📞 拨号</button>
                    <button class="wx-chip" @click.stop="openSimPanel('contact')">🧭 导航</button>
                  </div>
                </div>
                <div v-else-if="comp.type === 'coupon_bar'" class="wx-card">
                  <div class="wx-sec-title">{{ comp.props.title || '进店先领券' }}</div>
                  <div class="row" style="overflow-x: auto; gap: 8px">
                    <div v-for="c in previewCoupons" :key="c.id" class="wx-coupon" :style="{ borderColor: state.theme.primary_color }">
                      <div style="font-weight: 700; font-size: 12px">{{ c.title }}</div>
                      <button class="wx-buy" :style="{ background: state.theme.primary_color }" @click.stop="simClaimCoupon(c)">{{ simClaimedCoupons.some(item => item.id === c.id) ? '已领取' : '立即领券' }}</button>
                    </div>
                  </div>
                </div>
                <div v-else-if="comp.type === 'product_list'">
                  <div class="row" style="justify-content: space-between; margin-bottom: 6px">
                    <strong style="font-size: 13px">{{ comp.props.title || '热门团购套餐' }}</strong>
                    <span class="wx-muted" style="cursor: pointer" @click.stop="previewPage = 'menu'">全部商品 ›</span>
                  </div>
                  <div :class="comp.props.layout === 'double' ? 'wx-prod-double' : 'stack'" style="gap: 8px">
                    <div v-for="p in shopProducts" :key="p.id" class="wx-prod-card" @click.stop="previewProduct = p; previewPage = 'product'">
                      <img v-if="p.cover_image_url" :src="p.cover_image_url" class="wx-prod-img" />
                      <div v-else class="wx-prod-img wx-prod-ph" :style="{ background: `linear-gradient(135deg, ${state.theme.primary_color}, #fb7185)` }">{{ p.title }}</div>
                      <div style="padding: 8px">
                        <div style="font-weight: 700; font-size: 12px">{{ p.title }}</div>
                        <div class="row" style="justify-content: space-between; margin-top: 6px">
                          <span class="mono" :style="{ color: state.theme.primary_color, fontWeight: 800 }">¥{{ ((p.price_fen || 0) / 100).toFixed(2) }}</span>
                          <button class="wx-buy" :style="{ background: state.theme.primary_color }" @click.stop="simAdd(p.id)">+ 选购</button>
                        </div>
                      </div>
                    </div>
                  </div>
                </div>
                <div v-else-if="comp.type === 'flash_sale'" class="wx-card" :style="{ borderLeft: `4px solid ${state.theme.primary_color}` }">
                  <div class="row" style="justify-content: space-between">
                    <div>
                      <div style="font-weight: 700; font-size: 13px">🔥 {{ comp.props.title }}</div>
                      <div class="wx-muted">{{ comp.props.subtitle }}</div>
                    </div>
                    <button class="wx-chip" @click.stop="previewPage = 'menu'">热抢中</button>
                  </div>
                </div>
                <div v-else-if="comp.type === 'booking_entry'" class="wx-card row" style="justify-content: space-between">
                  <div>
                    <div style="font-weight: 700; font-size: 13px">📅 {{ comp.props.title }}</div>
                    <div class="wx-muted">{{ comp.props.subtitle }}</div>
                  </div>
                  <button class="wx-chip" @click.stop="openSimPanel('booking')">免排队 →</button>
                </div>
                <div v-else-if="comp.type === 'member_banner'" class="wx-member-card" @click.stop="previewPage = 'mine'">
                  <div>
                    <div style="font-weight: 700; color: #fde68a; font-size: 13px">👑 {{ comp.props.title }}</div>
                    <div style="font-size: 11px; color: #cbd5e1">{{ comp.props.subtitle }}</div>
                  </div>
                  <span class="wx-member-btn">去我的</span>
                </div>
                <div v-else-if="comp.type === 'reviews'" class="wx-card">
                  <div class="wx-sec-title">{{ comp.props.title || '顾客真实好评' }}</div>
                  <div v-for="(r, ri) in previewReviews" :key="ri" style="padding: 6px 0; border-bottom: 1px solid #f1f5f9">
                    <div class="row" style="justify-content: space-between; font-size: 12px">
                      <strong>{{ r.user }}</strong>
                      <span style="color: #f59e0b">★★★★★</span>
                    </div>
                    <div class="wx-muted">{{ r.content }}</div>
                  </div>
                </div>
                <div v-else-if="comp.type === 'rich_text'" class="wx-card">
                  <div class="wx-sec-title">{{ comp.props.title }}</div>
                  <div class="wx-muted" style="line-height: 1.6">{{ comp.props.content }}</div>
                </div>
              </div>
            </template>

            <!-- Tab 2: 麦当劳式左右双栏点单选购页 + 底部黑色胶囊购物车 -->
            <div v-else-if="previewPage === 'menu'" class="wx-menu-wrap">
              <div class="wx-menu-head">
                <div style="font-weight: 700; font-size: 12px; color: #0f172a">📍 {{ primaryStore?.name || state.shop_name }} ▾</div>
                <input v-model="simSearch" class="wx-menu-search" placeholder="🔍 搜索套餐 / 菜品" />
              </div>
              <div class="wx-menu-split">
                <div class="wx-menu-cats">
                  <div
                    v-for="cat in menuCategories"
                    :key="cat.id"
                    class="wx-menu-cat"
                    :class="{ active: simCatId === cat.id }"
                    :style="simCatId === cat.id ? { color: state.theme.primary_color, borderLeftColor: state.theme.primary_color } : {}"
                    @click="simCatId = cat.id"
                  >
                    {{ cat.name }}
                  </div>
                </div>
                <div class="wx-menu-items">
                  <div v-for="p in simFilteredProducts" :key="p.id" class="wx-menu-item">
                    <img v-if="p.cover_image_url" :src="p.cover_image_url" class="wx-menu-thumb" @click="previewProduct = p; previewPage = 'product'" />
                    <div v-else class="wx-menu-thumb wx-prod-ph" :style="{ background: state.theme.primary_color }" @click="previewProduct = p; previewPage = 'product'">套餐</div>
                    <div class="wx-menu-meta">
                      <div class="wx-menu-title" @click="previewProduct = p; previewPage = 'product'">{{ p.title }}</div>
                      <div class="wx-muted" style="font-size: 10px">{{ p.content_desc || '到店扫码核销' }}</div>
                      <div class="row" style="justify-content: space-between; margin-top: 6px">
                        <span class="mono" :style="{ color: state.theme.primary_color, fontWeight: 800, fontSize: '13px' }">¥{{ ((p.price_fen || 0) / 100).toFixed(2) }}</span>
                        <div class="row" style="gap: 4px">
                          <button v-if="(simCart[p.id] || 0) > 0" class="sim-step sub" @click="simSub(p.id)">-</button>
                          <span v-if="(simCart[p.id] || 0) > 0" class="mono" style="font-size: 11px">{{ simCart[p.id] }}</span>
                          <button class="sim-step add" :style="{ background: state.theme.primary_color }" @click="simAdd(p.id)">+</button>
                        </div>
                      </div>
                    </div>
                  </div>
                  <div v-if="!simFilteredProducts.length" class="wx-muted" style="text-align: center; padding: 30px 8px">暂无商品</div>
                </div>
              </div>
              <!-- 麦当劳式黑色胶囊购物车 -->
              <div class="wx-cart-bar">
                <div class="row" style="gap: 8px">
                  <span class="wx-cart-badge" :style="{ background: state.theme.primary_color }">{{ simCartCount }}</span>
                  <div>
                    <div class="mono" style="color: #fff; font-weight: 800; font-size: 14px">¥{{ simCartTotal }}</div>
                    <div style="color: #94a3b8; font-size: 10px">支持多套餐合并结算</div>
                  </div>
                </div>
                <button class="wx-cart-go" :style="{ background: state.theme.primary_color }" @click="simCheckout">去结算</button>
              </div>
            </div>

            <!-- Tab 3: 订单与券码 -->
            <div v-else-if="previewPage === 'orders'" class="stack" style="gap: 8px">
              <div class="wx-card row" style="justify-content: space-around; font-size: 12px; padding: 8px">
                <button class="btn btn-sm" @click="simOrderFilter = 'unused'">待核销</button>
                <button class="btn btn-sm" @click="simOrderFilter = 'all'">全部订单</button>
                <button class="btn btn-sm" @click="simOrderFilter = 'refunded'">已退款</button>
              </div>
              <div v-for="order in simVisibleOrders" :key="order.voucher_code" class="wx-card stack" style="gap: 6px">
                <div class="row" style="justify-content: space-between">
                  <strong style="font-size: 13px">{{ order.title }} × {{ order.quantity }}</strong>
                  <span class="badge badge-green">{{ order.refunded ? '已退款（预览）' : '待到店核销（预览）' }}</span>
                </div>
                <div class="mono" :style="{ color: state.theme.primary_color, fontWeight: 800, fontSize: '16px', padding: '8px', background: '#f8fafc', borderRadius: '8px', textAlign: 'center' }">
                  券码：{{ order.voucher_code }}
                </div>
                <div class="row" style="justify-content: space-between">
                  <span class="wx-muted">未使用随时可退 · 过期自动退</span>
                  <button class="wx-chip" :disabled="order.refunded" @click="order.refunded = true">{{ order.refunded ? '已退款' : '申请退款' }}</button>
                </div>
              </div>
            </div>

            <!-- Tab 4: 我的（麦当劳级个人中心） -->
            <div v-else-if="previewPage === 'mine'" class="stack" style="gap: 8px">
              <div class="wx-mine-hero" :style="{ background: `linear-gradient(135deg, ${state.theme.primary_color}, #1e293b)` }">
                <div class="row" style="justify-content: space-between; align-items: center">
                  <div class="row" style="gap: 10px">
                    <div class="wx-mine-avatar">👤</div>
                    <div>
                      <div style="font-weight: 800; font-size: 14px">小周（演示会员）</div>
                      <div style="font-size: 11px; opacity: 0.9">银卡会员 · 138****0001</div>
                    </div>
                  </div>
                  <button class="wx-member-btn" @click="openSimPanel('code')">会员码</button>
                </div>
                <div style="margin-top: 10px">
                  <div class="row" style="justify-content: space-between; font-size: 10px; opacity: 0.9">
                    <span>成长值 180 / 500</span>
                    <span>升级金卡享 9 折</span>
                  </div>
                  <div style="height: 5px; background: rgba(255,255,255,0.25); border-radius: 99px; margin-top: 4px; overflow: hidden">
                    <div style="width: 36%; height: 100%; background: #fde047"></div>
                  </div>
                </div>
              </div>

              <div class="wx-card wx-asset-3">
                <div role="button" tabindex="0" @click="openSimPanel('recharge')" @keydown.enter="openSimPanel('recharge')">
                  <div class="mono" style="font-weight: 800; font-size: 15px">¥{{ (simBalance / 100).toFixed(2) }}</div>
                  <div class="wx-muted">储值余额</div>
                  <div style="font-size: 10px; font-weight: 600" :style="{ color: state.theme.primary_color }">去充值 ›</div>
                </div>
                <div role="button" tabindex="0" @click="openSimPanel('points')" @keydown.enter="openSimPanel('points')">
                  <div class="mono" style="font-weight: 800; font-size: 15px">{{ simPoints }}</div>
                  <div class="wx-muted">可用积分</div>
                  <div style="font-size: 10px; font-weight: 600" :style="{ color: state.theme.primary_color }">兑好礼 ›</div>
                </div>
                <div role="button" tabindex="0" @click="openSimPanel('coupons')" @keydown.enter="openSimPanel('coupons')">
                  <div class="mono" style="font-weight: 800; font-size: 15px">{{ simClaimedCoupons.length }}</div>
                  <div class="wx-muted">优惠券</div>
                  <div style="font-size: 10px; font-weight: 600" :style="{ color: state.theme.primary_color }">去使用 ›</div>
                </div>
              </div>

              <div class="wx-card stack" style="gap: 8px; font-size: 12px">
                <div class="row" role="button" tabindex="0" @click="previewPage = 'orders'" @keydown.enter="previewPage = 'orders'" style="justify-content: space-between; padding-bottom: 6px; border-bottom: 1px solid #f1f5f9">
                  <span>🎟️ 我的团购券</span><span class="wx-muted">查看全部 ›</span>
                </div>
                <div class="row" role="button" tabindex="0" @click="openSimPanel('booking')" @keydown.enter="openSimPanel('booking')" style="justify-content: space-between; padding-bottom: 6px; border-bottom: 1px solid #f1f5f9">
                  <span>📅 我的到店预约</span><span class="wx-muted">免排队预约 ›</span>
                </div>
                <div class="row" role="button" tabindex="0" @click="openSimPanel('share')" @keydown.enter="openSimPanel('share')" style="justify-content: space-between; padding-bottom: 6px; border-bottom: 1px solid #f1f5f9">
                  <span>💎 分销推广中心</span><span class="wx-muted">分享赚佣金 ›</span>
                </div>
                <div class="row" role="button" tabindex="0" @click="openSimPanel('contact')" @keydown.enter="openSimPanel('contact')" style="justify-content: space-between">
                  <span>📍 门店导航 / 联系客服</span><span class="wx-muted">{{ primaryStore?.name || '主门店' }} ›</span>
                </div>
              </div>
            </div>

            <!-- 子页：商品详情（展示 AI 电商详情长图） -->
            <div v-else class="stack" style="gap: 8px">
              <button class="btn" @click="previewPage = 'menu'">返回选购</button>
              <div class="wx-card">
                <div style="font-weight: 700; font-size: 15px">{{ activePreviewProduct?.title || '双人精选套餐' }}</div>
                <div class="mono" :style="{ color: state.theme.primary_color, fontSize: '20px', fontWeight: 800, margin: '6px 0' }">
                  ¥{{ ((activePreviewProduct?.price_fen || 6800) / 100).toFixed(2) }}
                </div>
                <div class="wx-muted">{{ activePreviewProduct?.content_desc || '套餐内容以门店上架为准' }}</div>
                <div class="row" style="margin-top: 12px"><button class="btn" :disabled="!activePreviewProduct" @click="simAdd(activePreviewProduct.id)">加入购物车</button><button class="btn btn-primary" :disabled="!activePreviewProduct || activePreviewProduct.stock <= 0" @click="simAdd(activePreviewProduct.id); simCheckout()">立即抢购</button></div>
              </div>
              <div class="wx-card">
                <div class="wx-sec-title">商品详情长图（同步自「图片生成 → AI 电商详情页」）</div>
                <template v-if="(activePreviewProduct?.detail_images || []).length">
                  <img v-for="(u, i) in activePreviewProduct.detail_images" :key="i" :src="u" style="width: 100%; border-radius: 8px; margin-bottom: 6px" />
                </template>
                <div v-else class="wx-muted">暂未绑定详情图：去「图片生成 → AI 电商详情页」出图后点“设为封面+详情图”即可实时显示。</div>
              </div>
            </div>
          </div>

          <!-- 微信底部 4 TabBar -->
          <div class="wx-tabbar" :style="{ gridTemplateColumns: `repeat(${tabItems.length}, 1fr)` }">
            <div
              v-for="tb in tabItems"
              :key="tb.pagePath"
              class="wx-tab"
              :class="{ active: previewPage === tabPathKey(tb.pagePath) }"
              :style="previewPage === tabPathKey(tb.pagePath) ? { color: state.theme.primary_color } : {}"
              @click="previewPage = tabPathKey(tb.pagePath)"
            >
              {{ tb.text }}
            </div>
          </div>
        </div>
      </div>

      <!-- 右栏：模块属性 / 全局风格 / 小程序与微信支付对接 -->
      <div class="card stack panel-col">
        <div class="tabs-bar" style="margin-bottom: 6px">
          <button class="tab-btn" :class="{ active: rightTab === 'props' }" @click="rightTab = 'props'">模块属性</button>
          <button class="tab-btn" :class="{ active: rightTab === 'global' }" @click="rightTab = 'global'">全局与导航</button>
          <button class="tab-btn" :class="{ active: rightTab === 'miniapp' }" @click="rightTab = 'miniapp'">小程序与支付对接</button>
        </div>

        <template v-if="rightTab === 'props'">
          <div v-if="selectedComp" class="stack">
            <div class="row" style="justify-content: space-between">
              <strong>正在编辑：{{ componentLabel(selectedComp.type) }}</strong>
              <span class="badge badge-blue mono">{{ selectedComp.type }}</span>
            </div>

            <div class="form-field" v-if="selectedComp.type === 'search'">
              <label>搜索框提示词</label>
              <input v-model="selectedComp.props.placeholder" class="input" />
            </div>

            <template v-else-if="selectedComp.type === 'banner'">
              <div class="row" style="justify-content: space-between">
                <span class="field-hint">支持多张轮播图（可选素材中心或图片生成产出的宣传图）</span>
                <button class="btn btn-sm" @click="addBannerSlide(selectedComp)">+ 添加轮播页</button>
              </div>
              <div v-for="(slide, si) in selectedComp.props.items" :key="si" class="card stack" style="background: var(--bg-subtle); padding: 10px">
                <div class="row" style="justify-content: space-between">
                  <strong>第 {{ Number(si) + 1 }} 张轮播</strong>
                  <button v-if="selectedComp.props.items.length > 1" class="btn btn-sm btn-soft" @click="selectedComp.props.items.splice(Number(si), 1)">删除</button>
                </div>
                <div class="form-field"><label>顶部角标</label><input v-model="slide.tag" class="input" /></div>
                <div class="form-field"><label>主标题</label><input v-model="slide.title" class="input" /></div>
                <div class="form-field"><label>副标题卖点</label><input v-model="slide.subtitle" class="input" /></div>
                <div class="form-field">
                  <label>选用素材中心图片（或留空使用纯色背景）</label>
                  <select v-model="slide.image_url" class="select">
                    <option value="">纯色背景（不使用图片）</option>
                    <option v-for="img in imageAssets" :key="img.id" :value="img.url">#{{ img.id }} {{ img.name }}</option>
                  </select>
                </div>
                <div class="form-field"><label>兜底背景色</label><input v-model="slide.bg" type="color" class="input" style="height: 34px" /></div>
              </div>
            </template>

            <template v-else-if="selectedComp.type === 'notice'">
              <div class="form-field"><label>公告正文</label><textarea v-model="selectedComp.props.text" class="textarea" rows="3"></textarea></div>
            </template>

            <template v-else-if="selectedComp.type === 'product_list'">
              <div class="form-field"><label>栏目标题</label><input v-model="selectedComp.props.title" class="input" /></div>
              <div class="form-field">
                <label>商品卡片排版样式</label>
                <select v-model="selectedComp.props.layout" class="select">
                  <option value="double">双列网格卡片（推荐）</option>
                  <option value="large">大图种草卡片</option>
                  <option value="list">紧凑单列列表</option>
                </select>
              </div>
              <div class="alert alert-info">商品分类、价格、库存、封面与详情长图自动实时读取「视频号团购 → 套餐商品」。</div>
            </template>

            <template v-else-if="selectedComp.type === 'quick_nav'">
              <div v-for="(it, i) in selectedComp.props.items" :key="i" class="row" style="gap: 6px">
                <input v-model="it.icon" class="input" style="width: 52px; text-align: center" />
                <input v-model="it.label" class="input" style="flex: 1" />
                <select v-model="it.target" class="select" style="width: 96px">
                  <option value="menu">选购点单</option>
                  <option value="orders">订单券码</option>
                  <option value="mine">我的会员</option>
                  <option value="booking">到店预约</option>
                </select>
              </div>
            </template>

            <template v-else-if="selectedComp.type === 'rich_text'">
              <div class="form-field"><label>标题</label><input v-model="selectedComp.props.title" class="input" /></div>
              <div class="form-field"><label>门店介绍正文</label><textarea v-model="selectedComp.props.content" class="textarea" rows="4"></textarea></div>
            </template>

            <template v-else>
              <div class="form-field" v-if="'title' in selectedComp.props"><label>模块标题</label><input v-model="selectedComp.props.title" class="input" /></div>
              <div class="form-field" v-if="'subtitle' in selectedComp.props"><label>副标题说明</label><input v-model="selectedComp.props.subtitle" class="input" /></div>
            </template>
          </div>
          <div v-else class="empty-state">点击中间手机首页的任意模块即可实时编辑属性</div>
        </template>

        <template v-else-if="rightTab === 'global'">
          <div class="form-field"><label>店铺名称</label><input v-model="state.shop_name" class="input" /></div>
          <div class="form-field"><label>小程序顶部导航标题</label><input v-model="state.miniapp.nav_title" class="input" /></div>
          <div class="form-field"><label>品牌主题色（同步写入小程序 TabBar 选中色）</label><input v-model="state.theme.primary_color" type="color" class="input" style="height: 38px" /></div>
          <div class="form-field"><label>页面背景底色</label><input v-model="state.theme.bg_color" type="color" class="input" style="height: 38px" /></div>
          <div class="card-title" style="margin-top: 6px">底部 4 Tab 导航（严格匹配微信 tabBar，保留 2~4 项）</div>
          <div class="stack" style="gap: 8px">
            <div v-for="(tb, idx) in tabItems" :key="tb.pagePath" class="row" style="gap: 6px">
              <span class="badge badge-gray mono" style="width: 72px; text-align: center">{{ tabPathKey(tb.pagePath) }}</span>
              <input v-model="tb.text" class="input" style="flex: 1" />
              <button v-if="tabItems.length > 2 && tb.pagePath !== 'pages/index/index'" class="btn btn-sm btn-soft" @click="tabItems.splice(idx, 1)">移除</button>
            </div>
            <div class="row" v-if="availableTabAdditions.length" style="flex-wrap: wrap; gap: 6px">
              <button v-for="opt in availableTabAdditions" :key="opt.pagePath" class="btn btn-sm" @click="tabItems.push({ ...opt })">+ 恢复「{{ opt.text }}」</button>
            </div>
          </div>
        </template>

        <!-- 小程序双模式接入 + 普通微信支付收款配置 -->
        <template v-else>
          <div class="stack" style="gap: 10px">
            <div class="card-title">一、选择小程序接入方式</div>
            <div class="stack" style="gap: 8px">
              <label class="mode-card" :class="{ active: state.miniapp.access_mode !== 'merchant_own' }">
                <input type="radio" value="platform_public" v-model="state.miniapp.access_mode" />
                <div>
                  <strong>模式 A：使用平台公共小程序（零门槛推荐）</strong>
                  <div class="field-hint">无需自己注册小程序、无需买服务器域名；系统自动分配本店专属入口路径，装修完点发布立刻开店</div>
                </div>
              </label>
              <label class="mode-card" :class="{ active: state.miniapp.access_mode === 'merchant_own' }">
                <input type="radio" value="merchant_own" v-model="state.miniapp.access_mode" />
                <div>
                  <strong>模式 B：接入我自己的微信小程序</strong>
                  <div class="field-hint">品牌独立展示，填写自有 AppID 与小程序码，一键下载已注入平台 HTTPS 域名的完整代码包上传审核</div>
                </div>
              </label>
            </div>

            <!-- 模式 A 展示区 -->
            <div v-if="state.miniapp.access_mode !== 'merchant_own'" class="card stack" style="background: var(--bg-subtle); padding: 12px; gap: 8px">
              <div class="row" style="justify-content: space-between">
                <strong>{{ platformDefaults.public_miniapp?.name || '来客同城团购（平台公共版）' }}</strong>
                <span class="badge badge-green">{{ platformDefaults.public_miniapp?.enabled !== false ? '平台已启用' : '待总后台开启' }}</span>
              </div>
              <div class="field-hint mono">平台统一 API 域名：{{ platformDefaults.api_base_url || state.miniapp.api_base_url }}</div>
              <div class="field-hint mono">本店专属小程序路径：{{ platformDefaults.public_miniapp?.entry_path || `pages/index/index?merchant_id=${state.merchant_id}` }}</div>
              <div v-if="platformDefaults.public_miniapp?.app_id" class="field-hint mono">公共小程序 AppID：{{ platformDefaults.public_miniapp.app_id }}</div>
              <div class="row" style="gap: 8px">
                <button class="btn btn-primary btn-sm" @click="showQrModal = true">查看本店扫码预览</button>
                <button class="btn btn-sm" @click="openCustomerPreview">直接打开顾客端</button>
              </div>
            </div>

            <!-- 模式 B 表单区 -->
            <div v-else class="card stack" style="background: var(--bg-subtle); padding: 12px; gap: 8px">
              <div class="form-field">
                <label>我的微信小程序 AppID</label>
                <input v-model="state.miniapp.app_id" class="input mono" placeholder="如：wx1234567890abcdef" />
              </div>
              <div class="form-field">
                <label>小程序 AppSecret（选填，已存：{{ state.miniapp.app_secret_masked || '未配置' }}；绝不写入下载包）</label>
                <input v-model="secretInputs.app_secret" type="password" class="input mono" placeholder="用于微信登录/生成太阳码，留空保留原值" />
              </div>
              <div class="form-field">
                <label>我的自有小程序码图片（可选素材库或粘贴 URL）</label>
                <div class="row" style="gap: 6px">
                  <input v-model="state.miniapp.qr_code_url" class="input mono" style="flex: 1" placeholder="/media/... 或 https://..." />
                  <select class="select" style="width: 120px" @change="state.miniapp.qr_code_url = ($event.target as HTMLSelectElement).value">
                    <option value="">选素材图</option>
                    <option v-for="img in imageAssets" :key="img.id" :value="img.url">#{{ img.id }} {{ img.name }}</option>
                  </select>
                </div>
              </div>
              <div v-if="state.miniapp.qr_code_url" style="text-align: center">
                <img :src="state.miniapp.qr_code_url" style="width: 110px; height: 110px; object-fit: contain; border-radius: 8px; border: 1px solid var(--border-color); background: #fff" />
              </div>
              <div class="form-field">
                <label>小程序后端接口域名（默认自动继承总后台正式域名）</label>
                <input v-model="state.miniapp.api_base_url" class="input mono" :placeholder="platformDefaults.api_base_url || 'https://api.your-domain.com'" />
              </div>
              <div class="row" style="gap: 8px; flex-wrap: wrap">
                <button class="btn btn-primary btn-sm" :disabled="downloading" @click="downloadMiniappZip">
                  {{ downloading ? '打包中...' : '保存并下载完整 4 Tab 代码包 (.zip)' }}
                </button>
                <button class="btn btn-sm" @click="downloadConfigJs">仅下载 config.js</button>
              </div>
              <div class="field-hint">
                安全保障：下载的 `.zip` 与 `config.js` <strong>绝对不包含 AppSecret 与微信支付私钥</strong>，解压用微信开发者工具导入即可直接提审。
              </div>
            </div>

            <!-- 二、普通微信支付收款配置 -->
            <div class="card-title" style="margin-top: 6px">二、普通微信支付收款配置（资金直达本店）</div>
            <div class="alert alert-info" style="margin: 0">
              收款资金归属本店普通微信支付商户号（与平台隔离，不做二清）；此处可先安全脱敏保存收款凭据。当前演示环境采用模拟支付出券，正式上线接入微信支付回调后启用实付收款。
            </div>
            <label class="row" style="gap: 8px; font-size: 12px; font-weight: 600">
              <input type="checkbox" v-model="wechatPay.enabled" />
              <span>启用本店普通微信支付收款</span>
            </label>
            <div class="form-field">
              <label>微信支付商户号 (mchid)</label>
              <input v-model="wechatPay.mchid" class="input mono" placeholder="如：1600000001" />
            </div>
            <div class="form-field">
              <label>商户 API 证书序列号 (cert_serial_no)</label>
              <input v-model="wechatPay.cert_serial_no" class="input mono" placeholder="40 位十六进制证书序列号" />
            </div>
            <div class="form-field">
              <label>APIv3 密钥（已存：{{ wechatPay.api_v3_key_masked || '未配置' }}，留空不修改）</label>
              <input v-model="secretInputs.api_v3_key" type="password" class="input mono" placeholder="32 位 APIv3 密钥，脱敏保管" />
            </div>
            <div class="form-field">
              <label>商户私钥 apiclient_key.pem（已存：{{ wechatPay.private_key_masked || '未配置' }}，留空不修改）</label>
              <textarea v-model="secretInputs.private_key" class="textarea mono" rows="2" placeholder="粘贴 PEM 私钥内容，仅保存在服务端安全库"></textarea>
            </div>
            <button class="btn btn-primary btn-sm" :disabled="saving" @click="saveDraft">保存小程序与支付配置</button>
          </div>
        </template>
      </div>
    </div>

    <!-- 手机扫码预览弹窗 -->
    <div v-if="simPanel" class="modal-mask" role="dialog" aria-modal="true" aria-label="模拟器操作预览" @click.self="simPanel = ''" @keydown.esc="simPanel = ''">
      <div class="modal-box" style="max-width: 460px">
        <div class="modal-header"><h3>{{ simPanelTitles[simPanel] }} · 预览</h3><button class="btn" @click="simPanel = ''">关闭</button></div>
        <p class="field-hint">以下操作仅在模拟器预览，不产生真实订单、支付或会员变动。</p>
        <div v-if="simPanel === 'code'" class="alert alert-info mono">MEMBER-PREVIEW-001<br />到店出示此处展示的会员码</div>
        <div v-else-if="simPanel === 'recharge'" class="stack"><strong>当前余额 ¥{{ (simBalance / 100).toFixed(2) }}</strong><button v-for="pkg in [{pay: 10000, gift: 1500}, {pay: 30000, gift: 6000}]" :key="pkg.pay" class="btn btn-primary" @click="simBalance += pkg.pay + pkg.gift">充 ¥{{ pkg.pay / 100 }} 赠 ¥{{ pkg.gift / 100 }} · 体验到账</button></div>
        <div v-else-if="simPanel === 'points'" class="stack"><strong>可用积分 {{ simPoints }}</strong><button v-for="gift in [{id: 1, title: '到店小礼', points: 30}, {id: 2, title: '专属好礼', points: 60}]" :key="gift.id" class="btn" :disabled="simPoints < gift.points" @click="simPoints -= gift.points; simMessage = `已兑换${gift.title}（预览）`">{{ gift.title }} · {{ gift.points }} 积分兑换</button><p role="status">{{ simMessage }}</p></div>
        <div v-else-if="simPanel === 'coupons'" class="stack"><p v-if="!simClaimedCoupons.length">还没有领取优惠券，可回首页领券。</p><div v-for="coupon in simClaimedCoupons" :key="coupon.id" class="row"><strong>{{ coupon.title }}</strong><button class="btn" @click="previewPage = 'menu'; simPanel = ''">去使用</button></div><button class="btn" @click="previewPage = 'index'; simPanel = ''">去首页领券</button></div>
        <div v-else-if="simPanel === 'booking'" class="stack"><label>到店称呼<input v-model="simBookingName" class="input" placeholder="您的称呼" /></label><button class="btn btn-primary" @click="simMessage = `预约已受理，${simBookingName || '顾客'}的核销码：B-PREVIEW-001`">提交预约预览</button><p role="status">{{ simMessage }}</p></div>
        <div v-else-if="simPanel === 'contact'" class="stack"><strong>{{ primaryStore?.name || state.shop_name }}</strong><p>导航地址：{{ primaryStore?.address || '请先配置门店地址' }}</p><p>联系电话：{{ primaryStore?.phone || '请先配置门店电话' }}</p></div>
        <div v-else class="stack"><p>分享店铺专属链接，顾客可进入团购选购。</p><code>{{ customerShopUrl }}</code><button class="btn" @click="copyShopUrl">复制店铺链接</button></div>
      </div>
    </div>
    <div v-if="showQrModal" class="modal-mask" @click.self="showQrModal = false">
      <div class="modal-box" style="max-width: 440px; text-align: center">
        <div class="modal-header">
          <h3>店铺实机扫码预览</h3>
          <button class="btn btn-sm" @click="showQrModal = false">关闭</button>
        </div>
        <div class="stack" style="align-items: center; gap: 12px; padding: 10px 0">
          <div class="field-hint">
            {{ state.miniapp.access_mode === 'merchant_own' && state.miniapp.qr_code_url ? '下方展示您绑定的自有微信小程序码与实机 H5 预览链接：' : '点击「发布上线」后，扫码或直接打开下方链接即可体验麦当劳级 4 Tab 团购店铺：' }}
          </div>
          <img
            :src="displayQrSrc"
            alt="店铺预览二维码"
            style="width: 200px; height: 200px; object-fit: contain; border: 1px solid var(--border-color); border-radius: 10px; padding: 6px; background: #fff"
          />
          <input :value="customerShopUrl" readonly class="input mono" style="text-align: center; font-size: 12px" />
          <div class="row">
            <button class="btn btn-primary btn-sm" @click="openCustomerPreview">直接在新标签打开</button>
            <button class="btn btn-sm" @click="copyShopUrl">复制链接</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api, getStoredToken } from '@/api/client'
import { pushToast, session } from '@/store/session'

const PALETTE = [
  { type: 'search', label: '搜索栏', icon: '🔍' },
  { type: 'banner', label: '轮播大图', icon: '🖼️' },
  { type: 'notice', label: '公告横幅', icon: '📢' },
  { type: 'quick_nav', label: '金刚导航', icon: '🧭' },
  { type: 'store_card', label: '门店名片', icon: '📍' },
  { type: 'coupon_bar', label: '领券中心', icon: '🎟️' },
  { type: 'product_list', label: '团购商品', icon: '🛍️' },
  { type: 'flash_sale', label: '限时秒杀', icon: '🔥' },
  { type: 'booking_entry', label: '到店预约', icon: '📅' },
  { type: 'member_banner', label: '会员储值', icon: '👑' },
  { type: 'reviews', label: '顾客好评', icon: '⭐' },
  { type: 'rich_text', label: '品牌故事', icon: '📝' },
]

function componentLabel(type: string) {
  return PALETTE.find((x) => x.type === type)?.label || type
}

function defaultPropsFor(type: string): any {
  switch (type) {
    case 'search': return { placeholder: '搜索热门团购套餐 / 服务' }
    case 'banner': return { items: [{ tag: '视频号团购专享', title: state.shop_name || '门店超值团购', subtitle: '到店出示券码即可核销 · 随时退', bg: state.theme.primary_color }] }
    case 'notice': return { text: '新客进店先领券，视频号下单享专属到店好礼！', bg_color: '#fff7ed', text_color: '#c2410c' }
    case 'quick_nav': return { items: [{ icon: '🍔', label: '点单选购', target: 'menu', color: '#fff1f2' }, { icon: '📅', label: '到店预约', target: 'booking', color: '#eff6ff' }, { icon: '👑', label: '我的会员', target: 'mine', color: '#fefce8' }, { icon: '🎟️', label: '订单券码', target: 'orders', color: '#f0fdf4' }] }
    case 'store_card': return { show_phone: true, show_nav: true }
    case 'coupon_bar': return { title: '进店先领优惠券' }
    case 'product_list': return { title: '热卖团购套餐', layout: 'double' }
    case 'flash_sale': return { title: '限时秒杀 · 拼团特惠', subtitle: '每日限量特惠，抢完恢复原价' }
    case 'booking_entry': return { title: '在线预约到店服务', subtitle: '提前锁定时段，到店免排队' }
    case 'member_banner': return { title: '加入会员 · 储值赠金积分兑礼', subtitle: '消费笔笔攒积分，老客好礼随时兑' }
    case 'reviews': return { title: '到店顾客真实好评' }
    case 'rich_text': return { title: '门店品牌故事', content: '严选优质原料与专业服务，所有团购套餐支持未消费随时退款。' }
    default: return {}
  }
}

const state = reactive<any>({
  merchant_id: 1,
  shop_name: '我的团购小程序',
  version: 1,
  published_at: '',
  theme: { primary_color: '#c62d33', bg_color: '#f6f7f9', preset: 'food_red' },
  miniapp: {
    access_mode: 'platform_public',
    app_id: '',
    app_secret_masked: '',
    qr_code_url: '',
    api_base_url: window.location.origin.replace(':5173', ':8000'),
    nav_title: '团购点单商城',
  },
})

const wechatPay = reactive({
  enabled: false,
  mchid: '',
  cert_serial_no: '',
  api_v3_key_masked: '',
  private_key_masked: '',
})

const secretInputs = reactive({
  app_secret: '',
  api_v3_key: '',
  private_key: '',
})

const platformDefaults = reactive<any>({
  api_base_url: '',
  public_miniapp: { enabled: true, name: '来客同城团购（平台公共版）', app_id: '', qr_code_url: '', entry_path: '' },
})

const components = ref<any[]>([])
const presets = ref<any[]>([])
const selectedId = ref('')
const previewPage = ref<'index' | 'menu' | 'orders' | 'mine' | 'product'>('index')
const rightTab = ref<'props' | 'global' | 'miniapp'>('props')
const shopProducts = ref<any[]>([])
const shopCategories = ref<any[]>([])
const previewProduct = ref<any>(null)
const stores = ref<any[]>([])
const coupons = ref<any[]>([])
const imageAssets = ref<any[]>([])
const showQrModal = ref(false)

// 模拟器内点单选购交互状态
const simCatId = ref<number>(0)
const simSearch = ref('')
const simCart = reactive<Record<number, number>>({})

const menuCategories = computed(() => [{ id: 0, name: '全部热卖' }, ...shopCategories.value])
const simFilteredProducts = computed(() => {
  const q = simSearch.value.trim().toLowerCase()
  return shopProducts.value.filter((p) => {
    const catOk = simCatId.value === 0 || Number(p.category_id || 0) === simCatId.value
    const kwOk = !q || `${p.title} ${p.content_desc || ''}`.toLowerCase().includes(q)
    return catOk && kwOk
  })
})
const simCartCount = computed(() => Object.values(simCart).reduce((s, n) => s + (n || 0), 0))
const simCartTotal = computed(() => {
  let fen = 0
  for (const p of shopProducts.value) {
    fen += (simCart[p.id] || 0) * (p.price_fen || 0)
  }
  return (fen / 100).toFixed(2)
})
function simAdd(id: number) {
  const product = shopProducts.value.find(p => p.id === id)
  if (!product || (simCart[id] || 0) >= (product.stock ?? 0)) return pushToast('已达当前库存上限', 'warn')
  simCart[id] = (simCart[id] || 0) + 1
  pushToast('已加入模拟购物车', 'success')
}
function simSub(id: number) {
  const cur = simCart[id] || 0
  if (cur <= 1) delete simCart[id]
  else simCart[id] = cur - 1
}

const simOrders = ref<any[]>([])
const simOrderFilter = ref('all')
const simVisibleOrders = computed(() => simOrders.value.filter(o => simOrderFilter.value === 'all' || (simOrderFilter.value === 'refunded' ? o.refunded : !o.refunded)))
const simClaimedCoupons = ref<any[]>([])
const simPanel = ref('')
const simPanelTitles: Record<string, string> = { code: '会员码', recharge: '会员储值', points: '积分兑换', coupons: '我的优惠券', booking: '到店预约', contact: '门店导航与拨号', share: '分销推广' }
const simBalance = ref(8000)
const simPoints = ref(360)
const simMessage = ref('')
const simBookingName = ref('')
function openSimPanel(panel: string) { simMessage.value = ''; simPanel.value = panel }
function simClaimCoupon(coupon: any) {
  if (!simClaimedCoupons.value.some(c => c.id === coupon.id)) simClaimedCoupons.value.push(coupon)
  pushToast('领券成功（预览），可在我的优惠券中查看', 'success')
}
function simCheckout() {
  if (!simCartCount.value) return pushToast('请先选择套餐', 'warn')
  for (const product of shopProducts.value) {
    if (simCart[product.id]) simOrders.value.unshift({ title: product.title, quantity: simCart[product.id], refunded: false, voucher_code: `V-PREVIEW-${simOrders.value.length + 1}` })
  }
  for (const id of Object.keys(simCart)) delete simCart[Number(id)]
  previewPage.value = 'orders'
}

const DEFAULT_TABS = [
  { pagePath: 'pages/index/index', text: '首页' },
  { pagePath: 'pages/menu/menu', text: '选购' },
  { pagePath: 'pages/orders/orders', text: '订单' },
  { pagePath: 'pages/mine/mine', text: '我的' },
]
const ALLOWED_TAB_PATHS = new Set(DEFAULT_TABS.map((x) => x.pagePath))
const tabItems = ref<{ pagePath: string; text: string }[]>(DEFAULT_TABS.map((x) => ({ ...x })))
const availableTabAdditions = computed(() =>
  DEFAULT_TABS.filter((d) => !tabItems.value.some((cur) => cur.pagePath === d.pagePath)),
)

function tabPathKey(pagePath: string): 'index' | 'menu' | 'orders' | 'mine' {
  if (pagePath.includes('menu')) return 'menu'
  if (pagePath.includes('orders')) return 'orders'
  if (pagePath.includes('mine') || pagePath.includes('member')) return 'mine'
  return 'index'
}

function jumpQuickTarget(target: string) {
  if (target === 'menu' || target === 'products') previewPage.value = 'menu'
  else if (target === 'orders') previewPage.value = 'orders'
  else if (target === 'mine' || target === 'member') previewPage.value = 'mine'
  else if (target === 'booking') openSimPanel('booking')
  else previewPage.value = 'menu'
}

const verifying = ref(false)
const verifyResult = ref<any>(null)
const verifyError = ref('')
async function verifyMiniapp() {
  if (verifying.value) return
  verifying.value = true
  verifyResult.value = null
  verifyError.value = ''
  try {
    verifyResult.value = await api.post('/api/v1/merchant/shop-design/miniapp/verify', {
      app_id: state.miniapp.app_id.trim(), app_secret: secretInputs.app_secret.trim() || undefined,
    })
    if (verifyResult.value.valid) state.miniapp.access_mode = 'merchant_own'
  } catch (e: any) { verifyError.value = e.message || '联通失败，请核对 AppID 与密钥后重试' }
  finally { verifying.value = false }
}

const saving = ref(false)
const publishing = ref(false)
const downloading = ref(false)

const customerShopUrl = computed(() => `${window.location.origin}/#/c/group-buy/${state.merchant_id || session.user?.merchant_id || 1}`)
const displayQrSrc = computed(() => {
  if (state.miniapp.access_mode === 'merchant_own' && state.miniapp.qr_code_url) {
    return state.miniapp.qr_code_url
  }
  if (state.miniapp.access_mode !== 'merchant_own' && platformDefaults.public_miniapp?.qr_code_url) {
    return platformDefaults.public_miniapp.qr_code_url
  }
  return `https://api.qrserver.com/v1/create-qr-code/?size=200x200&data=${encodeURIComponent(customerShopUrl.value)}`
})

function bannerBgStyle(slide: any) {
  if (slide?.image_url) {
    return {
      backgroundImage: `linear-gradient(to top, rgba(0,0,0,0.62), rgba(0,0,0,0.18)), url(${slide.image_url})`,
      backgroundSize: 'cover',
      backgroundPosition: 'center',
    }
  }
  return { background: slide?.bg || state.theme.primary_color }
}

function addBannerSlide(comp: any) {
  if (!Array.isArray(comp.props.items)) comp.props.items = []
  comp.props.items.push({
    tag: '限时推荐',
    title: '新客到店特惠套餐',
    subtitle: '点击立即查看团购详情',
    image_url: '',
    bg: state.theme.primary_color,
  })
}

function buildMiniappPayload() {
  const payPayload: any = {
    enabled: Boolean(wechatPay.enabled),
    mchid: (wechatPay.mchid || '').trim(),
    cert_serial_no: (wechatPay.cert_serial_no || '').trim(),
  }
  if (secretInputs.api_v3_key.trim()) payPayload.api_v3_key = secretInputs.api_v3_key.trim()
  if (secretInputs.private_key.trim()) payPayload.private_key = secretInputs.private_key.trim()

  const payload: any = {
    access_mode: state.miniapp.access_mode === 'merchant_own' ? 'merchant_own' : 'platform_public',
    app_id: (state.miniapp.app_id || '').trim(),
    qr_code_url: (state.miniapp.qr_code_url || '').trim(),
    api_base_url: (state.miniapp.api_base_url || platformDefaults.api_base_url || window.location.origin.replace(':5173', ':8000')).trim(),
    nav_title: (state.miniapp.nav_title || state.shop_name || '团购点单商城').trim(),
    tab_bar: tabItems.value
      .filter((it) => ALLOWED_TAB_PATHS.has(it.pagePath))
      .map((it) => ({ pagePath: it.pagePath, text: (it.text || '').trim() || '栏目' })),
    wechat_pay: payPayload,
  }
  if (secretInputs.app_secret.trim()) {
    payload.app_secret = secretInputs.app_secret.trim()
  }
  return payload
}

function hydrateState(res: any) {
  if (!res) return
  state.merchant_id = res.merchant_id ?? state.merchant_id
  state.shop_name = res.shop_name ?? state.shop_name
  state.version = res.version ?? state.version
  state.published_at = res.published_at ?? state.published_at
  if (res.theme) state.theme = { ...state.theme, ...res.theme }
  if (res.miniapp) {
    state.miniapp = {
      access_mode: res.miniapp.access_mode || 'platform_public',
      app_id: res.miniapp.app_id || '',
      app_secret_masked: res.miniapp.app_secret_masked || '',
      qr_code_url: res.miniapp.qr_code_url || '',
      api_base_url: res.miniapp.api_base_url || platformDefaults.api_base_url || state.miniapp.api_base_url,
      nav_title: res.miniapp.nav_title || state.shop_name,
    }
    const wp = res.miniapp.wechat_pay || {}
    wechatPay.enabled = Boolean(wp.enabled)
    wechatPay.mchid = wp.mchid || ''
    wechatPay.cert_serial_no = wp.cert_serial_no || ''
    wechatPay.api_v3_key_masked = wp.api_v3_key_masked || ''
    wechatPay.private_key_masked = wp.private_key_masked || ''
    secretInputs.app_secret = ''
    secretInputs.api_v3_key = ''
    secretInputs.private_key = ''

    if (Array.isArray(res.miniapp.tab_bar) && res.miniapp.tab_bar.length >= 2) {
      const valid = res.miniapp.tab_bar
        .filter((it: any) => it?.pagePath && ALLOWED_TAB_PATHS.has(String(it.pagePath)))
        .map((it: any) => ({ pagePath: String(it.pagePath), text: String(it.text || '栏目') }))
      tabItems.value = valid.length >= 2 ? valid : DEFAULT_TABS.map((x) => ({ ...x }))
    }
  }
}

async function copyShopUrl() {
  try {
    await navigator.clipboard.writeText(customerShopUrl.value)
    pushToast('已复制店铺链接', 'success')
  } catch {
    pushToast('请手动复制输入框链接', 'info')
  }
}

async function rollbackDraft() {
  try {
    const res = await api.post('/api/v1/merchant/shop-design/rollback', {})
    hydrateState(res)
    components.value = res?.draft_schema?.components || []
    pushToast('已将草稿恢复为最近一次已发布版本', 'success')
  } catch (e: any) {
    pushToast(e.message || '恢复失败', 'error')
  }
}

const visibleComponents = computed(() => components.value.filter((c) => c.visible !== false))
const selectedComp = computed(() => components.value.find((c) => c.id === selectedId.value) || null)
const primaryStore = computed(() => stores.value[0] || null)
const activePreviewProduct = computed(() => previewProduct.value || shopProducts.value[0] || null)
const previewCoupons = computed(() => coupons.value.length ? coupons.value : [{ id: 1, title: '新客满 100 减 15' }, { id: 2, title: '周末双人立减券' }])
const previewReviews = [
  { user: '陈女士 · 已核销', content: '在视频号刷到团购直接小程序点单，到店扫码核销超快，环境和服务都很棒！' },
  { user: '张先生 · 回头客', content: '套餐性价比很高，余额储值和积分兑礼都在「我的」里一目了然。' },
]

function addComponent(type: string) {
  const id = `${type}_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`
  components.value.push({ id, type, visible: true, props: defaultPropsFor(type) })
  selectedId.value = id
  previewPage.value = 'index'
  rightTab.value = 'props'
}

function moveComponent(idx: number, delta: number) {
  const next = idx + delta
  if (next < 0 || next >= components.value.length) return
  const [item] = components.value.splice(idx, 1)
  components.value.splice(next, 0, item)
}

function removeComponent(idx: number) {
  const removed = components.value.splice(idx, 1)[0]
  if (selectedId.value === removed?.id) {
    selectedId.value = components.value[0]?.id || ''
  }
}

function applyPreset(p: any) {
  state.theme = { ...state.theme, ...(p.theme || {}), preset: p.key }
  components.value = JSON.parse(JSON.stringify(p.schema?.components || []))
  selectedId.value = components.value[0]?.id || ''
  pushToast(`已套用「${p.name}」主题，可继续微调后点发布上线`, 'success')
}

function openCustomerPreview() {
  const mid = state.merchant_id || session.user?.merchant_id || 1
  window.open(`/#/c/group-buy/${mid}`, '_blank')
}

async function saveDraft(): Promise<boolean> {
  saving.value = true
  try {
    const res = await api.put('/api/v1/merchant/shop-design/draft', {
      shop_name: state.shop_name,
      theme: state.theme,
      miniapp: buildMiniappPayload(),
      draft_schema: { components: components.value },
    })
    hydrateState(res)
    pushToast('装修与小程序配置已保存草稿', 'success')
    return true
  } catch (e: any) {
    pushToast(e.message || '保存草稿失败', 'error')
    return false
  } finally {
    saving.value = false
  }
}

async function publishShop() {
  publishing.value = true
  try {
    const res = await api.post('/api/v1/merchant/shop-design/publish', {
      shop_name: state.shop_name,
      theme: state.theme,
      miniapp: buildMiniappPayload(),
      draft_schema: { components: components.value },
    })
    hydrateState(res)
    pushToast(`已发布上线（v${res.version}），小程序与顾客端立即生效！`, 'success')
  } catch (e: any) {
    pushToast(e.message || '发布失败', 'error')
  } finally {
    publishing.value = false
  }
}

async function downloadMiniappZip() {
  downloading.value = true
  try {
    const saved = await saveDraft()
    if (!saved) return
    const res = await fetch('/api/v1/merchant/shop-design/miniapp-package.zip', {
      headers: { Authorization: `Bearer ${getStoredToken()}` },
    })
    if (!res.ok) throw new Error(`下载失败 (${res.status})`)
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `laike-miniapp-merchant-${state.merchant_id || 1}.zip`
    a.click()
    URL.revokeObjectURL(url)
    pushToast('麦当劳级 4 Tab 原生微信小程序包（.zip）已下载，解压导入微信开发者工具即可上传！', 'success')
  } catch (e: any) {
    pushToast(e.message || '打包下载失败', 'error')
  } finally {
    downloading.value = false
  }
}

async function downloadConfigJs() {
  try {
    const saved = await saveDraft()
    if (!saved) return
    const res = await fetch('/api/v1/merchant/shop-design/config-js', {
      headers: { Authorization: `Bearer ${getStoredToken()}` },
    })
    if (!res.ok) throw new Error(`下载失败 (${res.status})`)
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = 'config.js'
    a.click()
    URL.revokeObjectURL(url)
    pushToast('已下载不含密钥的 config.js 配置文件', 'success')
  } catch (e: any) {
    pushToast(e.message || '下载 config.js 失败', 'error')
  }
}

async function loadAll() {
  try {
    const [cfg, ps, st, pr, cats, cp, asRes, defs] = await Promise.all([
      api.get('/api/v1/merchant/shop-design/config'),
      api.get('/api/v1/merchant/shop-design/presets'),
      api.get('/api/v1/merchant/group-buy/stores').catch(() => []),
      api.get('/api/v1/merchant/group-buy/products').catch(() => []),
      api.get('/api/v1/merchant/group-buy/categories').catch(() => []),
      api.get('/api/v1/merchant/group-buy/campaigns').catch(() => []),
      api.get('/api/v1/merchant/assets', { page_size: 100 }).catch(() => []),
      api.get('/api/v1/merchant/shop-design/platform-defaults').catch(() => null),
    ])
    if (defs) Object.assign(platformDefaults, defs)
    hydrateState(cfg)
    components.value = cfg?.draft_schema?.components || cfg?.published_schema?.components || []
    selectedId.value = components.value[0]?.id || ''
    presets.value = Array.isArray(ps) ? ps : ps?.items || []
    stores.value = Array.isArray(st) ? st : st?.items || []
    shopProducts.value = (Array.isArray(pr) ? pr : pr?.items || []).filter((p: any) => p.status !== 'off_sale')
    shopCategories.value = Array.isArray(cats) ? cats : cats?.items || []
    const allCamps = Array.isArray(cp) ? cp : cp?.items || []
    coupons.value = allCamps.filter((c: any) => c.campaign_type === 'coupon')
    const allAssets = Array.isArray(asRes) ? asRes : asRes?.items || []
    imageAssets.value = allAssets.filter((a: any) => (a.asset_type || a.file_type || a.media_type) === 'image')
  } catch (e: any) {
    pushToast(e.message || '加载店铺装修失败', 'error')
  }
}

onMounted(loadAll)
</script>

<style scoped>
.miniapp-steps { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 24px; }
.miniapp-steps h3 { font-size: 16px; margin: 0; }
.miniapp-steps .btn { min-height: 44px; }
.miniapp-steps code, .miniapp-steps .mono { overflow-wrap: anywhere; }
@media (max-width: 1000px) { .miniapp-steps { grid-template-columns: 1fr; } }
.swatch { display: inline-block; width: 10px; height: 10px; border-radius: 50%; margin-right: 4px; }
.designer-grid { display: grid; grid-template-columns: 270px 390px 1fr; gap: 16px; align-items: start; }
@media (max-width: 1180px) { .designer-grid { grid-template-columns: 1fr; } }
.panel-col { max-height: 820px; overflow-y: auto; }
.palette-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
.palette-btn { display: flex; align-items: center; gap: 6px; padding: 8px 10px; border: 1px solid var(--border-color); border-radius: 8px; background: var(--bg-subtle); cursor: pointer; font-size: 12px; color: var(--text-primary); }
.palette-btn:hover { border-color: var(--brand-red); background: var(--brand-red-soft); }
.palette-ico { font-size: 15px; }
.layer-list { display: flex; flex-direction: column; gap: 6px; }
.layer-item { display: flex; align-items: center; justify-content: space-between; padding: 7px 9px; border-radius: 8px; border: 1px solid var(--border-color); font-size: 12px; cursor: pointer; }
.layer-item.active { border-color: var(--brand-red); background: var(--brand-red-soft); font-weight: 600; }
.mini-op { border: 1px solid var(--border-color); background: var(--bg-card); border-radius: 4px; padding: 1px 5px; font-size: 11px; cursor: pointer; }
.mini-op.danger { color: var(--brand-red); }
.preview-col { display: flex; flex-direction: column; align-items: center; }
.wx-phone { width: 375px; height: 730px; border-radius: 34px; border: 8px solid #1e293b; background: #fff; box-shadow: 0 20px 50px rgba(15, 23, 42, 0.18); display: flex; flex-direction: column; overflow: hidden; }
.wx-statusbar { height: 48px; background: #fff; border-bottom: 1px solid #f1f5f9; padding: 0 14px; display: flex; align-items: center; justify-content: space-between; flex-shrink: 0; }
.wx-title { font-weight: 700; font-size: 14px; color: #0f172a; }
.wx-capsule { display: inline-flex; align-items: center; gap: 6px; border: 1px solid #e2e8f0; border-radius: 999px; padding: 3px 10px; font-size: 11px; color: #0f172a; background: #f8fafc; }
.wx-cap-div { width: 1px; height: 11px; background: #cbd5e1; }
.wx-viewport { flex: 1; overflow-y: auto; padding: 8px 10px 20px; display: flex; flex-direction: column; gap: 8px; position: relative; }
.wx-viewport.no-pad { padding: 0; overflow: hidden; }
.wx-dual-entry { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.wx-dual-card { background: #fff; border-radius: 10px; padding: 10px; border: 1px solid #e2e8f0; cursor: pointer; text-align: center; box-shadow: 0 2px 6px rgba(15, 23, 42, 0.04); }
.wx-block { border-radius: 10px; border: 2px solid transparent; cursor: pointer; transition: border-color 0.15s; }
.wx-block:hover { border-color: rgba(225, 29, 72, 0.35); }
.wx-block.selected { border-color: #e11d48; }
.wx-search { background: #fff; border-radius: 999px; padding: 8px 14px; font-size: 12px; color: #64748b; box-shadow: 0 1px 4px rgba(0, 0, 0, 0.04); }
.wx-banner { border-radius: 12px; padding: 20px 14px 14px; color: #fff; }
.wx-banner-tag { display: inline-block; font-size: 10px; background: rgba(255, 255, 255, 0.25); padding: 2px 8px; border-radius: 999px; margin-bottom: 6px; }
.wx-banner-title { font-size: 17px; font-weight: 800; }
.wx-banner-sub { font-size: 11px; opacity: 0.9; margin-top: 4px; }
.wx-banner-dots { font-size: 10px; opacity: 0.85; margin-top: 6px; }
.wx-notice { border-radius: 8px; padding: 8px 10px; font-size: 12px; }
.wx-card { background: #fff; border-radius: 10px; padding: 10px 12px; box-shadow: 0 1px 6px rgba(15, 23, 42, 0.04); color: #0f172a; }
.wx-qgrid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; text-align: center; font-size: 11px; }
.wx-qitem { display: flex; flex-direction: column; align-items: center; gap: 4px; }
.wx-qico { width: 38px; height: 38px; border-radius: 12px; display: flex; align-items: center; justify-content: center; font-size: 18px; }
.wx-muted { font-size: 11px; color: #64748b; margin-top: 2px; }
.wx-chip { font-size: 11px; background: #fff1f2; color: #e11d48; padding: 3px 8px; border-radius: 999px; font-weight: 600; white-space: nowrap; cursor: pointer; }
.wx-sec-title { font-weight: 700; font-size: 13px; margin-bottom: 8px; color: #0f172a; }
.wx-coupon { min-width: 115px; border: 1px dashed #e11d48; background: #fff1f2; border-radius: 8px; padding: 8px; display: flex; flex-direction: column; gap: 6px; }
.wx-buy { display: inline-block; color: #fff; font-size: 11px; font-weight: 600; padding: 3px 10px; border-radius: 999px; }
.wx-prod-double { display: grid; grid-template-columns: repeat(2, 1fr); }
.wx-prod-card { background: #fff; border-radius: 10px; overflow: hidden; box-shadow: 0 2px 6px rgba(15, 23, 42, 0.05); }
.wx-prod-img { width: 100%; height: 92px; object-fit: cover; display: block; }
.wx-prod-ph { display: flex; align-items: center; justify-content: center; color: #fff; font-weight: 700; font-size: 12px; padding: 6px; text-align: center; }
.wx-member-card { background: linear-gradient(135deg, #1e293b, #334155); border-radius: 10px; padding: 12px; display: flex; align-items: center; justify-content: space-between; }
.wx-member-btn { background: #fde68a; color: #0f172a; font-size: 11px; font-weight: 700; padding: 4px 10px; border-radius: 999px; }
.wx-tabbar { height: 50px; background: #fff; border-top: 1px solid #e2e8f0; display: grid; grid-template-columns: repeat(4, 1fr); flex-shrink: 0; }
.wx-tab { display: flex; align-items: center; justify-content: center; font-size: 12px; color: #64748b; cursor: pointer; }
.wx-tab.active { font-weight: 700; }

/* 麦当劳式点单页模拟器样式 */
.wx-menu-wrap { display: flex; flex-direction: column; height: 100%; background: #fff; }
.wx-menu-head { padding: 8px 10px; border-bottom: 1px solid #f1f5f9; display: flex; flex-direction: column; gap: 6px; }
.wx-menu-search { border: none; background: #f1f5f9; border-radius: 999px; padding: 6px 10px; font-size: 11px; outline: none; }
.wx-menu-split { flex: 1; display: flex; overflow: hidden; }
.wx-menu-cats { width: 84px; background: #f1f5f9; overflow-y: auto; flex-shrink: 0; }
.wx-menu-cat { padding: 12px 6px; font-size: 11px; color: #475569; text-align: center; border-left: 3px solid transparent; cursor: pointer; }
.wx-menu-cat.active { background: #fff; font-weight: 700; }
.wx-menu-items { flex: 1; overflow-y: auto; padding: 6px 8px 66px; }
.wx-menu-item { display: flex; gap: 8px; padding: 8px 0; border-bottom: 1px solid #f1f5f9; }
.wx-menu-thumb { width: 64px; height: 64px; border-radius: 8px; object-fit: cover; flex-shrink: 0; cursor: pointer; }
.wx-menu-meta { flex: 1; min-width: 0; }
.wx-menu-title { font-weight: 700; font-size: 12px; color: #0f172a; cursor: pointer; }
.sim-step { width: 20px; height: 20px; border-radius: 50%; border: none; font-weight: 700; cursor: pointer; display: inline-flex; align-items: center; justify-content: center; font-size: 13px; }
.sim-step.sub { background: #fff; border: 1px solid #cbd5e1; color: #334155; }
.sim-step.add { color: #fff; }
.wx-cart-bar { position: absolute; left: 10px; right: 10px; bottom: 10px; height: 48px; background: #1e293b; border-radius: 999px; display: flex; align-items: center; justify-content: space-between; padding: 0 6px 0 12px; box-shadow: 0 6px 18px rgba(15, 23, 42, 0.25); }
.wx-cart-badge { width: 28px; height: 28px; border-radius: 50%; color: #fff; font-weight: 800; font-size: 12px; display: inline-flex; align-items: center; justify-content: center; }
.wx-cart-go { color: #fff; font-size: 12px; font-weight: 700; padding: 8px 16px; border-radius: 999px; cursor: pointer; }

/* 我的个人中心预览 */
.wx-mine-hero { border-radius: 14px; padding: 14px; color: #fff; }
.wx-mine-avatar { width: 42px; height: 42px; border-radius: 50%; background: rgba(255,255,255,0.22); display: flex; align-items: center; justify-content: center; font-size: 20px; }
.wx-asset-3 { display: grid; grid-template-columns: repeat(3, 1fr); text-align: center; padding: 12px 6px; }
.mode-card { display: flex; align-items: flex-start; gap: 8px; padding: 10px 12px; border-radius: 10px; border: 1px solid var(--border-color); background: var(--bg-subtle); cursor: pointer; }
.mode-card.active { border-color: var(--brand-red); background: var(--brand-red-soft); }
</style>
