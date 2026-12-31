<template>
  <div class="stack">
    <div class="page-header">
      <div>
        <h2>视频号团购运营中心</h2>
        <div class="page-subtitle">门店/核销员、套餐商品、团购与预约双核销、退款佣金冲回、会员储值、8 类营销活动及 POI 内容发布（现金与算力绝对分账）</div>
      </div>
      <div class="row">
        <button class="btn btn-primary btn-sm" @click="router.push('/merchant/shop-design')">装修小程序店铺 & 下载代码包</button>
        <button class="btn btn-soft btn-sm" @click="openCustomerH5">打开顾客端 H5 选店下单</button>
        <button class="btn btn-sm" @click="loadAll">刷新团购数据</button>
      </div>
    </div>

    <div class="tabs-bar">
      <button class="tab-btn" :class="{ active: tab === 'overview' }" @click="tab = 'overview'">1. 运营中心与大屏</button>
      <button class="tab-btn" :class="{ active: tab === 'stores' }" @click="tab = 'stores'">2. 门店与核销员</button>
      <button class="tab-btn" :class="{ active: tab === 'products' }" @click="tab = 'products'">3. 套餐商品</button>
      <button class="tab-btn" :class="{ active: tab === 'orders' }" @click="tab = 'orders'">4. 团购订单与核销台</button>
      <button class="tab-btn" :class="{ active: tab === 'bookings' }" @click="tab = 'bookings'">5. 预约管理与核销台</button>
      <button class="tab-btn" :class="{ active: tab === 'members' }" @click="tab = 'members'">6. 会员储值与积分</button>
      <button class="tab-btn" :class="{ active: tab === 'marketing' }" @click="tab = 'marketing'">7. 营销活动与分销</button>
      <button class="tab-btn" :class="{ active: tab === 'content' }" @click="tab = 'content'">8. 团购视频、POI 与小程序</button>
    </div>

    <!-- 1. 运营中心 -->
    <div v-if="tab === 'overview'" class="stack">
      <div class="grid-4" v-if="overview">
        <div class="stat-card">
          <div class="stat-label">今日实收（已剔除取消与退款）</div>
          <div class="stat-value mono" style="color: var(--brand-red)">¥{{ fenToYuan(overview.today_revenue_fen) }}</div>
          <div class="stat-sub">独立现金账本，不混入算力点数</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">今日订单 / 待核销</div>
          <div class="stat-value mono">{{ overview.today_orders ?? 0 }} / {{ overview.pending_verify_count ?? 0 }}</div>
          <div class="stat-sub">待退款售后：{{ overview.pending_refund_count ?? 0 }} 笔</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">到店预约总数</div>
          <div class="stat-value mono">{{ overview.booking_count ?? bookings.length }}</div>
          <div class="stat-sub">预约核销与团购券核销分开处理</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">门店会员总数</div>
          <div class="stat-value mono">{{ overview.member_count ?? members.length }}</div>
          <div class="stat-sub">支持储值套餐、成长等级与积分兑换</div>
        </div>
      </div>

      <div class="card">
        <div class="card-title">
          <span>门店经营大屏</span>
          <select v-model="dashboardStoreId" class="select" style="width: 220px" @change="loadDashboard">
            <option value="">全部门店汇总</option>
            <option v-for="s in stores" :key="s.id" :value="String(s.id)">{{ s.name }}</option>
          </select>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>门店</th><th>订单数</th><th>实收金额(元)</th><th>已核销</th><th>待核销</th></tr></thead>
            <tbody>
              <tr v-for="d in dashboardRows" :key="d.store_id">
                <td><strong>{{ d.store_name }}</strong></td>
                <td class="mono">{{ d.order_count }}</td>
                <td class="mono">¥{{ fenToYuan(d.revenue_fen) }}</td>
                <td class="mono">{{ d.verified_count }}</td>
                <td class="mono">{{ d.pending_verify_count }}</td>
              </tr>
              <tr v-if="!dashboardRows.length"><td colspan="5" class="empty-state">暂无门店大屏数据</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 2. 门店与核销员 -->
    <div v-if="tab === 'stores'" class="grid-2">
      <div class="card stack">
        <div class="card-title">门店 / 分店管理</div>
        <div class="form-grid">
          <div class="form-field"><label>门店名称</label><input v-model="storeForm.name" class="input" placeholder="如：拾光咖啡·万象城分店" /></div>
          <div class="form-field"><label>联系电话</label><input v-model="storeForm.phone" class="input" /></div>
          <div class="form-field full"><label>经营地址</label><input v-model="storeForm.address" class="input" /></div>
          <div class="form-field"><label>营业时间</label><input v-model="storeForm.business_hours" class="input" /></div>
          <div class="form-field"><label style="margin-top:22px;display:flex;gap:6px"><input type="checkbox" v-model="storeForm.is_branch" /> 设为分店</label></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createStore">保存门店</button>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>名称</th><th>地址</th><th>营业时间</th></tr></thead>
            <tbody>
              <tr v-for="s in stores" :key="s.id">
                <td><strong>{{ s.name }}</strong> <span v-if="s.is_branch" class="badge badge-blue">分店</span></td>
                <td>{{ s.address }}</td>
                <td class="mono">{{ s.business_hours }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">员工与核销员分权（跨店核销强拦截）</div>
        <div class="form-grid">
          <div class="form-field"><label>员工姓名</label><input v-model="verifierForm.employee_name" class="input" placeholder="如：前台小王" /></div>
          <div class="form-field"><label>手机号</label><input v-model="verifierForm.phone" class="input" /></div>
          <div class="form-field full">
            <label>授权核销门店</label>
            <div class="row">
              <label v-for="s in stores" :key="s.id" style="display:flex;gap:4px;font-weight:400">
                <input type="checkbox" :value="s.id" v-model="verifierForm.store_ids" /> {{ s.name }}
              </label>
            </div>
          </div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createVerifier">添加核销员</button>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>核销员</th><th>可核销门店</th><th>状态</th></tr></thead>
            <tbody>
              <tr v-for="v in verifiers" :key="v.id">
                <td><strong>{{ v.employee_name }}</strong><div class="field-hint mono">{{ v.phone }}</div></td>
                <td>{{ (v.store_ids || []).map(storeName).join('、') || '-' }}</td>
                <td><span class="badge badge-green">{{ v.enabled ? '有效' : '停用' }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 3. 套餐商品 -->
    <div v-if="tab === 'products'" class="grid-2">
      <div class="card stack">
        <div class="card-title">新增团购套餐商品</div>
        <div class="form-grid">
          <div class="form-field full"><label>套餐标题</label><input v-model="prodForm.title" class="input" placeholder="如：新店双人手冲套餐" /></div>
          <div class="form-field"><label>团购价（元）</label><input v-model="prodPriceYuan" class="input mono" /></div>
          <div class="form-field"><label>门市原价（元）</label><input v-model="prodOrigYuan" class="input mono" /></div>
          <div class="form-field"><label>库存份数</label><input v-model.number="prodForm.stock" type="number" class="input mono" /></div>
          <div class="form-field"><label>有效天数</label><input v-model.number="prodForm.valid_days" type="number" class="input mono" /></div>
          <div class="form-field full"><label>套餐内容清单</label><input v-model="prodForm.content_desc" class="input" placeholder="美式/拿铁任选2杯 + 提拉米苏1份" /></div>
          <div class="form-field full"><label>使用限制</label><input v-model="prodForm.usage_rules" class="input" placeholder="周一至周日可用，节假日通用，免预约" /></div>
          <div class="form-field full">
            <label>适用门店（限定门店不跨店核销）</label>
            <div class="row">
              <label v-for="s in stores" :key="s.id" style="display:flex;gap:4px;font-weight:400">
                <input type="checkbox" :value="s.id" v-model="prodForm.applicable_store_ids" /> {{ s.name }}
              </label>
            </div>
          </div>
        </div>
        <button class="btn btn-primary btn-sm" @click="createProduct">上架团购套餐</button>
      </div>

      <div class="card stack">
        <div class="card-title">在售套餐列表（支持一键上下架与查看 AI 详情图绑定状态）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>套餐</th><th>团购价</th><th>库存</th><th>详情图</th><th>状态 / 操作</th></tr></thead>
            <tbody>
              <tr v-for="p in products" :key="p.id">
                <td><strong>{{ p.title }}</strong><div class="field-hint">{{ p.content_desc }}</div></td>
                <td class="mono">¥{{ fenToYuan(p.price_fen) }}</td>
                <td class="mono">{{ p.stock }}</td>
                <td>
                  <span class="badge" :class="(p.detail_images || []).length ? 'badge-green' : 'badge-gray'">
                    {{ (p.detail_images || []).length ? `已绑 ${p.detail_images.length} 图` : '未绑图' }}
                  </span>
                </td>
                <td>
                  <div class="row" style="gap: 6px">
                    <span class="badge" :class="p.status === 'on_sale' ? 'badge-green' : 'badge-gray'">{{ p.status === 'on_sale' ? '在售' : '下架' }}</span>
                    <button class="btn btn-sm" @click="toggleProductStatus(p)">{{ p.status === 'on_sale' ? '下架' : '上架' }}</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!products.length"><td colspan="5" class="empty-state">暂无团购套餐</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 4. 团购订单与团购核销台 -->
    <div v-if="tab === 'orders'" class="stack">
      <div class="card">
        <div class="card-title">团购核销台（仅核验团购券，已退款/跨店/预约码一律拦截）</div>
        <div class="row">
          <input v-model="voucherVerify.voucher_code" class="input mono" style="width: 240px" placeholder="输入或扫码团购券码" />
          <select v-model.number="voucherVerify.store_id" class="select" style="width: 200px">
            <option v-for="s in stores" :key="s.id" :value="s.id">{{ s.name }}</option>
          </select>
          <input v-model.number="voucherVerify.count" type="number" min="1" class="input mono" style="width: 90px" />
          <button class="btn btn-primary" :disabled="verifyingVoucher" @click="verifyVoucher">执行团购核销</button>
        </div>
      </div>

      <div class="card">
        <div class="card-title">
          <span>团购订单列表（共 {{ ordersTotal }} 笔 · 支持退款并自动冲回分销佣金）</span>
          <div class="row">
            <select v-model="orderRefundFilter" class="select" style="width: 140px" @change="orderPage = 1; loadOrders()">
              <option value="">全部售后状态</option>
              <option value="refunding">仅看待退款</option>
              <option value="refunded">已退款</option>
              <option value="none">未申请退款</option>
            </select>
            <button class="btn btn-sm" :disabled="orderPage <= 1" @click="orderPage -= 1; loadOrders()">上一页</button>
            <span class="mono field-hint">第 {{ orderPage }} 页</span>
            <button class="btn btn-sm" :disabled="orderPage * 20 >= ordersTotal" @click="orderPage += 1; loadOrders()">下一页</button>
          </div>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>订单号 / 券码</th><th>套餐</th><th>实付(元)</th><th>份数(已用/总)</th><th>付款 / 退款 / 使用状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="o in orders" :key="o.order_no">
                <td><div class="mono"><strong>{{ o.order_no }}</strong></div><div class="field-hint mono">券码: {{ o.voucher_code }}</div></td>
                <td>{{ o.product_title }}</td>
                <td class="mono">¥{{ fenToYuan(o.amount_fen) }}</td>
                <td class="mono">{{ o.used_count }} / {{ o.quantity }}</td>
                <td>
                  <span class="badge badge-blue">{{ o.pay_status }}</span>
                  <span class="badge" :class="o.refund_status === 'none' ? 'badge-gray' : 'badge-red'">{{ o.refund_status }}</span>
                  <span class="badge badge-green">{{ o.use_status }}</span>
                </td>
                <td>
                  <div class="row">
                    <button class="btn btn-sm" @click="voucherVerify.voucher_code = o.voucher_code">填入核销台</button>
                    <button v-if="o.pay_status === 'paid' && (o.refund_status === 'none' || o.refund_status === 'refunding')" class="btn btn-sm btn-soft" @click="refundOrder(o.order_no)">
                      {{ o.refund_status === 'refunding' ? '同意退款并冲回佣金' : '退款并冲回佣金' }}
                    </button>
                  </div>
                </td>
              </tr>
              <tr v-if="!orders.length"><td colspan="6" class="empty-state">暂无团购订单，可点右上角“打开顾客端 H5”模拟下一单</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 5. 预约管理与预约核销台 -->
    <div v-if="tab === 'bookings'" class="stack">
      <div class="grid-2">
        <div class="card stack">
          <div class="card-title">预约核销台（仅核验预约码，不与团购券混用）</div>
          <div class="row">
            <input v-model="bookingVerify.booking_code" class="input mono" style="flex: 1" placeholder="输入预约码" />
            <select v-model.number="bookingVerify.store_id" class="select" style="width: 180px">
              <option v-for="s in stores" :key="s.id" :value="s.id">{{ s.name }}</option>
            </select>
            <button class="btn btn-primary btn-sm" @click="verifyBooking">核销预约</button>
          </div>
        </div>

        <div class="card stack">
          <div class="card-title">新建到店预约项目</div>
          <div class="row">
            <input v-model="bookingFormCreate.service_name" class="input" style="flex: 1" placeholder="如：周末展厅样窗量尺体验" />
            <select v-model.number="bookingFormCreate.store_id" class="select" style="width: 160px">
              <option v-for="s in stores" :key="s.id" :value="s.id">{{ s.name }}</option>
            </select>
            <button class="btn btn-primary btn-sm" @click="createBookingForm">保存预约项目</button>
          </div>
        </div>
      </div>

      <div class="card">
        <div class="card-title">预约订单列表（支持改期并自动释放原时段名额）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>预约号 / 核销码</th><th>项目</th><th>到店时段</th><th>顾客</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="b in bookings" :key="b.booking_no">
                <td><div class="mono">{{ b.booking_no }}</div><div class="field-hint mono">码: {{ b.booking_code }}</div></td>
                <td>{{ b.service_name }}</td>
                <td class="mono">{{ b.booking_date }} {{ b.time_slot }}</td>
                <td>{{ b.customer_name }} ({{ b.customer_phone }})</td>
                <td><span class="badge badge-blue">{{ b.status }}</span></td>
                <td>
                  <div class="row">
                    <button class="btn btn-sm" @click="bookingVerify.booking_code = b.booking_code">填核销台</button>
                    <button v-if="b.status === 'booked'" class="btn btn-sm" @click="rescheduleBooking(b)">改期</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!bookings.length"><td colspan="6" class="empty-state">暂无预约订单</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 6. 会员储值与积分 -->
    <div v-if="tab === 'members'" class="grid-2">
      <div class="card stack">
        <div class="card-title">会员列表与储值</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>会员</th><th>成长值</th><th>储值余额</th><th>积分</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="m in members" :key="m.id">
                <td><strong>{{ m.nickname }}</strong><div class="field-hint mono">{{ m.phone }}</div></td>
                <td class="mono">{{ m.growth_value }}</td>
                <td class="mono">¥{{ fenToYuan(m.balance_fen) }}</td>
                <td class="mono">{{ m.points }}</td>
                <td>
                  <div class="row">
                    <button class="btn btn-sm" :disabled="rechargingMemberId === m.id" @click="rechargeMember(m)">{{ rechargingMemberId === m.id ? '入账中...' : '模拟充 100 送 10' }}</button>
                    <button class="btn btn-sm btn-soft" @click="issueMemberCode(m)">查看/发兑换码</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!members.length"><td colspan="5" class="empty-state">暂无会员记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">会员等级与储值套餐</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>等级</th><th>所需成长值</th><th>折扣</th><th>权益</th></tr></thead>
            <tbody>
              <tr v-for="lv in memberLevels" :key="lv.id">
                <td><strong>{{ lv.name }}</strong></td>
                <td class="mono">{{ lv.required_growth }}</td>
                <td class="mono">{{ lv.discount_rate }} 折</td>
                <td>{{ lv.perks_desc }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 7. 营销活动与分销 -->
    <div v-if="tab === 'marketing'" class="grid-2">
      <div class="card stack">
        <div class="card-title">8 类营销活动（优惠券/轮播图/积分商品/签到/邀请/满减/拼团/秒杀）</div>
        <div class="row">
          <select v-model="campForm.campaign_type" class="select" style="width: 150px">
            <option value="coupon">优惠券</option>
            <option value="banner">轮播图</option>
            <option value="points_item">积分商品</option>
            <option value="checkin">连续签到</option>
            <option value="invite">邀请有礼</option>
            <option value="full_reduction">满减活动</option>
            <option value="group_buying">拼团活动</option>
            <option value="flash_sale">秒杀活动</option>
          </select>
          <input v-model="campForm.title" class="input" style="flex: 1" placeholder="活动名称，如：周末满100减15" />
          <input v-if="campForm.campaign_type === 'points_item'" v-model.number="campForm.points_cost" type="number" min="1" class="input mono" style="width: 100px" placeholder="所需积分" />
          <input v-if="campForm.campaign_type === 'points_item'" v-model.number="campForm.stock" type="number" min="1" class="input mono" style="width: 90px" placeholder="库存" />
          <button class="btn btn-primary btn-sm" @click="createCampaign">新增活动</button>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>类型</th><th>活动名称</th><th>状态</th></tr></thead>
            <tbody>
              <tr v-for="c in campaigns" :key="c.id">
                <td><span class="badge badge-red">{{ c.campaign_type }}</span></td>
                <td>{{ c.title }}</td>
                <td><span class="badge badge-green">{{ c.enabled ? '进行中' : '停用' }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card stack">
        <div class="card-title">
          <span>分销配置与佣金冲回记录</span>
          <button class="btn btn-primary btn-sm" @click="saveDistConfig">保存分销设置</button>
        </div>
        <div class="row" style="flex-wrap: wrap; gap: 10px; background: var(--bg-subtle); padding: 10px; border-radius: 8px">
          <label style="font-size: 12px; display: flex; align-items: center; gap: 4px">
            <input type="checkbox" v-model="distCfg.enabled" /> 开启达人分销
          </label>
          <span class="field-hint">佣金比例(%)：</span>
          <input v-model.number="distCfg.commission_rate_pct" type="number" min="0" max="50" class="input mono" style="width: 75px" />
          <span class="field-hint">结算节点：</span>
          <select v-model="distCfg.settle_node" class="select" style="width: 120px">
            <option value="verified">核销后结算</option>
            <option value="paid">付款后结算</option>
          </select>
        </div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>关联订单号</th><th>推广人</th><th>佣金(元)</th><th>状态</th></tr></thead>
            <tbody>
              <tr v-for="cm in commissions" :key="cm.id">
                <td class="mono">{{ cm.order_no }}</td>
                <td>{{ cm.promoter_code }}</td>
                <td class="mono">¥{{ fenToYuan(cm.commission_fen) }}</td>
                <td><span class="badge" :class="['clawed_back', 'reversed', 'reversal'].includes(cm.status) ? 'badge-red' : 'badge-green'">{{ cm.status }}</span></td>
              </tr>
              <tr v-if="!commissions.length"><td colspan="4" class="empty-state">暂无分销佣金记录</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- 8. 团购视频、文案、POI 与一键发布 -->
    <div v-if="tab === 'content'" class="stack">
      <div class="grid-2">
        <div class="card stack">
          <div class="card-title">团购视频制作（中段素材必选，片头/片尾可选，按算力计费）</div>
          <div class="form-grid">
            <div class="form-field full"><label>任务名称</label><input v-model="videoForm.task_name" class="input" placeholder="如：双人餐团购推广片" /></div>
            <div class="form-field"><label>视频比例</label><select v-model="videoForm.aspect_ratio" class="select"><option value="9:16">9:16</option><option value="16:9">16:9</option></select></div>
            <div class="form-field"><label>生成条数</label><input v-model.number="videoForm.quantity" type="number" min="1" max="5" class="input mono" /></div>
            <div class="form-field full">
              <label>中间主体素材（必选，来自素材中心）</label>
              <div class="row" style="flex-wrap: wrap">
                <label v-for="a in videoAssets" :key="a.id" style="display:flex;gap:4px;font-weight:400;font-size:12px">
                  <input type="checkbox" :value="a.id" v-model="videoForm.middle_asset_ids" /> #{{ a.id }} {{ a.name }}
                </label>
                <span v-if="!videoAssets.length" class="field-hint">请先在素材中心上传视频，或去「视频生成(模板库)」「视频剪辑」生成成片</span>
              </div>
            </div>
            <div class="form-field full"><label>口播文案（每行一条）</label><textarea v-model="videoForm.scripts_text" class="textarea" rows="2"></textarea></div>
          </div>
          <button class="btn btn-primary btn-sm" @click="composeGroupBuyVideo">提交团购视频合成</button>
        </div>

        <div class="card stack">
          <div class="card-title">一键挂载团购套餐与门店 POI 发布</div>
          <div class="form-grid">
            <div class="form-field full"><label>发布标题</label><input v-model="gbPubForm.title" class="input" placeholder="如：周末必打卡双人手冲套餐限时68元" /></div>
            <div class="form-field">
              <label>选择视频素材</label>
              <select v-model.number="gbPubForm.asset_id" class="select">
                <option :value="0">请选择视频成片</option>
                <option v-for="a in videoAssets" :key="a.id" :value="a.id">#{{ a.id }} {{ a.name }}</option>
              </select>
            </div>
            <div class="form-field">
              <label>挂载门店 POI</label>
              <select v-model.number="gbPubForm.poi_id" class="select">
                <option v-for="p in pois" :key="p.id" :value="p.id">{{ p.poi_name }}</option>
              </select>
            </div>
            <div class="form-field full">
              <label>绑定团购套餐</label>
              <select v-model.number="gbPubForm.product_id" class="select">
                <option :value="0">仅挂门店 POI</option>
                <option v-for="pr in products" :key="pr.id" :value="pr.id">{{ pr.title }} (¥{{ fenToYuan(pr.price_fen) }})</option>
              </select>
            </div>
            <div class="form-field full"><label>视频配文</label><textarea v-model="gbPubForm.content" class="textarea" rows="2"></textarea></div>
          </div>
          <button class="btn btn-primary btn-sm" @click="submitGroupBuyPublishTask">提交团购挂载发布</button>
        </div>
      </div>

      <div class="grid-2">
        <div class="card stack">
          <div class="card-title">POI 挂载地址管理</div>
          <div class="row">
            <select v-model.number="poiForm.store_id" class="select" style="width: 150px">
              <option v-for="s in stores" :key="s.id" :value="s.id">{{ s.name }}</option>
            </select>
            <input v-model="poiForm.poi_name" class="input" style="flex: 1" placeholder="挂载门店名称" />
            <button class="btn btn-primary btn-sm" @click="createPoi">添加 POI</button>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>挂载名称</th><th>分类</th><th>地址</th></tr></thead>
              <tbody>
                <tr v-for="p in pois" :key="p.id">
                  <td><strong>{{ p.poi_name }}</strong></td>
                  <td>{{ p.category }}</td>
                  <td>{{ p.address }}</td>
                </tr>
                <tr v-if="!pois.length"><td colspan="3" class="empty-state">暂无 POI 挂载地址</td></tr>
              </tbody>
            </table>
          </div>
        </div>

        <div class="card stack">
          <div class="card-title">团购挂载发布记录（{{ publishTasks.length }} 条）</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>发布任务号</th><th>标题</th><th>状态</th><th>时间</th></tr></thead>
              <tbody>
                <tr v-for="pt in publishTasks" :key="pt.id">
                  <td class="mono">{{ pt.task_id }}</td>
                  <td><strong>{{ pt.title }}</strong></td>
                  <td><span class="badge badge-green">{{ pt.status }}</span></td>
                  <td class="mono">{{ String(pt.created_at || '').slice(0, 19).replace('T', ' ') }}</td>
                </tr>
                <tr v-if="!publishTasks.length"><td colspan="4" class="empty-state">暂无团购发布记录</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, makeIdempotencyKey } from '@/api/client'
import { pushToast, refreshMerchantSummary, session } from '@/store/session'

const router = useRouter()

const tab = ref<'overview' | 'stores' | 'products' | 'orders' | 'bookings' | 'members' | 'marketing' | 'content'>('overview')
const overview = ref<any>(null)
const stores = ref<any[]>([])
const verifiers = ref<any[]>([])
const dashboardStoreId = ref('')
const dashboardRows = ref<any[]>([])
const products = ref<any[]>([])
const orders = ref<any[]>([])
const ordersTotal = ref(0)
const orderPage = ref(1)
const orderRefundFilter = ref('')
const bookings = ref<any[]>([])
const members = ref<any[]>([])
const memberLevels = ref<any[]>([])
const campaigns = ref<any[]>([])
const commissions = ref<any[]>([])
const pois = ref<any[]>([])
const publishTasks = ref<any[]>([])
const assets = ref<any[]>([])
const distCfg = reactive<any>({ enabled: true, commission_rate_pct: 10, settle_node: 'verified' })
const gbPubForm = reactive({ title: '门店热销双人套餐推荐', asset_id: 0, poi_id: 0, product_id: 0, content: '到店扫码核销立享优惠，随时可退！' })

const videoAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type) === 'video'))

