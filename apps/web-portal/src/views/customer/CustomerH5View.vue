<template>
  <div class="h5-wrap">
    <div class="phone-frame">
      <div class="phone-header">
        <strong>{{ headerTitle }}</strong>
        <span class="badge badge-red">顾客端 H5 演示</span>
      </div>

      <div v-if="pageError" class="phone-body">
        <div class="alert alert-red">{{ pageError }}</div>
      </div>

      <!-- 1. 视频号团购顾客端（麦当劳 / 肯德基级 4 Tab 点单团购小程序，按商家「店铺设计」实时渲染） -->
      <div v-else-if="mode === 'group-buy'" class="gb-app" :style="{ background: shopTheme.bg_color || '#f6f7f9' }">
        <div class="gb-content" v-if="gbData">
          <!-- Tab 1: 首页 -->
          <div v-if="gbTab === 'index'" class="stack" style="gap: 10px; padding: 12px">
            <div class="card row" style="justify-content: space-between; padding: 10px 12px; gap: 8px">
              <div style="flex: 1; min-width: 0">
                <div class="row" style="gap: 6px; align-items: center">
                  <strong style="font-size: 14px">📍 {{ activeStore?.name || shopDesignName || gbData.merchant_name }}</strong>
                  <select v-if="allStores.length > 1" v-model.number="selectedStoreId" class="select" style="width: auto; padding: 2px 6px; font-size: 11px" @change="onStoreSwitch">
                    <option v-for="st in allStores" :key="st.id" :value="st.id">{{ st.name }}</option>
                  </select>
                </div>
                <div class="field-hint">{{ activeStore?.address || '到店出示电子核销券码即可使用' }}</div><button class="btn btn-sm" @click="showStoreContact('navigation')">一键路线</button>
              </div>
              <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" @click="gbTab = 'menu'">去选购</button>
            </div>

            <input v-model="menuKeyword" class="input" aria-label="搜索团购套餐" placeholder="搜索套餐名称 / 卖点" @input="gbTab = 'menu'" />
            <div v-if="shopDesignBanner" class="card gb-banner" role="button" tabindex="0" @click="gbTab = 'menu'" @keydown.enter="gbTab = 'menu'" :style="{ background: shopDesignBanner.bg || shopTheme.primary_color }">
              <img v-if="bannerImage" :key="bannerImage" :src="bannerImage" alt="" @error="failedBanner = bannerImage" />
              <div class="gb-banner-copy">
                <span class="badge" style="background: rgba(255,255,255,0.22); color: #fff">{{ shopDesignBanner.tag || '视频号团购专享' }}</span>
                <div style="font-size: 18px; font-weight: 800; margin-top: 6px">{{ shopDesignBanner.title || shopDesignName || gbData.merchant_name }}</div>
                <div v-if="shopDesignBanner.subtitle" style="font-size: 12px; opacity: 0.92; margin-top: 4px">{{ shopDesignBanner.subtitle }}</div>
              </div>
            </div>

            <div class="gb-dual-grid">
              <div class="card gb-dual-btn" @click="gbTab = 'menu'">
                <div style="font-size: 22px">🛍️</div>
                <strong>团购选购</strong>
                <div class="field-hint">分类挑选 · 加购结算</div>
              </div>
              <div class="card gb-dual-btn" @click="gbTab = 'mine'">
                <div style="font-size: 22px">👑</div>
                <strong>我的会员中心</strong>
                <div class="field-hint">余额储值 · 积分兑礼</div>
              </div>
            </div>

            <div v-if="shopNoticeText" class="alert alert-info" style="margin: 0">📢 {{ shopNoticeText }}</div>

            <div v-if="availableCoupons.length" class="card stack">
              <div class="card-title">进店先领券</div>
              <div v-for="coupon in availableCoupons" :key="coupon.id" class="row" style="justify-content: space-between">
                <div><strong>{{ coupon.title }}</strong><div class="field-hint">领取后可在「我的优惠券」查看券码和使用条件</div></div>
                <button class="btn btn-primary" :disabled="claimingGroupCoupon !== null || myCoupons.some(c => c.campaign_id === coupon.id)" @click="claimGroupCoupon(coupon)">{{ myCoupons.some(c => c.campaign_id === coupon.id) ? '已领取' : '立即领券' }}</button>
              </div>
            </div>

            <div class="card stack" style="gap: 8px">
              <div class="row" style="justify-content: space-between">
                <strong>🔥 本店热销团购</strong>
                <button class="btn btn-sm" @click="gbTab = 'menu'">全部商品 ›</button>
              </div>
              <div v-for="p in storeProducts.slice(0, 4)" :key="p.id" class="stat-card" style="cursor: pointer" @click="openDetailModal(p)">
                <img v-if="p.cover_image_url" :src="p.cover_image_url" style="width: 100%; height: 130px; object-fit: cover; border-radius: 8px; margin-bottom: 6px" />
                <div class="row" style="justify-content: space-between">
                  <strong>{{ p.title }}</strong>
                  <span class="mono" :style="{ color: shopTheme.primary_color, fontWeight: 800 }">¥{{ (p.price_fen / 100).toFixed(2) }}</span>
                </div>
                <div class="field-hint">{{ p.content_desc || p.usage_rules }}</div>
              </div>
            </div>

            <div class="card" v-if="(gbData.booking_forms || []).length">
              <div class="card-title">📅 服务预约</div>
              <div class="stack">
                <select v-model.number="bookingSubmit.form_id" class="select" @change="syncBookingDefaults">
                  <option v-for="f in gbData.booking_forms" :key="f.id" :value="f.id">{{ f.service_name }}</option>
                </select>
                <input v-model="bookingSubmit.customer_name" class="input" placeholder="您的称呼" />
                <input v-model="bookingSubmit.customer_phone" class="input mono" placeholder="联系手机号" />
                <div class="row">
                  <select v-model="bookingSubmit.booking_date" class="select" aria-label="预约日期" @change="syncBookingSlot"><option v-for="day in activeBookingForm?.available_dates || []" :key="day">{{ day }}</option></select>
                  <select v-model="bookingSubmit.time_slot" class="select" aria-label="预约时段"><option v-for="slot in bookingSlots" :key="slot.slot" :value="slot.slot">{{ slot.slot }}（余 {{ slot.remaining ?? slot.capacity }}）</option></select>
                </div>
                <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" :disabled="submittingBooking" @click="submitBooking">
                  {{ submittingBooking ? '提交中...' : '确认提交预约' }}
                </button>
                <div v-if="createdBooking" class="alert alert-info mono">
                  预约成功！预约核销码：{{ createdBooking.booking_code }}（{{ createdBooking.booking_date }} {{ createdBooking.time_slot }}）
                </div>
              </div>
            </div>
          </div>

          <!-- Tab 2: 麦当劳式左右双栏选购点单 + 黑色胶囊购物车 -->
          <div v-else-if="gbTab === 'menu'" class="gb-menu-shell">
            <div class="gb-menu-top">
              <div class="row" style="justify-content: space-between; margin-bottom: 6px; gap: 6px">
                <div class="row" style="gap: 6px; align-items: center">
                  <strong style="font-size: 13px">📍 {{ activeStore?.name || shopDesignName || gbData.merchant_name }}</strong>
                  <select v-if="allStores.length > 1" v-model.number="selectedStoreId" class="select" style="width: auto; padding: 2px 6px; font-size: 11px" @change="onStoreSwitch">
                    <option v-for="st in allStores" :key="st.id" :value="st.id">{{ st.name }}</option>
                  </select>
                </div>
                <span class="field-hint">本店 {{ storeProducts.length }} 款</span>
              </div>
              <input v-model="menuKeyword" class="input" style="border-radius: 999px; padding: 6px 12px" placeholder="🔍 搜索套餐名称 / 卖点" />
            </div>
            <div class="gb-menu-split">
              <div class="gb-menu-cats">
                <div
                  v-for="cat in gbCategories"
                  :key="cat.id"
                  class="gb-menu-cat"
                  :class="{ active: activeCatId === cat.id }"
                  :style="activeCatId === cat.id ? { color: shopTheme.primary_color, borderLeftColor: shopTheme.primary_color } : {}"
                  @click="activeCatId = cat.id"
                >
                  {{ cat.name }}
                </div>
              </div>
              <div class="gb-menu-list">
                <div v-for="p in filteredMenuProducts" :key="p.id" class="gb-menu-card">
                  <img v-if="p.cover_image_url" :src="p.cover_image_url" class="gb-menu-img" @click="openDetailModal(p)" />
                  <div v-else class="gb-menu-img gb-menu-ph" :style="{ background: shopTheme.primary_color }" @click="openDetailModal(p)">套餐</div>
                  <div style="flex: 1; min-width: 0">
                    <strong style="font-size: 13px; cursor: pointer" @click="openDetailModal(p)">{{ p.title }}</strong>
                    <div class="field-hint" style="margin-top: 2px">{{ p.content_desc || '到店出示券码核销' }}</div>
                    <div class="field-hint">库存 {{ p.stock }} · 点击看详情图</div>
                    <div class="row" style="justify-content: space-between; margin-top: 6px">
                      <div>
                        <span class="mono" :style="{ color: shopTheme.primary_color, fontWeight: 800, fontSize: '15px' }">¥{{ (p.price_fen / 100).toFixed(2) }}</span>
                        <span v-if="p.original_price_fen" class="field-hint mono" style="text-decoration: line-through; margin-left: 4px">¥{{ (p.original_price_fen / 100).toFixed(2) }}</span>
                      </div>
                      <div class="row" style="gap: 6px">
                        <button v-if="(cart[p.id] || 0) > 0" class="gb-step sub" @click="subFromCart(p.id)">-</button>
                        <span v-if="(cart[p.id] || 0) > 0" class="mono" style="font-size: 12px; font-weight: 700">{{ cart[p.id] }}</span>
                        <button class="gb-step add" :style="{ background: shopTheme.primary_color }" @click="addToCart(p)">+</button>
                      </div>
                    </div>
                  </div>
                </div>
                <div v-if="!filteredMenuProducts.length" class="empty-state">该分类暂无在售商品</div>
              </div>
            </div>

            <!-- 底部黑色胶囊购物车 -->
            <div v-if="cartCount > 0" class="gb-capsule">
              <div class="row" style="gap: 10px">
                <span class="gb-cap-badge" :style="{ background: shopTheme.primary_color }">{{ cartCount }}</span>
                <div>
                  <div class="mono" style="color: #fff; font-weight: 800; font-size: 16px">¥{{ (cartTotalFen / 100).toFixed(2) }}</div>
                  <div style="color: #94a3b8; font-size: 11px">已选 {{ cartItems.length }} 款套餐</div>
                </div>
              </div>
              <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color, borderRadius: '999px' }" @click="showCheckoutModal = true">
                去结算
              </button>
            </div>
          </div>

          <!-- Tab 3: 订单与电子券码 -->
          <div v-else-if="gbTab === 'orders'" class="stack" style="gap: 10px; padding: 12px">
            <div class="card stack" style="gap: 8px">
              <div class="card-title">🎟️ 我的团购订单与核销券码（{{ myOrders.length }}）</div>
              <div class="row" style="gap: 6px">
                <input v-model="orderLookupNo" class="input mono" style="flex: 1" placeholder="输入订单号找回历史电子券码" />
                <button class="btn btn-sm" :disabled="lookingUpOrder" @click="lookupOrderByNo">{{ lookingUpOrder ? '查询中...' : '找回券码' }}</button>
              </div>
              <button class="btn btn-sm" :disabled="refreshingGroupOrders" @click="refreshGroupOrders">{{ refreshingGroupOrders ? '刷新中…' : '刷新核销 / 退款状态' }}</button>
              <div v-if="!myOrders.length" class="empty-state">
                暂无下单记录，去「选购」挑选心仪团购套餐吧！
                <div style="margin-top: 10px">
                  <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" @click="gbTab = 'menu'">立即去选购</button>
                </div>
              </div>
              <div v-for="ord in myOrders" :key="ord.order_no" class="stat-card stack" style="margin-bottom: 10px; border-left: 4px solid var(--success)">
                <div class="row" style="justify-content: space-between">
                  <strong>{{ ord.product_title || '团购套餐' }} × {{ ord.quantity || 1 }}</strong>
                  <span class="badge" :class="ord.refund_status === 'none' ? 'badge-green' : 'badge-gray'">
                    {{ groupOrderStatus(ord) }}
                  </span>
                </div>
                <div class="mono field-hint">订单号：{{ ord.order_no }} · 实付 ¥{{ ((ord.amount_fen || 0) / 100).toFixed(2) }}</div>
                <div v-if="ord.voucher_code" class="mono" style="font-size: 16px; color: var(--brand-red); font-weight: 800; background: #f8fafc; padding: 8px; border-radius: 8px; text-align: center">
                  团购券码：{{ ord.voucher_code }} <button class="btn btn-sm" @click="copyGroupText(ord.voucher_code, '团购券码')">一键复制券码</button>
                </div>
                <div class="row" style="justify-content: space-between">
                  <span class="field-hint">到店出示给前台核销</span>
                  <button v-if="ord.pay_status === 'paid' && ord.refund_status === 'none' && !ord.used_count && !ord.verified_count && ord.status !== 'used'" class="btn btn-sm btn-soft" :disabled="submittingRefund" @click="applyRefundFor(ord)">申请未使用退款</button>
                </div>
              </div>
            </div>
          </div>

          <!-- Tab 4: 我的（麦当劳级完整个人中心） -->
          <div v-else-if="gbTab === 'mine'" class="stack" style="gap: 10px; padding: 12px">
            <div class="card" :style="{ background: `linear-gradient(135deg, ${shopTheme.primary_color}, #1e293b)`, color: '#fff', border: 'none' }">
              <div class="row" style="justify-content: space-between; align-items: center">
                <div class="row" style="gap: 10px">
                  <div style="width: 44px; height: 44px; border-radius: 50%; background: rgba(255,255,255,0.22); display: flex; align-items: center; justify-content: center; font-size: 22px">👤</div>
                  <div>
                    <div style="font-weight: 800; font-size: 15px">{{ memberProfile ? memberProfile.nickname : '欢迎光临 ' + (shopDesignName || gbData.merchant_name) }}</div>
                    <div style="font-size: 12px; opacity: 0.9">
                      {{ memberProfile ? `${memberProfile.level_name || '普通会员'} · ${memberProfile.phone_masked}` : '绑定手机号享储值赠金与积分兑好礼' }}
                    </div>
                  </div>
                </div>
                <button v-if="memberProfile" class="btn btn-sm" style="background: #fde68a; color: #0f172a; border: none" @click="showMemberCodeModal = true">会员码</button>
              </div>
              <div v-if="memberProfile" style="margin-top: 12px">
                <div class="row" style="justify-content: space-between; font-size: 11px; opacity: 0.9">
                  <span>成长值 {{ memberProfile.growth_value }}</span>
                  <span v-if="memberProfile.next_level_name">下一等级：{{ memberProfile.next_level_name }}（{{ memberProfile.next_level_growth }}）</span>
                </div>
                <div style="height: 6px; background: rgba(255,255,255,0.25); border-radius: 99px; margin-top: 5px; overflow: hidden">
                  <div :style="{ width: memberGrowthPct + '%', height: '100%', background: '#fde047' }"></div>
                </div>
              </div>
            </div>

            <!-- 手机号一键绑定/登录（无需手输内部 member_id；生产环境老会员可填会员码核验） -->
            <div v-if="!memberProfile" class="card stack" style="gap: 8px">
              <div class="card-title">手机号一键绑定会员</div>
              <div class="field-hint">输入手机号即可同步您的余额、积分与会员等级（演示可试 13800000001；老会员跨设备登录可填会员码核验）</div>
              <input v-model="memberBindForm.phone" class="input mono" maxlength="11" placeholder="11 位手机号（如演示号 13800000001）" />
              <input v-model="memberBindForm.nickname" class="input" placeholder="您的昵称（新会员选填）" />
              <input v-model="memberBindForm.member_code" class="input mono" placeholder="会员码（老会员新设备核验用，新会员可留空）" />
              <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" :disabled="bindingMember" @click="bindCustomerMember">
                {{ bindingMember ? '绑定中...' : '立即绑定 / 登录会员' }}
              </button>
            </div>

            <!-- 余额 / 积分 / 优惠券 三宫格 -->
            <div class="card" style="display: grid; grid-template-columns: repeat(3, 1fr); text-align: center; padding: 14px 8px">
              <div role="button" tabindex="0" style="cursor: pointer" @click="openMemberSection('recharge')" @keydown.enter="openMemberSection('recharge')">
                <div class="mono" style="font-size: 17px; font-weight: 800">¥{{ memberProfile ? ((memberProfile.balance_fen || 0) / 100).toFixed(2) : '0.00' }}</div>
                <div class="field-hint">储值余额</div>
                <div style="font-size: 11px; font-weight: 600" :style="{ color: shopTheme.primary_color }">去充值 ›</div>
              </div>
              <div role="button" tabindex="0" style="cursor: pointer" @click="openMemberSection('points')" @keydown.enter="openMemberSection('points')">
                <div class="mono" style="font-size: 17px; font-weight: 800">{{ memberProfile ? memberProfile.points : 0 }}</div>
                <div class="field-hint">可用积分</div>
                <div style="font-size: 11px; font-weight: 600" :style="{ color: shopTheme.primary_color }">兑好礼 ›</div>
              </div>
              <div role="button" tabindex="0" style="cursor: pointer" @click="openMemberSection('coupons')" @keydown.enter="openMemberSection('coupons')">
                <div class="mono" style="font-size: 17px; font-weight: 800">{{ myCoupons.length }}</div>
                <div class="field-hint">优惠券</div>
                <div style="font-size: 11px; font-weight: 600" :style="{ color: shopTheme.primary_color }">去使用 ›</div>
              </div>
            </div>

            <!-- 在线储值档位 -->
            <div v-if="showRechargePanel" id="gb-recharge" class="card stack" style="gap: 8px">
              <div class="card-title">💰 会员储值档位（充赠即时到账）</div>
              <div v-for="pkg in rechargePackages" :key="pkg.id" class="stat-card row" style="justify-content: space-between">
                <div>
                  <strong>充 ¥{{ (pkg.pay_fen / 100).toFixed(2) }} 赠 ¥{{ (pkg.gift_fen / 100).toFixed(2) }}</strong>
                  <div class="field-hint">{{ pkg.rules_desc || '储值余额长期有效' }}</div>
                </div>
                <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" :disabled="rechargingId === pkg.id" @click="doCustomerRecharge(pkg)">
                  {{ rechargingId === pkg.id ? '充值中...' : '模拟充值' }}
                </button>
              </div>
              <div v-if="!rechargePackages.length" class="field-hint">门店暂未设置储值档位</div>
            </div>

            <!-- 积分兑换好礼（自动带入已绑定会员身份） -->
            <div v-if="showPointsPanel" id="gb-points" class="card stack" style="gap: 8px">
              <div class="card-title">🎁 积分兑换好礼</div>
              <div v-for="item in gbData.points_items || []" :key="item.id" class="stat-card row" style="justify-content: space-between">
                <div>
                  <strong>{{ item.title }}</strong>
                  <div class="field-hint">{{ item.points ?? item.config_json?.points ?? 50 }} 积分 · 余 {{ item.stock ?? item.config_json?.stock ?? 0 }} 件</div>
                </div>
                <button class="btn btn-primary btn-sm" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" :disabled="redeemingId === item.id" @click="redeemPointsItem(item)">
                  {{ redeemingId === item.id ? '兑换中...' : '立即兑换' }}
                </button>
              </div>
              <div v-if="!(gbData.points_items || []).length" class="field-hint">暂无可兑换好礼</div>
              <div v-if="redeemResult" class="alert alert-info">{{ redeemResult }}</div>
            </div>

            <div v-if="showCouponsPanel" id="gb-coupons" class="card stack">
              <div class="card-title">我的优惠券</div>
              <div v-for="coupon in myCoupons" :key="coupon.id" class="stat-card stack"><strong>{{ coupon.title }}</strong><span class="mono">{{ coupon.coupon_code }}</span><span class="field-hint">有效期至 {{ coupon.expires_at?.slice(0, 10) }}，到店出示，使用条件以券面说明为准。</span><button class="btn btn-primary" @click="gbTab = 'menu'">去使用 · 选购套餐</button></div>
              <div v-if="!myCoupons.length" class="field-hint">还没有优惠券，去首页领取到店优惠。</div><button class="btn" @click="gbTab = 'index'">去领券</button>
            </div>
            <div v-if="showBookingsPanel" id="gb-bookings" class="card stack"><div class="card-title">我的到店预约</div><div v-for="booking in myBookings" :key="booking.booking_no" class="stat-card"><strong>{{ booking.service_name }}</strong><div>{{ booking.booking_date }} {{ booking.time_slot || booking.slot }}</div><div class="mono">核销码：{{ booking.booking_code }}</div><div>{{ booking.status === 'verified' ? '已核销' : '预约已受理' }}</div></div><div v-if="!myBookings.length" class="field-hint">暂无预约记录</div><button class="btn" @click="gbTab = 'index'">预约到店服务</button></div>

            <div class="card stack" style="gap: 8px; font-size: 13px">
              <div class="row" style="justify-content: space-between; cursor: pointer" @click="gbTab = 'orders'">
                <span>🎟️ 我的团购券与订单</span><span class="field-hint">{{ myOrders.length }} 笔 ›</span>
              </div>
              <div class="row" style="justify-content: space-between; cursor: pointer" @click="openMemberSection('bookings')">
                <span>📅 我的到店预约</span><span class="field-hint">去预约 ›</span>
              </div>
              <div class="row" style="justify-content: space-between">
                <button class="btn" @click="showStoreContact('navigation')">📍 门店导航</button><button class="btn" @click="showStoreContact('phone')">📞 联系门店</button>
              </div>
              <div v-if="memberProfile" class="row" style="justify-content: space-between; cursor: pointer; color: #64748b" @click="logoutCustomerMember">
                <span>安全退出 / 切换手机号</span><span>退出 ›</span>
              </div>
            </div>
          </div>
        </div>

        <div v-if="showNavigationPanel" class="gb-navigation-backdrop" @click.self="showNavigationPanel = false" @keydown.esc="showNavigationPanel = false">
          <section ref="navigationPanel" class="gb-navigation-sheet" @keydown.tab="trapNavigationFocus" role="dialog" aria-modal="true" aria-label="选择手机地图导航" tabindex="-1">
            <div class="row" style="justify-content: space-between"><h3>选择手机地图导航</h3><button class="btn btn-sm" @click="showNavigationPanel = false">关闭</button></div>
            <strong>{{ navigationStore?.name || '门店地址' }}</strong><p>{{ navigationStore?.address || '暂未设置地址，请联系门店' }}</p>
            <a v-for="link in navigationLinks" :key="link.name" :href="link.url" target="_blank" rel="noopener noreferrer" class="btn">{{ link.name }} · 打开导航 ↗</a>
            <p v-if="!navigationLinks.length" class="field-hint">门店暂未配置坐标，可复制地址后在手机地图搜索。</p>
            <button class="btn btn-primary" :disabled="!navigationStore?.address" @click="copyGroupText(navigationStore?.address, '门店地址')">复制门店地址</button>
          </section>
        </div>
        <!-- 底部动态 Tab 固定栏（严格同步商家店铺设计的 2~4 个 Tab） -->
        <div class="gb-tabbar" :style="{ gridTemplateColumns: `repeat(${gbTabBarItems.length}, 1fr)` }">
          <button
            v-for="tb in gbTabBarItems"
            :key="tb.key"
            class="gb-tab-btn"
            :class="{ active: gbTab === tb.key }"
            :style="gbTab === tb.key ? { color: shopTheme.primary_color } : {}"
            @click="gbTab = tb.key"
          >
            {{ tb.icon }} {{ tb.text }}
          </button>
        </div>

        <!-- 商品详情抽屉弹窗 -->
        <div v-if="detailProduct" class="modal-mask" @click.self="detailProduct = null">
          <div class="modal-box" style="max-width: 400px">
            <div class="modal-header">
              <h3>{{ detailProduct.title }}</h3>
              <button class="btn btn-sm" @click="detailProduct = null">关闭</button>
            </div>
            <div class="stack" style="max-height: 62vh; overflow-y: auto; gap: 8px">
              <img v-if="detailProduct.cover_image_url" :src="detailProduct.cover_image_url" style="width: 100%; border-radius: 8px" />
              <div class="mono" :style="{ color: shopTheme.primary_color, fontSize: '20px', fontWeight: 800 }">¥{{ (detailProduct.price_fen / 100).toFixed(2) }}</div>
              <div class="field-hint">{{ detailProduct.content_desc }} · {{ detailProduct.usage_rules }}</div>
              <template v-if="(detailProduct.detail_images || []).length">
                <div class="field-hint">商品详情长图：</div>
                <img v-for="(img, idx) in detailProduct.detail_images" :key="idx" :src="img" style="width: 100%; border-radius: 8px" />
              </template>
            </div>
            <div class="modal-footer">
              <button class="btn" @click="detailProduct = null">继续逛逛</button>
              <button class="btn" @click="addToCart(detailProduct); detailProduct = null; gbTab = 'menu'">加入购物车</button>
              <button class="btn btn-primary" :disabled="detailProduct.stock <= 0" @click="buyProductNow(detailProduct)">立即抢购</button>
            </div>
          </div>
        </div>

        <!-- 购物车合并结算弹窗 -->
        <div v-if="showCheckoutModal" class="modal-mask" @click.self="showCheckoutModal = false">
          <div class="modal-box" style="max-width: 400px">
            <div class="modal-header">
              <h3>确认下单 · 合计 ¥{{ (cartTotalFen / 100).toFixed(2) }}</h3>
              <button class="btn btn-sm" @click="showCheckoutModal = false">取消</button>
            </div>
            <div class="stack" style="gap: 8px">
              <div v-for="ci in cartItems" :key="ci.id" class="row" style="justify-content: space-between; font-size: 13px">
                <span>{{ ci.title }}</span><div class="row"><button class="btn btn-sm" @click="subFromCart(ci.id)">−</button>{{ ci.qty }}<button class="btn btn-sm" @click="addToCart(ci)">+</button></div>
                <strong class="mono">¥{{ ((ci.price_fen * ci.qty) / 100).toFixed(2) }}</strong>
              </div>
              <input v-model="gbBuyer.customer_name" class="input" placeholder="联系人姓名" />
              <input v-model="gbBuyer.customer_phone" class="input mono" placeholder="11 位手机号（接收电子券码）" />
              <input v-model="gbBuyer.promoter_code" class="input" placeholder="可选：达人推广码" />
            </div>
            <div class="modal-footer">
              <button class="btn" @click="showCheckoutModal = false">取消</button>
              <button class="btn btn-primary" :style="{ background: shopTheme.primary_color, borderColor: shopTheme.primary_color }" :disabled="submittingOrder" @click="submitCartCheckout">
                {{ submittingOrder ? '结算中...' : '立即模拟支付并出券' }}
              </button>
            </div>
          </div>
        </div>

        <!-- 会员码弹窗 -->
        <div v-if="showMemberCodeModal && memberProfile" class="modal-mask" @click.self="showMemberCodeModal = false">
          <div class="modal-box" style="max-width: 380px; text-align: center">
            <div class="modal-header">
              <h3>我的到店会员码</h3>
              <button class="btn btn-sm" @click="showMemberCodeModal = false">关闭</button>
            </div>
            <div class="mono" style="padding: 16px; background: #f8fafc; border: 2px dashed #cbd5e1; border-radius: 10px; font-weight: 800; word-break: break-all; margin: 12px 0">
              {{ memberProfile.member_code }}
            </div>
            <div class="field-hint">到店消费或核销时出示即可累计成长值与积分</div>
          </div>
        </div>
      </div>

      <!-- 2. 视频号爆店码扫码页 -->
      <div v-else-if="mode === 'store-qr'" class="phone-body stack">
        <div v-if="qrData" class="card stack">
          <div class="card-title">{{ qrData.shop?.name }} · 扫码优惠活动</div>
          <div class="field-hint">{{ qrData.shop?.address }}</div>
          <div v-for="c in qrData.coupons || []" :key="c.id" class="stat-card">
            <strong>{{ c.title }}</strong>
            <div class="field-hint">消费满 ¥{{ (c.min_spend_fen / 100).toFixed(2) }} 立减 ¥{{ (c.discount_fen / 100).toFixed(2) }}</div>
            <button class="btn btn-primary btn-sm" style="margin-top: 8px" :disabled="claimingCouponId === c.id" @click="claimQrCoupon(c.id)">
              {{ claimingCouponId === c.id ? '领券中...' : '参加活动并领券' }}
            </button>
          </div>
          <div v-if="claimedQr" class="alert alert-info mono">
            领券成功！收银台核验凭证码：{{ claimedQr.claim_code }}
          </div>
        </div>
      </div>

      <!-- 3. NFC 碰一碰门店页 -->
      <div v-else-if="mode === 'nfc'" class="phone-body stack">
        <div v-if="nfcData" class="stack">
          <div class="card">
            <div class="card-title">{{ nfcData.tag?.store_name }} · 碰一碰门店服务</div>
            <div class="field-hint">桌牌位置：{{ nfcData.tag?.location_label }} ｜ 访客 WiFi：{{ nfcData.tools?.wifi_ssid || '未配置' }}</div>
          </div>
          <div class="card stack">
            <div class="card-title">编辑您的真实体验分享</div>
            <textarea v-model="nfcShareText" class="textarea" rows="3"></textarea>
            <button class="btn btn-primary btn-sm" @click="submitNfcShare">确认分享记录（由本人确认）</button>
          </div>
          <div class="card stack">
            <div class="card-title">门店幸运抽奖</div>
            <button class="btn btn-soft btn-sm" :disabled="drawingLottery" @click="drawNfcLottery">
              {{ drawingLottery ? '抽奖中...' : '点击参加抽奖' }}
            </button>
            <div v-if="drawResult" class="alert alert-info">{{ drawResult }}</div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast } from '@/store/session'
