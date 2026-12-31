<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>店铺设计 · 视频号团购小程序可视化搭建</h2>
        <div class="page-subtitle">所见即所得搭建商家小程序前端，保存发布后实时同步到小程序与顾客页；支持一键下载专属原生微信小程序代码包上传微信审核</div>
      </div>
      <div class="row">
        <button class="btn btn-sm" @click="showQrModal = true">手机扫码预览</button>
        <button class="btn btn-sm" @click="openCustomerPreview">新窗口打开实机页</button>
        <button class="btn btn-sm" @click="rollbackDraft">恢复已发布版</button>
        <button class="btn btn-sm" :disabled="saving" @click="saveDraft">{{ saving ? '保存中...' : '保存草稿' }}</button>
        <button class="btn btn-primary btn-sm" :disabled="publishing" @click="publishShop">{{ publishing ? '发布中...' : '发布上线' }}</button>
        <button class="btn btn-soft btn-sm" :disabled="downloading" @click="downloadMiniappZip">
          {{ downloading ? '打包中...' : '下载专属小程序代码包 (.zip)' }}
        </button>
      </div>
    </div>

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
      <span class="field-hint mono">当前版本：v{{ state.version || 1 }} ｜ {{ state.published_at ? `已发布 ${String(state.published_at).slice(0, 19).replace('T', ' ')}` : '草稿未发布' }}</span>
    </div>

    <!-- 三栏可视化装修器 -->
    <div class="designer-grid">
      <!-- 左栏：组件库 -->
      <div class="card stack panel-col">
        <div class="card-title">积木组件库（点击添加到小程序）</div>
        <div class="palette-grid">
          <button v-for="item in PALETTE" :key="item.type" class="palette-btn" @click="addComponent(item.type)">
            <span class="palette-ico">{{ item.icon }}</span>
            <span>{{ item.label }}</span>
          </button>
        </div>

        <div class="card-title" style="margin-top: 8px">当前页面结构（{{ components.length }} 个模块）</div>
        <div class="layer-list">
          <div
            v-for="(comp, idx) in components"
            :key="comp.id"
            class="layer-item"
            :class="{ active: selectedId === comp.id }"
            @click="selectedId = comp.id"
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

      <!-- 中栏：微信小程序仿真真机预览 -->
      <div class="preview-col">
        <div class="row" style="justify-content: center; margin-bottom: 10px; gap: 6px; flex-wrap: wrap">
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'index' }" @click="previewPage = 'index'">首页预览</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'product' }" @click="previewPage = 'product'">套餐详情页</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'booking' }" @click="previewPage = 'booking'">预约页</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'member' }" @click="previewPage = 'member'">会员中心</button>
          <button class="btn btn-sm" :class="{ 'btn-soft': previewPage === 'orders' }" @click="previewPage = 'orders'">我的券码</button>
        </div>

        <div class="wx-phone">
          <!-- 微信状态栏 & 胶囊 -->
          <div class="wx-statusbar">
            <span class="mono" style="font-size: 11px; font-weight: 700">10:30</span>
            <span class="wx-title">{{ state.miniapp.nav_title || state.shop_name || '团购商城' }}</span>
            <div class="wx-capsule">
              <span>•••</span>
              <span class="wx-cap-div"></span>
              <span>◎</span>
            </div>
          </div>

          <!-- 手机主体视口 -->
          <div class="wx-viewport" :style="{ background: state.theme.bg_color || '#f6f7f9' }">
            <!-- A. 首页动态积木实时渲染 -->
            <template v-if="previewPage === 'index'">
              <div
                v-for="comp in visibleComponents"
                :key="comp.id"
                class="wx-block"
                :class="{ selected: selectedId === comp.id }"
                @click="selectedId = comp.id"
              >
                <!-- 1 搜索 -->
                <div v-if="comp.type === 'search'" class="wx-search">
                  🔍 {{ comp.props.placeholder || '搜索门店热门团购套餐' }}
                </div>

                <!-- 2 轮播图 -->
                <div
                  v-else-if="comp.type === 'banner'"
                  class="wx-banner"
                  :style="bannerBgStyle(comp.props.items?.[0])"
                >
                  <div class="wx-banner-tag">{{ comp.props.items?.[0]?.tag || '视频号团购专享' }}</div>
                  <div class="wx-banner-title">{{ comp.props.items?.[0]?.title || state.shop_name }}</div>
                  <div class="wx-banner-sub">{{ comp.props.items?.[0]?.subtitle || '到店扫码核销 · 随时退过期退' }}</div>
                  <div v-if="(comp.props.items || []).length > 1" class="wx-banner-dots">共 {{ comp.props.items.length }} 张轮播</div>
                </div>

                <!-- 3 公告栏 -->
                <div
                  v-else-if="comp.type === 'notice'"
                  class="wx-notice"
                  :style="{ background: comp.props.bg_color || '#fff7ed', color: comp.props.text_color || '#c2410c' }"
                >
                  <strong>公告</strong> {{ comp.props.text }}
                </div>

                <!-- 4 金刚区 -->
                <div v-else-if="comp.type === 'quick_nav'" class="wx-card wx-qgrid">
                  <div v-for="(it, i) in comp.props.items || []" :key="i" class="wx-qitem">
                    <div class="wx-qico" :style="{ background: it.color || '#fff1f2' }">{{ it.icon }}</div>
                    <span>{{ it.label }}</span>
                  </div>
                </div>

                <!-- 5 门店名片 -->
                <div v-else-if="comp.type === 'store_card'" class="wx-card row" style="justify-content: space-between; align-items: flex-start">
                  <div>
                    <div style="font-weight: 700; font-size: 14px">{{ primaryStore?.name || state.shop_name }}</div>
                    <div class="wx-muted">营业：{{ primaryStore?.business_hours || '09:00-22:00' }}</div>
                    <div class="wx-muted">📍 {{ primaryStore?.address || '门店地址自动同步团购门店' }}</div>
                  </div>
                  <div class="stack" style="gap: 4px">
                    <span class="wx-chip">📞 拨号</span>
                    <span class="wx-chip">🧭 导航</span>
                  </div>
                </div>

                <!-- 6 领券条 -->
                <div v-else-if="comp.type === 'coupon_bar'" class="wx-card">
                  <div class="wx-sec-title">{{ comp.props.title || '进店先领券' }}</div>
                  <div class="row" style="overflow-x: auto; gap: 8px">
                    <div
                      v-for="c in previewCoupons"
                      :key="c.id"
                      class="wx-coupon"
                      :style="{ borderColor: state.theme.primary_color }"
                    >
                      <div style="font-weight: 700; font-size: 12px">{{ c.title }}</div>
                      <span class="wx-buy" :style="{ background: state.theme.primary_color }">立即领券</span>
                    </div>
                  </div>
                </div>

                <!-- 7 团购商品列表 -->
                <div v-else-if="comp.type === 'product_list'">
                  <div class="row" style="justify-content: space-between; margin-bottom: 6px">
                    <strong style="font-size: 14px">{{ comp.props.title || '热门团购套餐' }}</strong>
                    <span class="wx-muted">共 {{ shopProducts.length }} 款</span>
                  </div>
                  <div :class="comp.props.layout === 'double' ? 'wx-prod-double' : 'stack'" style="gap: 8px">
                    <div
                      v-for="p in shopProducts"
                      :key="p.id"
                      class="wx-prod-card"
                      @click.stop="previewProduct = p; previewPage = 'product'"
                    >
                      <img v-if="p.cover_image_url" :src="p.cover_image_url" class="wx-prod-img" />
                      <div v-else class="wx-prod-img wx-prod-ph" :style="{ background: `linear-gradient(135deg, ${state.theme.primary_color}, #fb7185)` }">
                        {{ p.title }}
                      </div>
                      <div style="padding: 8px">
                        <div style="font-weight: 700; font-size: 12px">{{ p.title }}</div>
                        <div class="wx-muted" style="font-size: 11px">{{ p.content_desc || p.usage_rules }}</div>
                        <div class="row" style="justify-content: space-between; margin-top: 6px">
                          <span class="mono" :style="{ color: state.theme.primary_color, fontWeight: 700 }">¥{{ ((p.price_fen || 0) / 100).toFixed(2) }}</span>
                          <span class="wx-buy" :style="{ background: state.theme.primary_color }">抢购</span>
                        </div>
                      </div>
                    </div>
                  </div>
                </div>

                <!-- 8 限时秒杀 -->
                <div v-else-if="comp.type === 'flash_sale'" class="wx-card" :style="{ borderLeft: `4px solid ${state.theme.primary_color}` }">
                  <div class="row" style="justify-content: space-between">
                    <div>
                      <div style="font-weight: 700; font-size: 13px">🔥 {{ comp.props.title }}</div>
                      <div class="wx-muted">{{ comp.props.subtitle }}</div>
                    </div>
                    <span class="wx-chip">热抢中</span>
                  </div>
                </div>

                <!-- 9 到店预约 -->
                <div v-else-if="comp.type === 'booking_entry'" class="wx-card row" style="justify-content: space-between" @click.stop="previewPage = 'booking'">
                  <div>
                    <div style="font-weight: 700; font-size: 13px">📅 {{ comp.props.title }}</div>
                    <div class="wx-muted">{{ comp.props.subtitle }}</div>
                  </div>
                  <span class="wx-chip">去预约 →</span>
                </div>

                <!-- 10 会员横幅 -->
                <div v-else-if="comp.type === 'member_banner'" class="wx-member-card" @click.stop="previewPage = 'member'">
                  <div>
                    <div style="font-weight: 700; color: #fde68a; font-size: 13px">👑 {{ comp.props.title }}</div>
                    <div style="font-size: 11px; color: #cbd5e1">{{ comp.props.subtitle }}</div>
                  </div>
                  <span class="wx-member-btn">进入</span>
                </div>

                <!-- 11 好评晒单 -->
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

                <!-- 12 富文本 -->
                <div v-else-if="comp.type === 'rich_text'" class="wx-card">
                  <div class="wx-sec-title">{{ comp.props.title }}</div>
                  <div class="wx-muted" style="line-height: 1.6">{{ comp.props.content }}</div>
                </div>
              </div>
            </template>

            <!-- B. 套餐详情页（展示 AI 电商详情页绑定图） -->
            <div v-else-if="previewPage === 'product'" class="stack" style="padding: 10px">
              <div class="wx-card">
                <div style="font-weight: 700; font-size: 15px">{{ activePreviewProduct?.title || '双人精选套餐' }}</div>
                <div class="mono" :style="{ color: state.theme.primary_color, fontSize: '20px', fontWeight: 800, margin: '6px 0' }">
                  ¥{{ ((activePreviewProduct?.price_fen || 6800) / 100).toFixed(2) }}
                </div>
                <div class="wx-muted">{{ activePreviewProduct?.content_desc || '套餐内容以门店上架为准' }}</div>
              </div>
              <div class="wx-card">
                <div class="wx-sec-title">商品详情长图（自动同步 AI 电商详情页）</div>
                <template v-if="(activePreviewProduct?.detail_images || []).length">
                  <img v-for="(u, i) in activePreviewProduct.detail_images" :key="i" :src="u" style="width: 100%; border-radius: 8px; margin-bottom: 6px" />
                </template>
                <div v-else class="wx-muted">暂未绑定详情图：前往「AI 电商详情页」出图后点“设为团购商品详情”即可实时显示在这里！</div>
              </div>
            </div>

            <!-- C. 预约 / 会员 / 券码仿真预览 -->
            <div v-else-if="previewPage === 'booking'" class="stack" style="padding: 10px">
              <div class="wx-card stack">
                <div class="wx-sec-title">📅 在线预约到店服务</div>
                <div class="wx-muted">自动读取团购后台配置的可约日期与时段余量，提交即得电子预约码。</div>
                <div class="wx-buy" :style="{ background: state.theme.primary_color, textAlign: 'center', padding: '8px' }">确认提交预约</div>
              </div>
            </div>
            <div v-else-if="previewPage === 'member'" class="stack" style="padding: 10px">
              <div class="wx-member-card" style="padding: 16px">
                <div>
                  <div style="font-weight: 700; color: #fde68a">👑 尊享会员与积分商城</div>
                  <div style="font-size: 11px; color: #cbd5e1; margin-top: 4px">成长值等级 · 储值赠金 · 老客积分兑换</div>
                </div>
              </div>
            </div>
            <div v-else class="stack" style="padding: 10px">
              <div class="wx-card">
                <div class="wx-sec-title">🎟️ 我的电子核销券码</div>
                <div class="mono" :style="{ color: state.theme.primary_color, fontWeight: 700, fontSize: '16px' }">V-COFFEE-001</div>
                <div class="wx-muted" style="margin-top: 6px">到店出示给前台核销，未使用支持一键申请退款</div>
              </div>
            </div>
          </div>

          <!-- 微信底部 TabBar -->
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

      <!-- 右栏：属性配置 / 全局设置 / 微信小程序打包下载 -->
      <div class="card stack panel-col">
        <div class="tabs-bar" style="margin-bottom: 6px">
          <button class="tab-btn" :class="{ active: rightTab === 'props' }" @click="rightTab = 'props'">模块属性</button>
          <button class="tab-btn" :class="{ active: rightTab === 'global' }" @click="rightTab = 'global'">全局风格</button>
          <button class="tab-btn" :class="{ active: rightTab === 'miniapp' }" @click="rightTab = 'miniapp'">小程序包上传</button>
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
                <span class="field-hint">支持多张轮播图（可选素材中心实拍图）</span>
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
              <div class="alert alert-info">商品价格、库存、封面与详情长图自动实时读取「视频号团购 → 套餐商品」与「AI 电商详情页」绑定数据。</div>
            </template>

            <template v-else-if="selectedComp.type === 'quick_nav'">
              <div v-for="(it, i) in selectedComp.props.items" :key="i" class="row" style="gap: 6px">
                <input v-model="it.icon" class="input" style="width: 52px; text-align: center" />
                <input v-model="it.label" class="input" style="flex: 1" />
                <select v-model="it.target" class="select" style="width: 96px">
                  <option value="products">团购</option>
                  <option value="booking">预约</option>
                  <option value="member">会员</option>
                  <option value="orders">券码</option>
                </select>
              </div>
            </template>

            <template v-else-if="selectedComp.type === 'rich_text'">
              <div class="form-field"><label>标题</label><input v-model="selectedComp.props.title" class="input" /></div>
              <div class="form-field"><label>门店介绍正文</label><textarea v-model="selectedComp.props.content" class="textarea" rows="4"></textarea></div>
            </template>

            <template v-else>
              <div class="form-field" v-if="'title' in selectedComp.props">
                <label>模块标题</label>
                <input v-model="selectedComp.props.title" class="input" />
              </div>
              <div class="form-field" v-if="'subtitle' in selectedComp.props">
                <label>副标题说明</label>
                <input v-model="selectedComp.props.subtitle" class="input" />
              </div>
            </template>
          </div>
          <div v-else class="empty-state">点击中间手机里的任意模块即可实时编辑属性</div>
        </template>

        <template v-else-if="rightTab === 'global'">
          <div class="form-field"><label>店铺名称</label><input v-model="state.shop_name" class="input" /></div>
          <div class="form-field"><label>小程序顶部标题</label><input v-model="state.miniapp.nav_title" class="input" /></div>
          <div class="form-field"><label>品牌主题色（同步写入小程序 TabBar 选中色）</label><input v-model="state.theme.primary_color" type="color" class="input" style="height: 38px" /></div>
          <div class="form-field"><label>页面背景底色</label><input v-model="state.theme.bg_color" type="color" class="input" style="height: 38px" /></div>
          <div class="card-title" style="margin-top: 6px">底部 TabBar 导航（保留 2~4 项，同步写入 app.json）</div>
          <div class="stack" style="gap: 8px">
            <div v-for="(tb, idx) in tabItems" :key="tb.pagePath" class="row" style="gap: 6px">
              <span class="badge badge-gray mono" style="width: 72px; text-align: center">{{ tabPathKey(tb.pagePath) }}</span>
              <input v-model="tb.text" class="input" style="flex: 1" />
              <button v-if="tabItems.length > 2 && tb.pagePath !== 'pages/index/index'" class="btn btn-sm btn-soft" @click="tabItems.splice(idx, 1)">移除</button>
            </div>
            <div class="row" v-if="availableTabAdditions.length">
              <button v-for="opt in availableTabAdditions" :key="opt.pagePath" class="btn btn-sm" @click="tabItems.push({ ...opt })">+ 恢复「{{ opt.text }}」</button>
            </div>
          </div>
        </template>

        <template v-else>
          <div class="alert alert-info">
            每个商家可填写自己的微信小程序 AppID 并一键下载专属代码包（.zip），用<strong>微信开发者工具</strong>打开后直接点击「上传」即可提交审核！后续在左边改装修只需点「发布上线」，<strong>无需重新传代码</strong>。
          </div>
          <div class="form-field">
            <label>商家自己的微信小程序 AppID</label>
            <input v-model="state.miniapp.app_id" class="input mono" placeholder="如：wx1234567890abcdef" />
          </div>
          <div class="form-field">
            <label>小程序请求的后端接口域名（生产需 HTTPS）</label>
            <input v-model="state.miniapp.api_base_url" class="input mono" placeholder="https://api.your-domain.com" />
          </div>
          <button class="btn btn-primary" :disabled="downloading" @click="downloadMiniappZip">
            {{ downloading ? '正在生成商家专属包...' : '保存配置并下载微信小程序代码包 (.zip)' }}
          </button>
          <div class="field-hint" style="line-height: 1.7">
            <strong>上传 4 步走：</strong><br />
            1. 解压下载的 zip 文件夹；<br />
            2. 打开微信开发者工具 → 导入该目录；<br />
            3. 在微信公众平台配置您的 HTTPS 合法域名；<br />
            4. 真机预览无误后点击「上传」提审并关联视频号！
          </div>
        </template>
      </div>
    </div>

    <!-- 手机扫码预览弹窗 -->
    <div v-if="showQrModal" class="modal-mask" @click.self="showQrModal = false">
      <div class="modal-box" style="max-width: 440px; text-align: center">
        <div class="modal-header">
          <h3>店铺实机扫码预览</h3>
          <button class="btn btn-sm" @click="showQrModal = false">关闭</button>
        </div>
        <div class="stack" style="align-items: center; gap: 12px; padding: 10px 0">
          <div class="field-hint">请先点击「发布上线」，然后用手机浏览器或微信扫下方二维码（或直接复制链接）查看当前已发布店铺：</div>
          <img
            :src="`https://api.qrserver.com/v1/create-qr-code/?size=200x200&data=${encodeURIComponent(customerShopUrl)}`"
            alt="店铺预览二维码"
            style="width: 200px; height: 200px; border: 1px solid var(--border-color); border-radius: 10px; padding: 6px; background: #fff"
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
    case 'quick_nav': return { items: [{ icon: '🔥', label: '爆款团购', target: 'products', color: '#fff1f2' }, { icon: '📅', label: '到店预约', target: 'booking', color: '#eff6ff' }, { icon: '👑', label: '会员储值', target: 'member', color: '#fefce8' }, { icon: '🎟️', label: '我的券码', target: 'orders', color: '#f0fdf4' }] }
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
  theme: { primary_color: '#e11d48', bg_color: '#f6f7f9', preset: 'food_red' },
  miniapp: { app_id: '', api_base_url: window.location.origin.replace(':5173', ':8000'), nav_title: '团购商城' },
})