const storeForm = reactive({ name: '', phone: '', address: '', business_hours: '09:00-22:00', is_branch: false, enabled: true })
const verifierForm = reactive({ employee_name: '', phone: '', store_ids: [] as number[], enabled: true })
const prodForm = reactive({ title: '', content_desc: '', usage_rules: '全时段可用', stock: 100, valid_days: 30, applicable_store_ids: [] as number[], status: 'on_sale' })
const prodPriceYuan = ref('59.90')
const prodOrigYuan = ref('98.00')
const voucherVerify = reactive({ voucher_code: '', store_id: 0, count: 1 })
const verifyingVoucher = ref(false)
const bookingVerify = reactive({ booking_code: '', store_id: 0 })
const bookingFormCreate = reactive({ service_name: '', store_id: 0 })
const campForm = reactive({ campaign_type: 'full_reduction', title: '', enabled: true, points_cost: 50, stock: 20 })
const videoForm = reactive({ task_name: '团购套餐推广短片', aspect_ratio: '9:16', quantity: 1, middle_asset_ids: [] as number[], scripts_text: '双人套餐限时特惠，点击下方门店地址立即抢购！' })
const poiForm = reactive({ store_id: 0, poi_name: '', category: '美食/本地生活', poi_link: 'https://channels.weixin.qq.com/poi/demo', address: '' })