import { storeMapLinks } from '@/utils/storeNavigation'

const route = useRoute()
const mode = computed(() => String(route.meta.h5Mode || 'group-buy'))
const headerTitle = computed(() => mode.value === 'store-qr' ? '扫码门店优惠' : mode.value === 'nfc' ? '碰一碰门店服务' : '视频号团购商城')

function randomDemoPhone() {
  const tail = String(Math.floor(10000000 + Math.random() * 89999999))
  return `138${tail}`
}

function nextDateStr(offsetDays = 1) {
  const d = new Date(Date.now() + offsetDays * 86400000)
  return d.toISOString().slice(0, 10)
}

const pageError = ref('')
const shopDesign = ref<any>(null)
const shopTheme = computed(() => shopDesign.value?.theme || { primary_color: '#e11d48', bg_color: '#f6f7f9' })
const shopDesignName = computed(() => shopDesign.value?.shop_name || '')
const shopDesignBanner = computed(() => {
  const comps = shopDesign.value?.schema?.components || []
  const b = comps.find((c: any) => c.type === 'banner' && c.visible !== false)
  return b?.props?.items?.[0] || null
})
const failedBanner = ref('')
const bannerImage = computed(() => {
  const url = shopDesignBanner.value?.image_url || ''
  return url === failedBanner.value ? '' : url
})
const shopNoticeText = computed(() => {
  const comps = shopDesign.value?.schema?.components || []
  const n = comps.find((c: any) => c.type === 'notice' && c.visible !== false)
  return n?.props?.text || ''
})