const components = ref<any[]>([])
const presets = ref<any[]>([])
const selectedId = ref('')
const previewPage = ref<'index' | 'product' | 'booking' | 'member' | 'orders'>('index')
const rightTab = ref<'props' | 'global' | 'miniapp'>('props')
const shopProducts = ref<any[]>([])
const previewProduct = ref<any>(null)
const stores = ref<any[]>([])
const coupons = ref<any[]>([])
const imageAssets = ref<any[]>([])
const showQrModal = ref(false)
const DEFAULT_TABS = [
  { pagePath: 'pages/index/index', text: '首页' },
  { pagePath: 'pages/booking/booking', text: '预约' },
  { pagePath: 'pages/member/member', text: '会员' },
  { pagePath: 'pages/orders/orders', text: '我的券' },
]
const tabItems = ref<{ pagePath: string; text: string }[]>(DEFAULT_TABS.map((x) => ({ ...x })))
const availableTabAdditions = computed(() =>
  DEFAULT_TABS.filter((d) => !tabItems.value.some((cur) => cur.pagePath === d.pagePath)),
)
function tabPathKey(pagePath: string): 'index' | 'booking' | 'member' | 'orders' {
  if (pagePath.includes('booking')) return 'booking'
  if (pagePath.includes('member')) return 'member'
  if (pagePath.includes('orders')) return 'orders'
  return 'index'
}
const saving = ref(false)
const publishing = ref(false)
const downloading = ref(false)