function fenToYuan(fen?: number) {
  return ((Number(fen || 0)) / 100).toFixed(2)
}

function storeName(id: number) {
  return stores.value.find((s) => s.id === id)?.name || `门店#${id}`
}

function openCustomerH5() {
  const mid = session.user?.merchant_id || session.merchantSummary?.merchant?.id || 1
  window.open(`/#/c/group-buy/${mid}`, '_blank')
}

async function loadDashboard() {
  const res = await api.get('/api/v1/merchant/group-buy/dashboard', { store_id: dashboardStoreId.value })
  dashboardRows.value = Array.isArray(res) ? res : res?.items || res?.stores || []
}

async function createStore() {
  if (!storeForm.name.trim()) return pushToast('请填写门店名称', 'warn')
  try {
    await api.post('/api/v1/merchant/group-buy/stores', storeForm)
    pushToast('门店已保存', 'success')
    storeForm.name = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '保存门店失败', 'error') }
}

async function createVerifier() {
  if (!verifierForm.employee_name.trim()) return pushToast('请填写核销员姓名', 'warn')
  try {
    await api.post('/api/v1/merchant/group-buy/verifiers', verifierForm)
    pushToast('核销员已添加', 'success')
    verifierForm.employee_name = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '添加核销员失败', 'error') }
}