// Group-buy (McDonald's / KFC style dynamic 2-4 Tab)
type GbTabKey = 'index' | 'menu' | 'orders' | 'mine'
const gbTab = ref<GbTabKey>('index')
const gbData = ref<any>(null)
const gbBuyer = reactive({ customer_name: '到店顾客', customer_phone: randomDemoPhone(), promoter_code: '' })
const myOrders = ref<any[]>([])
const orderLookupNo = ref('')
const lookingUpOrder = ref(false)
const submittingOrder = ref(false)
const submittingRefund = ref(false)
const selectedStoreId = ref<number>(0)
const menuKeyword = ref('')
const activeCatId = ref<number>(0)
const cart = reactive<Record<number, number>>({})
const detailProduct = ref<any>(null)
const showCheckoutModal = ref(false)
const bookingSubmit = reactive({ form_id: 0, customer_name: '林小姐', customer_phone: randomDemoPhone(), booking_date: nextDateStr(1), time_slot: '10:00-12:00' })
const createdBooking = ref<any>(null)
const submittingBooking = ref(false)

// 幂等键缓存（网络超时重试复用同键防重复扣库存/重复入账，仅在成功、载荷变动或明确 4xx 业务拒绝后重置）
const pendingCartSig = ref('')
const pendingCartKey = ref('')
const pendingRechargeSig = ref('')
const pendingRechargeKey = ref('')
const pendingRedeemSig = ref('')
const pendingRedeemKey = ref('')