const customerShopUrl = computed(() => `${window.location.origin}/#/c/group-buy/${state.merchant_id || session.user?.merchant_id || 1}`)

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
  return {
    ...state.miniapp,
    tab_bar: tabItems.value.map((it) => ({
      pagePath: it.pagePath,
      text: (it.text || '').trim() || '栏目',
    })),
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
    Object.assign(state, res)
    components.value = res?.draft_schema?.components || []
    pushToast('已将草稿恢复为最近一次已发布版本', 'success')
  } catch (e: any) {
    pushToast(e.message || '恢复失败（可能尚未发布过版本）', 'error')
  }
}

const visibleComponents = computed(() => components.value.filter((c) => c.visible !== false))
const selectedComp = computed(() => components.value.find((c) => c.id === selectedId.value) || null)
const primaryStore = computed(() => stores.value[0] || null)
const activePreviewProduct = computed(() => previewProduct.value || shopProducts.value[0] || null)
const previewCoupons = computed(() => coupons.value.length ? coupons.value : [{ id: 1, title: '新客满 100 减 15' }, { id: 2, title: '周末双人立减券' }])
const previewReviews = [
  { user: '陈女士 · 已核销', content: '在视频号刷到团购直接小程序下单，到店扫码核销超快，环境和服务都很棒！' },
  { user: '张先生 · 回头客', content: '套餐性价比很高，提前在小程序约好了周末时段不用排队。' },
]