async function createProduct() {
  try {
    await api.post('/api/v1/merchant/group-buy/products', {
      ...prodForm,
      price_fen: Math.round(Number(prodPriceYuan.value) * 100),
      original_price_fen: Math.round(Number(prodOrigYuan.value) * 100),
    })
    pushToast('团购套餐已上架', 'success')
    prodForm.title = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '上架失败', 'error') }
}

async function verifyVoucher() {
  if (!voucherVerify.voucher_code.trim() || verifyingVoucher.value) return
  verifyingVoucher.value = true
  try {
    await api.post('/api/v1/merchant/group-buy/verify/voucher', voucherVerify, { idempotencyKey: makeIdempotencyKey('gb_verify') })
    pushToast('团购券核销成功！', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '核销失败', 'error') } finally { verifyingVoucher.value = false }
}

async function refundOrder(orderNo: string) {
  if (!confirm(`确认对订单 ${orderNo} 办理全额退款并自动冲回推广佣金吗？`)) return
  try {
    await api.post(`/api/v1/merchant/group-buy/orders/${orderNo}/refund`, { reason: '商家后台确认退款' }, { idempotencyKey: makeIdempotencyKey('gb_refund') })
    pushToast('退款成功，实收统计已扣减且关联佣金已冲回', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '退款失败', 'error') }
}