// 我的个人中心
const memberProfile = ref<any>(null)
const memberBindForm = reactive({ phone: '', nickname: '', member_code: '' })
const bindingMember = ref(false)
const showMemberCodeModal = ref(false)
const showRechargePanel = ref(true)
const showPointsPanel = ref(true)
const showCouponsPanel = ref(false)
const showBookingsPanel = ref(false)
const myCoupons = ref<any[]>([])
const myBookings = ref<any[]>([])
const claimingGroupCoupon = ref<number | null>(null)
const availableCoupons = computed(() => shopDesign.value?.coupons || [])
const activeBookingForm = computed(() => (gbData.value?.booking_forms || []).find((f: any) => f.id === bookingSubmit.form_id))
const bookingSlots = computed(() => (activeBookingForm.value?.slots_by_date?.[bookingSubmit.booking_date] || activeBookingForm.value?.time_slots || []).filter((s: any) => (s.remaining ?? s.capacity ?? 1) > 0))

async function openMemberSection(section: 'recharge' | 'points' | 'coupons' | 'bookings') {
  gbTab.value = 'mine'
  if (section === 'recharge') showRechargePanel.value = true
  if (section === 'points') showPointsPanel.value = true
  if (section === 'coupons') showCouponsPanel.value = true
  if (section === 'bookings') { showBookingsPanel.value = true; await refreshBookings() }
  await Promise.resolve()
  document.getElementById(`gb-${section}`)?.scrollIntoView({ block: 'start', behavior: 'auto' })
}