function addComponent(type: string) {
  const id = `${type}_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`
  components.value.push({ id, type, visible: true, props: defaultPropsFor(type) })
  selectedId.value = id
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

async function saveDraft() {
  saving.value = true
  try {
    const res = await api.put('/api/v1/merchant/shop-design/draft', {
      shop_name: state.shop_name,
      theme: state.theme,
      miniapp: buildMiniappPayload(),
      draft_schema: { components: components.value },
    })
    Object.assign(state, res)
    pushToast('装修草稿已保存', 'success')
  } catch (e: any) {
    pushToast(e.message || '保存草稿失败', 'error')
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
    Object.assign(state, res)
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
    await saveDraft()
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
    pushToast('专属微信小程序代码包（.zip）已下载，解压用微信开发者工具即可上传！', 'success')
  } catch (e: any) {
    pushToast(e.message || '打包下载失败', 'error')
  } finally {
    downloading.value = false
  }
}

async function loadAll() {
  try {
    const [cfg, ps, st, pr, cp, asRes] = await Promise.all([
      api.get('/api/v1/merchant/shop-design/config'),
      api.get('/api/v1/merchant/shop-design/presets'),
      api.get('/api/v1/merchant/group-buy/stores').catch(() => []),
      api.get('/api/v1/merchant/group-buy/products').catch(() => []),
      api.get('/api/v1/merchant/group-buy/campaigns').catch(() => []),
      api.get('/api/v1/merchant/assets', { page_size: 100 }).catch(() => []),
    ])
    Object.assign(state, cfg || {})
    if (Array.isArray(cfg?.miniapp?.tab_bar) && cfg.miniapp.tab_bar.length >= 2) {
      tabItems.value = cfg.miniapp.tab_bar
        .filter((it: any) => it?.pagePath && it?.text)
        .map((it: any) => ({ pagePath: String(it.pagePath), text: String(it.text) }))
    }
    components.value = cfg?.draft_schema?.components || cfg?.published_schema?.components || []
    selectedId.value = components.value[0]?.id || ''
    presets.value = Array.isArray(ps) ? ps : ps?.items || []
    stores.value = Array.isArray(st) ? st : st?.items || []
    shopProducts.value = Array.isArray(pr) ? pr : pr?.items || []
    const allCamps = Array.isArray(cp) ? cp : cp?.items || []
    coupons.value = allCamps.filter((c: any) => c.campaign_type === 'coupon')
    const allAssets = Array.isArray(asRes) ? asRes : asRes?.items || []
    imageAssets.value = allAssets.filter((a: any) => (a.asset_type || a.file_type) === 'image')
  } catch (e: any) {
    pushToast(e.message || '加载店铺装修失败', 'error')
  }
}

onMounted(loadAll)
</script>

<style scoped>
.swatch { display: inline-block; width: 10px; height: 10px; border-radius: 50%; margin-right: 4px; }
.designer-grid { display: grid; grid-template-columns: 280px 390px 1fr; gap: 16px; align-items: start; }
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
.wx-viewport { flex: 1; overflow-y: auto; padding: 8px 10px 20px; display: flex; flex-direction: column; gap: 8px; }
.wx-block { border-radius: 10px; border: 2px solid transparent; cursor: pointer; transition: border-color 0.15s; }
.wx-block:hover { border-color: rgba(225, 29, 72, 0.35); }
.wx-block.selected { border-color: #e11d48; }
.wx-search { background: #fff; border-radius: 999px; padding: 8px 14px; font-size: 12px; color: #64748b; box-shadow: 0 1px 4px rgba(0, 0, 0, 0.04); }
.wx-banner { border-radius: 12px; padding: 24px 16px 16px; color: #fff; }
.wx-banner-tag { display: inline-block; font-size: 10px; background: rgba(255, 255, 255, 0.25); padding: 2px 8px; border-radius: 999px; margin-bottom: 6px; }
.wx-banner-title { font-size: 18px; font-weight: 800; }
.wx-banner-sub { font-size: 12px; opacity: 0.9; margin-top: 4px; }
.wx-notice { border-radius: 8px; padding: 8px 10px; font-size: 12px; }
.wx-card { background: #fff; border-radius: 10px; padding: 10px 12px; box-shadow: 0 1px 6px rgba(15, 23, 42, 0.04); color: #0f172a; }
.wx-qgrid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; text-align: center; font-size: 11px; }
.wx-qitem { display: flex; flex-direction: column; align-items: center; gap: 4px; }
.wx-qico { width: 38px; height: 38px; border-radius: 12px; display: flex; align-items: center; justify-content: center; font-size: 18px; }
.wx-muted { font-size: 11px; color: #64748b; margin-top: 2px; }
.wx-chip { font-size: 11px; background: #fff1f2; color: #e11d48; padding: 3px 8px; border-radius: 999px; font-weight: 600; white-space: nowrap; }
.wx-sec-title { font-weight: 700; font-size: 13px; margin-bottom: 8px; color: #0f172a; }
.wx-coupon { min-width: 115px; border: 1px dashed #e11d48; background: #fff1f2; border-radius: 8px; padding: 8px; display: flex; flex-direction: column; gap: 6px; }
.wx-buy { display: inline-block; color: #fff; font-size: 11px; font-weight: 600; padding: 3px 10px; border-radius: 999px; }
.wx-prod-double { display: grid; grid-template-columns: repeat(2, 1fr); }
.wx-prod-card { background: #fff; border-radius: 10px; overflow: hidden; box-shadow: 0 2px 6px rgba(15, 23, 42, 0.05); }
.wx-prod-img { width: 100%; height: 96px; object-fit: cover; display: block; }
.wx-prod-ph { display: flex; align-items: center; justify-content: center; color: #fff; font-weight: 700; font-size: 12px; padding: 8px; text-align: center; }
.wx-member-card { background: linear-gradient(135deg, #1e293b, #334155); border-radius: 10px; padding: 12px; display: flex; align-items: center; justify-content: space-between; }
.wx-member-btn { background: #fde68a; color: #0f172a; font-size: 11px; font-weight: 700; padding: 4px 10px; border-radius: 999px; }
.wx-tabbar { height: 50px; background: #fff; border-top: 1px solid #e2e8f0; display: grid; grid-template-columns: repeat(4, 1fr); flex-shrink: 0; }
.wx-tab { display: flex; align-items: center; justify-content: center; font-size: 11px; color: #64748b; cursor: pointer; }
.wx-tab.active { color: #e11d48; font-weight: 700; }
</style>