async function createBookingForm() {
  if (!bookingFormCreate.service_name.trim()) return
  try {
    // 严格按北京时间（UTC+8）计算今天起未来 7 天
    const bjNow = Date.now() + 8 * 3600 * 1000
    const dynamicDates = Array.from({ length: 7 }, (_, i) => new Date(bjNow + i * 86400000).toISOString().slice(0, 10))
    await api.post('/api/v1/merchant/group-buy/booking-forms', {
      service_name: bookingFormCreate.service_name,
      store_id: bookingFormCreate.store_id,
      available_dates: dynamicDates,
      time_slots: [
        { slot: '10:00-12:00', capacity: 5, booked: 0 },
        { slot: '14:00-16:00', capacity: 5, booked: 0 },
      ],
      required_fields: ['customer_name', 'customer_phone'],
    })
    pushToast('预约项目已创建（已自动配置北京时间未来 7 天可约日期）', 'success')
    bookingFormCreate.service_name = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '创建失败', 'error') }
}

async function verifyBooking() {
  if (!bookingVerify.booking_code.trim()) return
  try {
    await api.post('/api/v1/merchant/group-buy/verify/booking', bookingVerify, { idempotencyKey: makeIdempotencyKey('gb_bk_verify') })
    pushToast('预约到店核销成功', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '核销失败', 'error') }
}