async function claimGroupCoupon(coupon: any) {
  if (claimingGroupCoupon.value !== null || myCoupons.value.some(c => c.campaign_id === coupon.id)) return
  claimingGroupCoupon.value = coupon.id
  try {
    const result = await api.post(`/api/v1/customer/group-buy/coupons/${coupon.id}/claim`, { merchant_id: Number(route.params.merchantId) })
    myCoupons.value = [result, ...myCoupons.value.filter(c => c.id !== result.id)]
    pushToast('领取成功，可在「我的优惠券」查看', 'success')
  } catch (e: any) { pushToast(e.message || '领券失败，请重试', 'error') }
  finally { claimingGroupCoupon.value = null }
}

async function refreshBookings() {
  myBookings.value = await Promise.all(myBookings.value.map(async booking => {
    try { return await api.get(`/api/v1/customer/group-buy/bookings/${booking.booking_no}`, { merchant_id: Number(route.params.merchantId) }) }
    catch { return booking }
  }))
}

const showNavigationPanel = ref(false)
const navigationStore = ref<any>(null)
const navigationPanel = ref<HTMLElement | null>(null)
let navigationTrigger: HTMLElement | null = null
watch(showNavigationPanel, async open => {
  if (open) { navigationTrigger = document.activeElement as HTMLElement; await nextTick(); navigationPanel.value?.focus() }
  else navigationTrigger?.focus()
})
function trapNavigationFocus(event: KeyboardEvent) {
  const elements = navigationPanel.value?.querySelectorAll<HTMLElement>('a, button:not(:disabled)')
  if (!elements?.length) return
  const first = elements[0], last = elements[elements.length - 1]
  if (event.shiftKey && (document.activeElement === first || document.activeElement === navigationPanel.value)) { event.preventDefault(); last.focus() }
  else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus() }
}
const navigationLinks = computed(() => storeMapLinks(navigationStore.value))
function showStoreContact(action: 'navigation' | 'phone', target?: any) {
  const store = target || activeStore.value
  if (action === 'navigation') { navigationStore.value = store; showNavigationPanel.value = true; return }
  if (!store?.phone) return pushToast('门店暂未设置联系电话', 'info')
  window.location.href = `tel:${String(store.phone).replace(/[^+0-9-]/g, '')}`
}
async function copyGroupText(text: string, label = '内容') {
  if (!text) return pushToast(`暂无可复制的${label}`, 'warn')
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(text)
    else {
      const field = document.createElement('textarea'); field.value = text; field.style.position = 'fixed'; field.style.opacity = '0'; document.body.appendChild(field)
      try { field.select(); if (!document.execCommand('copy')) throw new Error('copy failed') } finally { field.remove() }
    }
    pushToast(`${label}已复制`, 'success')
  } catch { pushToast(`复制失败，请长按复制：${text}`, 'warn') }
}


function buyProductNow(product: any) {
  if ((product.stock ?? 0) <= 0) return pushToast('商品已售罄', 'warn')
  if (!cart[product.id]) addToCart(product)
  detailProduct.value = null
  showCheckoutModal.value = true
}
const rechargingId = ref<number | null>(null)
const redeemingId = ref<number | null>(null)
const redeemResult = ref('')

const allStores = computed(() => gbData.value?.stores || shopDesign.value?.stores || [])
const activeStore = computed(() => allStores.value.find((s: any) => s.id === selectedStoreId.value) || allStores.value[0] || null)
const gbCategories = computed(() => [{ id: 0, name: '全部热卖' }, ...(shopDesign.value?.categories || gbData.value?.categories || [])])
const rechargePackages = computed(() => memberProfile.value?.recharge_packages || shopDesign.value?.recharge_packages || [])

const DEFAULT_GB_TABS: Array<{ key: GbTabKey; icon: string; text: string }> = [
  { key: 'index', icon: '🏠', text: '首页' },
  { key: 'menu', icon: '🛍️', text: '选购' },
  { key: 'orders', icon: '🎟️', text: '订单' },
  { key: 'mine', icon: '👤', text: '我的' },
]
const TAB_ICON_MAP: Record<GbTabKey, string> = { index: '🏠', menu: '🛍️', orders: '🎟️', mine: '👤' }
const gbTabBarItems = computed(() => {
  const configured = shopDesign.value?.miniapp?.tab_bar
  if (Array.isArray(configured) && configured.length >= 2) {
    const items: Array<{ key: GbTabKey; icon: string; text: string }> = []
    for (const tb of configured) {
      const path = String(tb?.pagePath || '')
      const key: GbTabKey | null = path.includes('index') ? 'index' : path.includes('menu') ? 'menu' : path.includes('orders') ? 'orders' : path.includes('mine') ? 'mine' : null
      if (key && !items.some((x) => x.key === key)) {
        items.push({ key, icon: TAB_ICON_MAP[key], text: String(tb?.text || key) })
      }
    }
    if (items.length >= 2) return items
  }
  return DEFAULT_GB_TABS
})

const storeProducts = computed(() => {
  const list = gbData.value?.products || []
  const sid = activeStore.value?.id
  if (!sid) return list
  return list.filter((p: any) => !Array.isArray(p.applicable_store_ids) || !p.applicable_store_ids.length || p.applicable_store_ids.includes(sid))
})
const filteredMenuProducts = computed(() => {
  const q = menuKeyword.value.trim().toLowerCase()
  return storeProducts.value.filter((p: any) => {
    const catOk = activeCatId.value === 0 || Number(p.category_id || 0) === activeCatId.value
    const kwOk = !q || `${p.title} ${p.content_desc || ''}`.toLowerCase().includes(q)
    return catOk && kwOk
  })
})
const cartItems = computed(() =>
  storeProducts.value
    .filter((p: any) => (cart[p.id] || 0) > 0)
    .map((p: any) => ({ ...p, qty: cart[p.id] })),
)
const cartCount = computed(() => cartItems.value.reduce((s: number, it: any) => s + it.qty, 0))
const cartTotalFen = computed(() => cartItems.value.reduce((s: number, it: any) => s + it.qty * (it.price_fen || 0), 0))
const memberGrowthPct = computed(() => {
  const cur = Number(memberProfile.value?.growth_value || 0)
  const target = Math.max(Number(memberProfile.value?.next_level_growth || 500), 1)
  return Math.min(100, Math.round((cur / target) * 100))
})

// Capture the owner when this page mounts. A response may arrive after a shop switch.
const ordersStorageKey = `laike_h5_m${Number(route.params.merchantId)}_orders`
const refreshingGroupOrders = ref(false)
let groupOrderVersion = 0
function groupOrderStatus(order: any) {
  if (order.refund_status === 'refunded' || order.pay_status === 'refunded') return '已退款'
  if (['refunding', 'applied'].includes(order.refund_status)) return '退款审核中'
  if (order.use_status === 'used' || (order.quantity && order.used_count >= order.quantity)) return '已核销'
  if (order.used_count > 0) return `已核销 ${order.used_count}/${order.quantity}`
  if (order.can_verify === false) return '当前不可核销'
  return order.pay_status === 'paid' ? '待核销' : '待支付'
}
async function refreshGroupOrders() {
  if (refreshingGroupOrders.value || submittingRefund.value || !myOrders.value.length) return
  const version = groupOrderVersion
  refreshingGroupOrders.value = true
  try {
    const results = await Promise.allSettled(myOrders.value.map(order => api.get(`/api/v1/customer/group-buy/orders/${encodeURIComponent(order.order_no)}`, { merchant_id: Number(route.params.merchantId) })))
    if (version !== groupOrderVersion) return
    const updated = new Map(results.flatMap(result => result.status === 'fulfilled' ? [[result.value.order_no, result.value]] : []))
    myOrders.value = myOrders.value.map(order => updated.get(order.order_no) || order)
    persistOrders()
    if (results.some(result => result.status === 'rejected')) pushToast('部分订单状态刷新失败，请稍后重试', 'warn')
  } finally { refreshingGroupOrders.value = false }
}
watch(gbTab, tab => { if (mode.value === 'group-buy' && tab === 'orders') void refreshGroupOrders() })
function loadSavedOrders() {
  try {
    const raw = localStorage.getItem(ordersStorageKey)
    const parsed = raw ? JSON.parse(raw) : []
    myOrders.value = Array.isArray(parsed) ? parsed : []
  } catch {
    myOrders.value = []
  }
}
function persistOrders() {
  try {
    localStorage.setItem(ordersStorageKey, JSON.stringify(myOrders.value.slice(0, 50)))
  } catch {}
}

function onStoreSwitch() {
  // 切换门店时清除不适用于新门店的购物车商品，避免提交到错误门店
  const allowed = new Set(storeProducts.value.map((p: any) => p.id))
  for (const k of Object.keys(cart)) {
    if (!allowed.has(Number(k))) delete cart[Number(k)]
  }
  pendingCartSig.value = ''
  pendingCartKey.value = ''
}

function openDetailModal(p: any) { detailProduct.value = p }
function addToCart(p: any) {
  const cur = cart[p.id] || 0
  if (cur >= (p.stock ?? 0)) return pushToast('已达当前库存上限', 'warn')
  cart[p.id] = cur + 1
}
function subFromCart(id: number) {
  const cur = cart[id] || 0
  if (cur <= 1) delete cart[id]
  else cart[id] = cur - 1
}

function isClientBusinessError(e: any) {
  const status = Number(e?.status || e?.statusCode || 0)
  return status >= 400 && status < 500
}

// Store-QR
const qrData = ref<any>(null)
const claimedQr = ref<any>(null)
const claimingCouponId = ref<number | null>(null)

// NFC
const nfcData = ref<any>(null)
const nfcShareText = ref('今天到店体验很棒，环境干净服务热情！')
const drawResult = ref('')
const drawingLottery = ref(false)

function syncBookingDefaults() {
  const form = (gbData.value?.booking_forms || []).find((f: any) => f.id === bookingSubmit.form_id)
  if (form?.available_dates?.[0]) bookingSubmit.booking_date = form.available_dates[0]
  syncBookingSlot()
}

function syncBookingSlot() { bookingSubmit.time_slot = bookingSlots.value[0]?.slot || '' }

async function submitCartCheckout() {
  if (submittingOrder.value || !cartItems.value.length) return
  if (!/^1\d{10}$/.test(gbBuyer.customer_phone.trim())) return pushToast('请填写 11 位联系手机号', 'warn')
  const items = cartItems.value.map((ci: any) => ({ product_id: ci.id, quantity: ci.qty }))
  const storeId = activeStore.value?.id
  const sig = JSON.stringify({ m: Number(route.params.merchantId), s: storeId || 0, items, p: gbBuyer.customer_phone.trim(), pr: gbBuyer.promoter_code.trim() })
  if (pendingCartSig.value !== sig || !pendingCartKey.value) {
    pendingCartSig.value = sig
    pendingCartKey.value = makeIdempotencyKey('cust_cart')
  }
  submittingOrder.value = true
  try {
    const res = await api.post('/api/v1/customer/group-buy/cart-checkout', {
      merchant_id: Number(route.params.merchantId),
      store_id: storeId,
      items,
      customer_name: gbBuyer.customer_name || '到店顾客',
      customer_phone: gbBuyer.customer_phone.trim(),
      promoter_code: gbBuyer.promoter_code.trim() || undefined,
    }, { idempotencyKey: pendingCartKey.value })
    const created = Array.isArray(res?.orders) ? res.orders : []
    myOrders.value = [...created, ...myOrders.value.filter((o) => !created.some((n: any) => n.order_no === o.order_no))]
    persistOrders()
    for (const k of Object.keys(cart)) delete cart[Number(k)]
    pendingCartSig.value = ''
    pendingCartKey.value = ''
    showCheckoutModal.value = false
    gbTab.value = 'orders'
    pushToast(`结算成功，已生成 ${created.length} 张电子核销券码！`, 'success')
  } catch (e: any) {
    if (isClientBusinessError(e)) {
      pendingCartSig.value = ''
      pendingCartKey.value = ''
    }
    pushToast(e.message || '购物车结算失败', 'error')
  } finally {
    submittingOrder.value = false
  }
}