async function rescheduleBooking(b: any) {
  const newDate = prompt('请输入改期后的日期（YYYY-MM-DD）', '2027-01-02')
  const newSlot = prompt('请输入改期后的时段（如 14:00-16:00）', '14:00-16:00')
  if (!newDate || !newSlot) return
  try {
    await api.post(`/api/v1/merchant/group-buy/bookings/${b.booking_no}/reschedule`, { new_date: newDate, new_slot: newSlot })
    pushToast('预约已改期，原时段名额已自动释放', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '改期失败', 'error') }
}

const rechargingMemberId = ref<number | null>(null)

async function rechargeMember(m: any) {
  if (rechargingMemberId.value !== null) return
  rechargingMemberId.value = m.id
  try {
    await api.post(`/api/v1/merchant/group-buy/members/${m.id}/recharge`, { pay_fen: 10000, gift_fen: 1000, remark: '充100送10活动' }, { idempotencyKey: makeIdempotencyKey('gb_rech') })
    pushToast('会员储值已入账（含赠金分开记账）', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '储值失败', 'error') } finally { rechargingMemberId.value = null }
}

async function createCampaign() {
  if (!campForm.title.trim()) return
  try {
    const config_json = campForm.campaign_type === 'points_item'
      ? { points: Number(campForm.points_cost || 50), stock: Number(campForm.stock || 20) }
      : {}
    await api.post('/api/v1/merchant/group-buy/campaigns', {
      campaign_type: campForm.campaign_type,
      title: campForm.title,
      config_json,
    })
    pushToast('营销活动已创建', 'success')
    campForm.title = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '创建活动失败', 'error') }
}