async function lookupOrderByNo() {
  const no = orderLookupNo.value.trim()
  if (!no || lookingUpOrder.value) return
  lookingUpOrder.value = true
  try {
    const ord = await api.get(`/api/v1/customer/group-buy/orders/${encodeURIComponent(no)}`, {
      merchant_id: Number(route.params.merchantId),
    })
    myOrders.value = [ord, ...myOrders.value.filter((x) => x.order_no !== ord.order_no)]
    persistOrders()
    orderLookupNo.value = ''
    pushToast('已找回订单并刷新最新核销状态', 'success')
  } catch (e: any) {
    pushToast(e.message || '未查到该订单号', 'error')
  } finally {
    lookingUpOrder.value = false
  }
}

async function applyRefundFor(ord: any) {
  if (!ord || submittingRefund.value) return
  groupOrderVersion++
  submittingRefund.value = true
  try {
    await api.post(`/api/v1/customer/group-buy/orders/${ord.order_no}/refund-apply`, { reason: '顾客申请未使用退款' })
    const latest = myOrders.value.find(order => order.order_no === ord.order_no) || ord
    Object.assign(latest, { refund_status: 'refunding', can_verify: false, voucher_code: null })
    persistOrders()
    pushToast('售后退款申请已提交，该券已冻结不可核销', 'info')
  } catch (e: any) { pushToast(e.message || '申请失败', 'error') } finally { submittingRefund.value = false }
}

async function bindCustomerMember() {
  if (bindingMember.value) return
  const phone = memberBindForm.phone.trim()
  if (!/^1\d{10}$/.test(phone)) return pushToast('请输入 11 位手机号', 'warn')
  bindingMember.value = true
  try {
    const res = await api.post('/api/v1/customer/group-buy/member/identify', {
      merchant_id: Number(route.params.merchantId),
      phone,
      nickname: memberBindForm.nickname.trim() || undefined,
      member_code: memberBindForm.member_code.trim() || undefined,
    })
    memberProfile.value = { ...res, phone_raw: phone }
    gbBuyer.customer_phone = phone
    const ownedCoupons = await api.get('/api/v1/customer/group-buy/coupons', { merchant_id: Number(route.params.merchantId) })
    myCoupons.value = ownedCoupons.items || []
    pushToast(`欢迎回来，${res.nickname}！已同步会员资产`, 'success')
  } catch (e: any) {
    pushToast(e.message || '绑定会员失败', 'error')
  } finally {
    bindingMember.value = false
  }
}

async function logoutCustomerMember() {
  try {
    await api.post('/api/v1/customer/group-buy/member/logout', { merchant_id: Number(route.params.merchantId) })
  } catch {}
  memberProfile.value = null
  memberBindForm.phone = ''
  memberBindForm.nickname = ''
  memberBindForm.member_code = ''
  myOrders.value = []
  myCoupons.value = []
  myBookings.value = []
  showMemberCodeModal.value = false
  createdBooking.value = null
  persistOrders()
  try { localStorage.removeItem(`laike_h5_m${Number(route.params.merchantId)}_bookings`) } catch {}
  gbBuyer.customer_phone = ''
  gbBuyer.customer_name = ''
  pendingCartSig.value = ''
  pendingCartKey.value = ''
  pendingRechargeSig.value = ''
  pendingRechargeKey.value = ''
  pendingRedeemSig.value = ''
  pendingRedeemKey.value = ''
  pushToast('已安全退出会员会话', 'info')
}

async function doCustomerRecharge(pkg: any) {
  if (!memberProfile.value) return pushToast('请先绑定会员手机号再充值', 'warn')
  if (rechargingId.value !== null) return
  const sig = `${Number(route.params.merchantId)}_${memberProfile.value.member_id}_${pkg.id}`
  if (pendingRechargeSig.value !== sig || !pendingRechargeKey.value) {
    pendingRechargeSig.value = sig
    pendingRechargeKey.value = makeIdempotencyKey('cust_rcg')
  }
  rechargingId.value = pkg.id
  try {
    const res = await api.post('/api/v1/customer/group-buy/recharge', {
      merchant_id: Number(route.params.merchantId),
      member_id: memberProfile.value.member_id,
      member_code: memberProfile.value.member_code,
      phone: memberProfile.value.phone_raw,
      package_id: pkg.id,
    }, { idempotencyKey: pendingRechargeKey.value })
    memberProfile.value.balance_fen = res.balance_fen
    pendingRechargeSig.value = ''
    pendingRechargeKey.value = ''
    pushToast(`储值成功！当前余额 ¥${((res.balance_fen || 0) / 100).toFixed(2)}`, 'success')
  } catch (e: any) {
    if (isClientBusinessError(e)) {
      pendingRechargeSig.value = ''
      pendingRechargeKey.value = ''
    }
    pushToast(e.message || '储值失败', 'error')
  } finally {
    rechargingId.value = null
  }
}

async function redeemPointsItem(item: any) {
  if (!memberProfile.value) return pushToast('请先在上方绑定会员手机号', 'warn')
  if (redeemingId.value !== null) return
  const sig = `${Number(route.params.merchantId)}_${memberProfile.value.member_id}_${item.campaign_id || item.id}`
  if (pendingRedeemSig.value !== sig || !pendingRedeemKey.value) {
    pendingRedeemSig.value = sig
    pendingRedeemKey.value = makeIdempotencyKey('cust_pts')
  }
  redeemingId.value = item.id
  try {
    const res = await api.post('/api/v1/customer/group-buy/points/redeem', {
      merchant_id: Number(route.params.merchantId),
      campaign_id: item.campaign_id || item.id,
      member_id: memberProfile.value.member_id,
      member_code: memberProfile.value.member_code,
      phone: memberProfile.value.phone_raw,
      quantity: 1,
    }, { idempotencyKey: pendingRedeemKey.value })
    memberProfile.value.points = res.remaining_points ?? memberProfile.value.points
    redeemResult.value = `兑换成功！「${item.title}」，剩余积分：${res.remaining_points ?? '-'}`
    pendingRedeemSig.value = ''
    pendingRedeemKey.value = ''
    pushToast('积分兑换成功', 'success')
  } catch (e: any) {
    if (isClientBusinessError(e)) {
      pendingRedeemSig.value = ''
      pendingRedeemKey.value = ''
    }
    pushToast(e.message || '积分兑换失败', 'error')
  } finally {
    redeemingId.value = null
  }
}

async function submitBooking() {
  if (submittingBooking.value) return
  if (!bookingSubmit.time_slot || !bookingSubmit.form_id) return pushToast('请选择可预约项目和时段', 'warn')
  if (!/^1\d{10}$/.test(bookingSubmit.customer_phone.trim())) return pushToast('请填写 11 位联系手机号', 'warn')
  submittingBooking.value = true
  try {
    createdBooking.value = await api.post('/api/v1/customer/group-buy/bookings', { ...bookingSubmit, merchant_id: Number(route.params.merchantId) }, { idempotencyKey: makeIdempotencyKey('cust_bk') })
    myBookings.value = [createdBooking.value, ...myBookings.value.filter(b => b.booking_no !== createdBooking.value.booking_no)]
    try { localStorage.setItem(`laike_h5_m${Number(route.params.merchantId)}_bookings`, JSON.stringify(myBookings.value)) } catch {}
    pushToast('到店预约提交成功', 'success')
  } catch (e: any) { pushToast(e.message || '预约失败', 'error') } finally { submittingBooking.value = false }
}