async function composeGroupBuyVideo() {
  try {
    const scripts = videoForm.scripts_text.split('\n').map((s) => s.trim()).filter(Boolean)
    const res = await api.post('/api/v1/merchant/group-buy/videos/compose', {
      task_name: videoForm.task_name,
      middle_asset_ids: videoForm.middle_asset_ids,
      aspect_ratio: videoForm.aspect_ratio,
      quantity: videoForm.quantity,
      scripts,
    }, { idempotencyKey: makeIdempotencyKey('gb_vid') })
    pushToast(`团购视频任务已提交：${res.task_id || '已生成'}`, 'success')
    await refreshMerchantSummary()
  } catch (e: any) { pushToast(e.message || '团购视频合成失败', 'error') }
}

async function createPoi() {
  if (!poiForm.poi_name.trim()) return
  try {
    await api.post('/api/v1/merchant/group-buy/pois', poiForm)
    pushToast('POI 挂载地址已保存', 'success')
    poiForm.poi_name = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '保存 POI 失败', 'error') }
}

async function issueMemberCode(m: any) {
  try {
    const res = await api.post(`/api/v1/merchant/group-buy/members/${m.id}/issue-code`, {})
    alert(`会员 #${m.id}（${m.nickname}）积分兑换凭证：\n手机号：${m.phone}\n兑换码：${res.member_code}\n请发给老客本人用于小程序/H5 积分兑换。`)
  } catch (e: any) {
    pushToast(e.message || '获取兑换码失败', 'error')
  }
}

async function loadOrders() {
  const od = await api.get('/api/v1/merchant/group-buy/orders', {
    page: orderPage.value,
    page_size: 20,
    refund_status: orderRefundFilter.value || undefined,
  })
  orders.value = Array.isArray(od) ? od : od?.items || []
  ordersTotal.value = od?.total ?? orders.value.length
}