async function claimQrCoupon(couponId: number) {
  if (claimingCouponId.value !== null) return
  claimingCouponId.value = couponId
  try {
    claimedQr.value = await api.post(`/api/v1/customer/store-qr/${route.params.qrCode}/claim`, {
      coupon_id: couponId,
      customer_name: '扫码顾客',
    }, { idempotencyKey: makeIdempotencyKey('cust_qr') })
    pushToast('优惠券领取成功', 'success')
  } catch (e: any) { pushToast(e.message || '领券失败', 'error') } finally { claimingCouponId.value = null }
}

async function submitNfcShare() {
  try {
    await api.post(`/api/v1/customer/nfc/${route.params.tagCode}/share`, { platform: 'xiaohongshu', content: nfcShareText.value })
    pushToast('已记录您的分享，谢谢支持！', 'success')
  } catch (e: any) { pushToast(e.message || '分享失败', 'error') }
}

async function drawNfcLottery() {
  if (drawingLottery.value) return
  drawingLottery.value = true
  try {
    const res = await api.post(`/api/v1/customer/nfc/${route.params.tagCode}/draw`, { customer_name: '碰一碰顾客' }, { idempotencyKey: makeIdempotencyKey('cust_draw') })
    drawResult.value = res.won ? `恭喜抽中「${res.prize_name}」！领奖码：${res.claim_code}` : '谢谢参与，欢迎下次光临！'
  } catch (e: any) { drawResult.value = e.message || '抽奖暂不可用' } finally { drawingLottery.value = false }
}

onMounted(async () => {
  try {
    if (mode.value === 'group-buy') {
      loadSavedOrders()
      await refreshGroupOrders()
      try { myBookings.value = JSON.parse(localStorage.getItem(`laike_h5_m${Number(route.params.merchantId)}_bookings`) || '[]') } catch {}
      const ownedCoupons = await api.get('/api/v1/customer/group-buy/coupons', { merchant_id: Number(route.params.merchantId) })
      myCoupons.value = ownedCoupons.items || []
      const [gb, shop] = await Promise.all([
        api.get(`/api/v1/customer/group-buy/store/${route.params.merchantId}`),
        api.get(`/api/v1/customer/shop/${route.params.merchantId}`).catch(() => null),
      ])
      shopDesign.value = shop
      gbData.value = shop ? { ...gb, products: shop.products || gb.products, booking_forms: shop.booking_forms || gb.booking_forms } : gb
      if (allStores.value[0]) {
        selectedStoreId.value = allStores.value[0].id
      }
      if (gbData.value?.booking_forms?.[0]) {
        bookingSubmit.form_id = gbData.value.booking_forms[0].id
        syncBookingDefaults()
      }
    } else if (mode.value === 'store-qr') {
      qrData.value = await api.get(`/api/v1/customer/store-qr/${route.params.qrCode}`)
    } else if (mode.value === 'nfc') {
      nfcData.value = await api.get(`/api/v1/customer/nfc/${route.params.tagCode}`)
      if (nfcData.value?.copywritings?.[0]?.content) nfcShareText.value = nfcData.value.copywritings[0].content
    }
  } catch (e: any) {
    pageError.value = e.message || '该入口已失效或不存在'
  }
})
</script>

<style scoped>
.gb-navigation-backdrop { position: fixed; inset: 0; z-index: 1000; background: #17203380; display: flex; align-items: end; justify-content: center; padding: 16px; }
.gb-navigation-sheet { display: grid; gap: 12px; width: min(100%, 480px); background: white; border-radius: 20px; padding: 22px; padding-bottom: max(22px, env(safe-area-inset-bottom)); box-shadow: 0 12px 50px #17203330; }
.gb-navigation-sheet h3 { margin: 0; font-size: 17px; }.gb-navigation-sheet p { margin: 0; color: #64748b; font-size: 13px; }.gb-navigation-sheet .btn { min-height: 44px; }
.h5-wrap {
  min-height: 100vh;
  background: #e5e7eb;
  display: flex;
  justify-content: center;
  padding: 20px 12px;
}
.phone-frame {
  width: 100%;
  max-width: 430px;
  background: var(--bg-page);
  border-radius: 20px;
  box-shadow: var(--shadow-md);
  overflow: hidden;
  border: 1px solid var(--border-color);
  align-self: flex-start;
}
.phone-header {
  background: var(--bg-card);
  padding: 14px 16px;
  border-bottom: 1px solid var(--border-color);
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.phone-body {
  padding: 14px;
}
.gb-app {
  display: flex;
  flex-direction: column;
  min-height: 680px;
  position: relative;
}
.gb-content {
  flex: 1;
  padding-bottom: 58px;
}
.gb-banner {
  position: relative;
  overflow: hidden;
  border: none;
  padding: 0;
  color: white;
}
.gb-banner img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.gb-banner-copy {
  position: relative;
  padding: 18px 16px;
  overflow-wrap: anywhere;
}
.gb-banner img + .gb-banner-copy {
  padding-top: clamp(58px, 22vw, 96px);
  background: linear-gradient(0deg, rgba(14, 20, 30, .85), rgba(14, 20, 30, .45) 48%, transparent);
}
.gb-dual-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}
.gb-dual-btn {
  text-align: center;
  padding: 12px 8px;
  cursor: pointer;
}
.gb-menu-shell {
  display: flex;
  flex-direction: column;
  height: 620px;
  background: #fff;
  position: relative;
}
.gb-menu-top {
  padding: 10px 12px;
  border-bottom: 1px solid #f1f5f9;
}
.gb-menu-split {
  flex: 1;
  display: flex;
  overflow: hidden;
}
.gb-menu-cats {
  width: 92px;
  background: #f1f5f9;
  overflow-y: auto;
  flex-shrink: 0;
}
.gb-menu-cat {
  padding: 14px 8px;
  font-size: 12px;
  color: #475569;
  text-align: center;
  border-left: 3px solid transparent;
  cursor: pointer;
}
.gb-menu-cat.active {
  background: #fff;
  font-weight: 700;
}
.gb-menu-list {
  flex: 1;
  overflow-y: auto;
  padding: 8px 10px 72px;
}
.gb-menu-card {
  display: flex;
  gap: 10px;
  padding: 10px 0;
  border-bottom: 1px solid #f1f5f9;
}
.gb-menu-img {
  width: 74px;
  height: 74px;
  border-radius: 8px;
  object-fit: cover;
  flex-shrink: 0;
  cursor: pointer;
}
.gb-menu-ph {
  display: flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-weight: 700;
  font-size: 12px;
}
.gb-step {
  width: 24px;
  height: 24px;
  border-radius: 50%;
  border: none;
  font-weight: 700;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 15px;
}
.gb-step.sub {
  background: #fff;
  border: 1px solid #cbd5e1;
  color: #334155;
}
.gb-step.add {
  color: #fff;
}
.gb-capsule {
  position: absolute;
  left: 12px;
  right: 12px;
  bottom: 10px;
  height: 54px;
  background: #1e293b;
  border-radius: 999px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 8px 0 14px;
  box-shadow: 0 8px 20px rgba(15, 23, 42, 0.28);
}
.gb-cap-badge {
  width: 30px;
  height: 30px;
  border-radius: 50%;
  color: #fff;
  font-weight: 800;
  font-size: 13px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.gb-tabbar {
  position: sticky;
  bottom: 0;
  height: 52px;
  background: #fff;
  border-top: 1px solid #e2e8f0;
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  z-index: 10;
}
.gb-tab-btn {
  border: none;
  background: transparent;
  font-size: 12px;
  color: #64748b;
  cursor: pointer;
  font-weight: 600;
}
.gb-tab-btn.active {
  font-weight: 800;
}
</style>