async function toggleProductStatus(p: any) {
  const nextStatus = p.status === 'on_sale' ? 'off_sale' : 'on_sale'
  try {
    await api.put(`/api/v1/merchant/group-buy/products/${p.id}`, { status: nextStatus })
    pushToast(nextStatus === 'on_sale' ? '套餐已重新上架' : '套餐已下架', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '修改状态失败', 'error') }
}

async function saveDistConfig() {
  try {
    const rate = distCfg.commission_rate_pct === '' || distCfg.commission_rate_pct === null || distCfg.commission_rate_pct === undefined
      ? 10
      : Number(distCfg.commission_rate_pct)
    await api.put('/api/v1/merchant/group-buy/distribution/config', {
      enabled: Boolean(distCfg.enabled),
      commission_rate_pct: rate,
      settle_node: distCfg.settle_node || 'verified',
    })
    pushToast('分销佣金配置已保存', 'success')
  } catch (e: any) { pushToast(e.message || '保存分销配置失败', 'error') }
}

async function submitGroupBuyPublishTask() {
  if (!gbPubForm.asset_id || !gbPubForm.poi_id) return pushToast('请选择视频素材与挂载 POI', 'warn')
  try {
    await api.post('/api/v1/merchant/group-buy/publish-tasks', {
      poi_id: gbPubForm.poi_id,
      product_id: gbPubForm.product_id || null,
      asset_id: gbPubForm.asset_id,
      title: gbPubForm.title,
      content: gbPubForm.content,
    }, { idempotencyKey: makeIdempotencyKey('gb_pub') })
    pushToast('团购挂载发布任务已提交成功', 'success')
    await loadAll()
  } catch (e: any) { pushToast(e.message || '发布失败', 'error') }
}

async function loadAll() {
  try {
    const [ov, st, vf, pr, od, bk, mb, lv, cp, cm, pi, ptRes, dcRes, asRes] = await Promise.all([
      api.get('/api/v1/merchant/group-buy/overview'),
      api.get('/api/v1/merchant/group-buy/stores'),
      api.get('/api/v1/merchant/group-buy/verifiers'),
      api.get('/api/v1/merchant/group-buy/products'),
      api.get('/api/v1/merchant/group-buy/orders', { page: orderPage.value, page_size: 20, refund_status: orderRefundFilter.value || undefined }),
      api.get('/api/v1/merchant/group-buy/bookings'),
      api.get('/api/v1/merchant/group-buy/members'),
      api.get('/api/v1/merchant/group-buy/member-levels'),
      api.get('/api/v1/merchant/group-buy/campaigns'),
      api.get('/api/v1/merchant/group-buy/distribution/commissions'),
      api.get('/api/v1/merchant/group-buy/pois'),
      api.get('/api/v1/merchant/group-buy/publish-tasks').catch(() => []),
      api.get('/api/v1/merchant/group-buy/distribution/config').catch(() => null),
      api.get('/api/v1/merchant/assets', { page_size: 100 }),
    ])
    overview.value = ov
    stores.value = Array.isArray(st) ? st : st?.items || []
    verifiers.value = Array.isArray(vf) ? vf : vf?.items || []
    products.value = Array.isArray(pr) ? pr : pr?.items || []
    orders.value = Array.isArray(od) ? od : od?.items || []
    ordersTotal.value = od?.total ?? orders.value.length
    bookings.value = Array.isArray(bk) ? bk : bk?.items || []
    members.value = Array.isArray(mb) ? mb : mb?.items || []
    memberLevels.value = Array.isArray(lv) ? lv : lv?.items || []
    campaigns.value = Array.isArray(cp) ? cp : cp?.items || []
    commissions.value = Array.isArray(cm) ? cm : cm?.items || []
    pois.value = Array.isArray(pi) ? pi : pi?.items || []
    publishTasks.value = Array.isArray(ptRes) ? ptRes : ptRes?.items || []
    if (dcRes) Object.assign(distCfg, dcRes)
    assets.value = Array.isArray(asRes) ? asRes : asRes?.items || []
    if (!gbPubForm.poi_id && pois.value[0]) gbPubForm.poi_id = pois.value[0].id
    if (!gbPubForm.product_id && products.value[0]) gbPubForm.product_id = products.value[0].id
    if (!gbPubForm.asset_id && videoAssets.value[0]) gbPubForm.asset_id = videoAssets.value[0].id
    if (!voucherVerify.store_id && stores.value[0]) voucherVerify.store_id = stores.value[0].id
    if (!bookingVerify.store_id && stores.value[0]) bookingVerify.store_id = stores.value[0].id
    if (!bookingFormCreate.store_id && stores.value[0]) bookingFormCreate.store_id = stores.value[0].id
    if (!poiForm.store_id && stores.value[0]) poiForm.store_id = stores.value[0].id
    await loadDashboard()
  } catch (e: any) {
    pushToast(e.message || '加载视频号团购失败', 'error')
  }
}

onMounted(loadAll)
</script>
