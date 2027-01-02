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
        <div class="card-title" ref="storeEditor">门店 / 分店管理</div>
        <div v-if="editingStoreId" class="editing-banner" role="status">正在编辑：{{ storeForm.name }} <button class="btn btn-sm" :disabled="savingStore" @click="resetStoreForm">取消编辑</button></div>
        <div class="form-grid">
          <div class="form-field"><label>门店名称</label><input v-model="storeForm.name" class="input" placeholder="如：拾光咖啡·万象城分店" /></div>
          <div class="form-field"><label>联系电话</label><input v-model="storeForm.phone" class="input" /></div>
          <div class="form-field full"><label>经营地址</label><input v-model="storeForm.address" class="input" /></div>
          <div class="form-field"><label for="store-lng">经度（GCJ-02）</label><input id="store-lng" v-model="storeForm.lng" type="number" min="-180" max="180" step="any" class="input" placeholder="例如 116.6312" /></div>
          <div class="form-field"><label for="store-lat">纬度（GCJ-02）</label><input id="store-lat" v-model="storeForm.lat" type="number" min="-90" max="90" step="any" class="input" placeholder="例如 40.3168" /></div>
          <div class="form-field full"><button class="btn" :disabled="resolvingStore || savingStore || !storeForm.address.trim()" @click="resolveStoreCoordinates">{{ resolvingStore ? '正在查询地址…' : '按地址智能解析经纬度' }}</button><span class="field-hint">输入完整省市街道地址；多个结果时请选择正确门店，再保存。</span><span v-if="coordinateTip" class="field-hint" role="status">{{ coordinateTip }}</span><button v-for="item in coordinateCandidates" :key="item.id || `${item.lng},${item.lat}`" class="btn btn-sm" @click="chooseStoreCoordinates(item)">{{ item.name }} · {{ item.district }} {{ item.address }}</button></div>
          <div class="form-field"><label>营业时间</label><input v-model="storeForm.business_hours" class="input" /></div>
          <div class="form-field"><label style="margin-top:22px;display:flex;gap:6px"><input type="checkbox" v-model="storeForm.is_branch" /> 设为分店</label></div>
        </div>
        <button class="btn btn-primary btn-sm" :disabled="savingStore || resolvingStore" @click="createStore">{{ savingStore ? '保存中…' : editingStoreId ? '保存门店修改' : '新增门店' }}</button>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>名称</th><th>地址</th><th>营业时间</th></tr></thead>
            <tbody>
              <tr v-for="s in stores" :key="s.id">
                <td><strong>{{ s.name }}</strong> <span v-if="s.is_branch" class="badge badge-blue">分店</span></td>
                <td>{{ s.address }}<div v-if="hasStoreCoordinates(s)" class="field-hint">已配坐标 · 可拉起手机地图导航</div><button v-else class="btn btn-sm" :disabled="savingStore || resolvingStore" @click="editStore(s); resolveStoreCoordinates()">未配坐标（点此一键补全）</button></td>
                <td class="mono">{{ s.business_hours }}<button class="btn btn-sm" :disabled="savingStore || resolvingStore" @click="editStore(s)">编辑门店</button></td>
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
        <div class="card-title" ref="productEditor"><span>{{ editingProductId ? '编辑团购套餐商品' : '新增团购套餐商品' }}</span><button v-if="editingProductId" class="btn btn-sm" :disabled="uploadingImages || savingProduct" @click="resetProductForm">取消编辑</button></div>
        <div v-if="editingProductId" class="editing-banner" role="status">正在编辑：{{ prodForm.title }}（保存后更新此商品）</div>
        <div class="form-grid">
          <h3 class="form-field full product-section">1. 基础信息</h3>
          <div class="form-field full"><label>套餐标题</label><input v-model="prodForm.title" class="input" placeholder="如：新店双人手冲套餐" /></div>
          <div class="form-field full"><label>套餐内容清单</label><input v-model="prodForm.content_desc" class="input" placeholder="美式/拿铁任选2杯 + 提拉米苏1份" /></div>
          <div class="form-field full"><label>使用限制</label><input v-model="prodForm.usage_rules" class="input" placeholder="周一至周日可用，节假日通用，免预约" /></div>
          <h3 class="form-field full product-section">2. 价格与库存</h3>
          <div class="form-field"><label>团购价（元）</label><input v-model="prodPriceYuan" class="input mono" /></div>
          <div class="form-field"><label>门市原价（元）</label><input v-model="prodOrigYuan" class="input mono" /></div>
          <div class="form-field"><label>库存份数</label><input v-model.number="prodForm.stock" type="number" class="input mono" /></div>
          <div class="form-field"><label>有效天数</label><input v-model.number="prodForm.valid_days" type="number" class="input mono" /></div>
          <h3 class="form-field full product-section">3. 商品图片</h3>
          <div class="form-field full">
            <label for="product-cover">商品主图上传</label>
            <input id="product-cover" ref="coverInput" hidden type="file" accept="image/png,image/jpeg,image/webp,image/gif" :disabled="uploadingImages || savingProduct" @change="uploadProductImages($event, 'cover')" />
            <div class="cover-upload" @dragover.prevent @drop.prevent="dropProductImages($event, 'cover')">
              <button class="upload-drop cover-drop" :disabled="uploadingImages || savingProduct" @click="coverInput?.click()">
                <img v-if="prodForm.cover_image_url" :src="prodForm.cover_image_url" alt="商品主图预览，点击更换" />
                <span v-else>+ 点击或拖拽上传商品主图（建议 4:3）<small>支持 JPG、PNG、WebP、GIF</small></span>
              </button>
              <div v-if="prodForm.cover_image_url" class="row" style="margin-top: 8px"><button class="btn" :disabled="uploadingImages || savingProduct" @click="coverInput?.click()">更换</button><button class="btn" :disabled="uploadingImages || savingProduct" @click="prodForm.cover_image_url = ''">删除</button></div>
            </div>
          </div>
          <div class="form-field full">
            <label for="product-details">详情图多图上传</label>
            <input id="product-details" ref="detailInput" hidden type="file" accept="image/png,image/jpeg,image/webp,image/gif" multiple :disabled="uploadingImages || savingProduct" @change="uploadProductImages($event, 'detail')" />
            <div class="product-image-grid" @dragover.prevent @drop.prevent="dropProductImages($event, 'detail')">
              <div v-for="(url, index) in prodForm.detail_images" :key="`${url}-${index}`" class="product-image-item detail-tile">
                <img :src="url" :alt="`详情图 ${index + 1}`" />
                <button class="image-remove" :aria-label="`删除第 ${index + 1} 张详情图`" :disabled="uploadingImages || savingProduct" @click="prodForm.detail_images.splice(index, 1)">×</button>
              </div>
              <button class="upload-drop detail-add" :disabled="uploadingImages || savingProduct" @click="detailInput?.click()">+ 添加详情图<small>支持多张拖拽</small></button>
            </div>
            <span v-if="uploadingImages" class="field-hint" role="status">图片上传中，已完成 {{ uploadedCount }} 张，请稍候…</span>
          </div>
          <div class="form-field full"><button class="btn" @click="showImagePicker = true">从素材中心选择</button><span class="field-hint">先放清晰主图，再按顺序添加套餐内容、环境或使用说明。</span></div>
          <h3 class="form-field full product-section">4. 适用门店</h3>
          <Teleport to="body"><div v-if="showImagePicker" class="modal-mask" role="dialog" aria-modal="true" aria-label="从素材中心选择图片" @click.self="showImagePicker = false" @keydown.esc="showImagePicker = false"><div class="modal-box" style="width: min(760px, 94vw)">
            <div class="modal-header"><h3>从素材中心选择图片</h3><button class="btn" @click="showImagePicker = false">完成选择</button></div>
            <div class="product-image-grid">
              <div v-for="asset in imageAssets" :key="asset.id" class="product-image-item">
                <img :src="asset.url" :alt="asset.name" loading="lazy" />
                <span class="field-hint">{{ asset.name }}</span>
                <button class="btn btn-sm" :disabled="uploadingImages || savingProduct" @click="chooseProductImage(asset.url, 'cover')">设为主图</button>
                <button class="btn btn-sm" :disabled="uploadingImages || savingProduct || prodForm.detail_images.includes(asset.url)" @click="chooseProductImage(asset.url, 'detail')">追加详情图</button>
              </div>
            </div>
            <p v-if="!imageAssets.length" class="field-hint">素材中心暂无图片，可在上方直接上传。</p>
            <button class="btn btn-sm" :disabled="loadingImageAssets" @click="loadImageAssets()">{{ loadingImageAssets ? '加载中…' : '刷新图片素材' }}</button>
            <button v-if="hasMoreImageAssets" class="btn btn-sm" :disabled="loadingImageAssets" @click="loadImageAssets(true)">加载更多</button>
          </div></div></Teleport>
          <div class="form-field full">
            <label>适用门店（限定门店不跨店核销）</label>
            <div class="row">
              <label v-for="s in stores" :key="s.id" style="display:flex;gap:4px;font-weight:400">
                <input type="checkbox" :value="s.id" v-model="prodForm.applicable_store_ids" /> {{ s.name }}
              </label>
            </div>
          </div>
        </div>
        <button class="btn btn-primary" style="min-height: 48px" :disabled="uploadingImages || savingProduct" @click="createProduct">{{ savingProduct ? '保存中…' : editingProductId ? '保存商品修改' : '上架团购套餐' }}</button>
      </div>

      <div class="card stack">
        <div class="card-title">在售套餐列表（支持一键上下架与查看 AI 详情图绑定状态）</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>套餐</th><th>团购价</th><th>库存</th><th>详情图</th><th>状态 / 操作</th></tr></thead>
            <tbody>
              <tr v-for="p in products" :key="p.id">
                <td><img v-if="p.cover_image_url" :src="p.cover_image_url" :alt="p.title" class="product-cover-thumb" loading="lazy" /><strong>{{ p.title }}</strong><div class="field-hint">{{ p.content_desc }}</div></td>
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
                    <button class="btn btn-sm" :disabled="uploadingImages || savingProduct" @click="editProduct(p)">编辑商品</button>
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
          <input id="voucher-verify-code" v-model="voucherVerify.voucher_code" class="input mono" style="width: 240px" placeholder="输入或扫码团购券码" />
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
                    <button v-if="o.pay_status === 'paid' && o.refund_status === 'none' && o.used_count < o.quantity" class="btn btn-sm" :disabled="verifyingVoucher" @click="fillVoucher(o)">一键填入核销码</button>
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
            <input id="booking-verify-code" v-model="bookingVerify.booking_code" class="input mono" style="flex: 1" placeholder="输入预约码" />
            <select v-model.number="bookingVerify.store_id" class="select" style="width: 180px">
              <option v-for="s in stores" :key="s.id" :value="s.id">{{ s.name }}</option>
            </select>
            <button class="btn btn-primary btn-sm" :disabled="verifyingBooking" @click="verifyBooking">{{ verifyingBooking ? '核销中…' : '核销预约' }}</button>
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
                    <button v-if="b.status === 'booked'" class="btn btn-sm" :disabled="verifyingBooking" @click="fillBooking(b)">一键填入核销码</button>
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

    <!-- 8. 内容发布、POI 挂载地址（对标图 4 / 图 5）与视频链接挂载 -->
    <div v-if="tab === 'content'" class="stack">
      <!-- 顶部子导航：POI 挂载地址 / 视频挂载发布 / 团购视频合成 -->
      <div class="row" style="gap: 8px; flex-wrap: wrap">
        <button class="btn btn-sm" :class="contentSubTab === 'poi' ? 'btn-primary' : ''" @click="contentSubTab = 'poi'">📍 POI 挂载地址与分类</button>
        <button class="btn btn-sm" :class="contentSubTab === 'mount' ? 'btn-primary' : ''" @click="contentSubTab = 'mount'">🚀 视频号挂 POI / 填视频链接发布</button>
        <button class="btn btn-sm" :class="contentSubTab === 'compose' ? 'btn-primary' : ''" @click="contentSubTab = 'compose'">🎬 团购视频合成</button>
      </div>

      <!-- A. POI 挂载地址与挂载分类（严格对标图 4 & 图 5） -->
      <div v-if="contentSubTab === 'poi'" class="stack">
        <div class="row" style="gap: 14px; border-bottom: 1px solid var(--border-color); padding-bottom: 8px">
          <button class="tab-btn" :class="{ active: poiViewMode === 'list' }" @click="poiViewMode = 'list'">POI 挂载地址</button>
          <button class="tab-btn" :class="{ active: poiViewMode === 'categories' }" @click="poiViewMode = 'categories'">挂载分类（{{ poiCategories.length }}）</button>
        </div>

        <template v-if="poiViewMode === 'list'">
          <!-- 图 4 顶部 4 张统计卡 -->
          <div class="grid-4">
            <div class="stat-card" style="background: #f0fdf4">
              <div class="stat-label">记录总数</div>
              <div class="stat-value mono" style="color: #16a34a">{{ poiSummary.total }}</div>
            </div>
            <div class="stat-card" style="background: #ecfdf5">
              <div class="stat-label">已启用</div>
              <div class="stat-value mono" style="color: #059669">{{ poiSummary.enabled }}</div>
            </div>
            <div class="stat-card" style="background: #fffbeb">
              <div class="stat-label">已停用</div>
              <div class="stat-value mono" style="color: #d97706">{{ poiSummary.disabled }}</div>
            </div>
            <div class="stat-card" style="background: #f5f3ff">
              <div class="stat-label">今日更新</div>
              <div class="stat-value mono" style="color: #7c3aed">{{ poiSummary.updated_today }}</div>
            </div>
          </div>

          <div class="card stack">
            <div class="row" style="justify-content: space-between; flex-wrap: wrap; gap: 8px">
              <strong>POI 挂载地址 共 {{ pois.length }} 项</strong>
              <div class="row" style="gap: 8px">
                <button class="btn btn-sm" @click="loadPois">刷新</button>
                <button class="btn btn-sm" @click="exportPoisCsv">导出 CSV</button>
                <button class="btn btn-primary btn-sm" @click="openPoiDrawer()">+ 新增</button>
              </div>
            </div>

            <div class="row" style="gap: 8px; flex-wrap: wrap">
              <input v-model="poiFilter.keyword" class="input" style="width: 220px" placeholder="搜索名称、挂载链接或说明" @keyup.enter="loadPois" />
              <select v-model="poiFilter.enabled" class="select" style="width: 130px" @change="loadPois">
                <option value="">全部状态</option>
                <option value="true">已启用</option>
                <option value="false">已停用</option>
              </select>
              <select v-model="poiFilter.category" class="select" style="width: 150px" @change="loadPois">
                <option value="">全部挂载分类</option>
                <option v-for="c in poiCategories" :key="c.id" :value="c.name">{{ c.name }}</option>
              </select>
              <button class="btn btn-sm" @click="loadPois">筛选</button>
              <button class="btn btn-sm" @click="resetPoiFilter">重置</button>
            </div>

            <div class="table-wrap">
              <table class="data-table">
                <thead>
                  <tr><th>挂载名称</th><th>挂载分类</th><th>挂载链接（POI / 小程序路径）</th><th>说明</th><th>状态</th><th>更新时间</th><th>操作</th></tr>
                </thead>
                <tbody>
                  <tr v-for="p in pois" :key="p.id">
                    <td>
                      <strong>{{ p.poi_name }}</strong>
                      <div class="field-hint">{{ p.address || '' }}</div>
                    </td>
                    <td><span class="badge badge-blue">{{ p.category || '默认分类' }}</span></td>
                    <td class="mono" style="max-width: 260px; word-break: break-all; font-size: 12px">
                      <div>{{ p.poi_link }}</div>
                      <div v-if="p.miniapp_path" class="field-hint">小程序路径：{{ p.miniapp_path }}</div>
                    </td>
                    <td class="field-hint" style="max-width: 180px">{{ p.description || p.remark || '-' }}</td>
                    <td>
                      <span class="badge" :class="p.enabled !== false ? 'badge-green' : 'badge-gray'">
                        {{ p.enabled !== false ? '已启用' : '已停用' }}
                      </span>
                    </td>
                    <td class="mono field-hint">{{ String(p.updated_at || p.created_at || '').slice(0, 16).replace('T', ' ') }}</td>
                    <td>
                      <div class="row" style="gap: 6px">
                        <button class="btn btn-sm" @click="openPoiDrawer(p)">编辑</button>
                        <button class="btn btn-sm" @click="togglePoiEnabled(p)">{{ p.enabled !== false ? '停用' : '启用' }}</button>
                        <button class="btn btn-sm btn-soft" @click="deletePoi(p.id)">删除</button>
                      </div>
                    </td>
                  </tr>
                  <tr v-if="!pois.length"><td colspan="7" class="empty-state">暂无 POI 挂载地址，点击右上角「+ 新增」创建门店位置或小程序挂载链接</td></tr>
                </tbody>
              </table>
            </div>
          </div>
        </template>

        <!-- 挂载分类管理 -->
        <div v-else class="card stack">
          <div class="row" style="gap: 8px">
            <input v-model="newPoiCatName" class="input" style="width: 260px" placeholder="输入新挂载分类名，如：门店定位 / 爆款商品页 / 活动专题" />
            <button class="btn btn-primary btn-sm" @click="createPoiCategory">新增挂载分类</button>
          </div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>分类名称</th><th>排序</th><th>状态</th><th>操作</th></tr></thead>
              <tbody>
                <tr v-for="c in poiCategories" :key="c.id">
                  <td><strong>{{ c.name }}</strong></td>
                  <td class="mono">{{ c.sort_order ?? 0 }}</td>
                  <td><span class="badge badge-green">{{ c.enabled !== false ? '启用' : '停用' }}</span></td>
                  <td><button class="btn btn-sm btn-soft" @click="deletePoiCategory(c.id)">删除</button></td>
                </tr>
                <tr v-if="!poiCategories.length"><td colspan="4" class="empty-state">暂无挂载分类</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- B. 视频号挂载 POI & 填写已发布视频号视频链接 -->
      <div v-if="contentSubTab === 'mount'" class="grid-2">
        <div class="card stack">
          <div class="card-title">微信视频号挂载 POI 与小程序团购商品</div>
          <div class="alert alert-info" style="margin: 0">
            视频号团购的核心转化路径：商家发视频号视频时，在左下角挂载<strong>门店地址（POI）</strong>或<strong>本店小程序团购商品链接</strong>，观众点击直达小程序下单核销。支持选择平台内生成的视频，或直接填入<strong>已发布视频号的视频链接</strong>完成挂载登记。
          </div>

          <div class="row" style="gap: 8px">
            <label class="mount-mode" :class="{ active: gbPubForm.mount_mode === 'external_video_link' }">
              <input type="radio" value="external_video_link" v-model="gbPubForm.mount_mode" />
              <span>方式 1：填写已发布微信视频号视频链接（挂 POI / 小程序）</span>
            </label>
            <label class="mount-mode" :class="{ active: gbPubForm.mount_mode === 'platform_video' }">
              <input type="radio" value="platform_video" v-model="gbPubForm.mount_mode" />
              <span>方式 2：选择平台内生成的视频素材发布挂载</span>
            </label>
          </div>

          <div class="form-grid">
            <div class="form-field full">
              <label>视频标题</label>
              <input v-model="gbPubForm.title" class="input" placeholder="如：周末必打卡双人手冲套餐限时68元" />
            </div>

            <div class="form-field full" v-if="gbPubForm.mount_mode === 'external_video_link'">
              <label>微信视频号视频链接（必填）</label>
              <input v-model="gbPubForm.video_url" class="input mono" placeholder="粘贴微信视频号视频链接（https://channels.weixin.qq.com/... 或分享链接）" />
            </div>
            <div class="form-field full" v-else>
              <label>选择平台视频素材</label>
              <select v-model.number="gbPubForm.asset_id" class="select">
                <option :value="0">请选择视频成片</option>
                <option v-for="a in videoAssets" :key="a.id" :value="a.id">#{{ a.id }} {{ a.name }}</option>
              </select>
            </div>

            <div class="form-field">
              <label>挂载地址（POI / 小程序链接）</label>
              <select v-model.number="gbPubForm.poi_id" class="select">
                <option :value="0">请选择已启用的挂载 POI</option>
                <option v-for="p in allEnabledPois" :key="p.id" :value="p.id">{{ p.poi_name }} ({{ p.category || 'POI' }})</option>
              </select>
            </div>
            <div class="form-field">
              <label>挂载团购商品（直达小程序该商品）</label>
              <select v-model.number="gbPubForm.product_id" class="select">
                <option :value="0">仅挂门店 POI / 小程序首页</option>
                <option v-for="pr in products.filter((x: any) => x.status === 'on_sale')" :key="pr.id" :value="pr.id">
                  {{ pr.title }} (¥{{ fenToYuan(pr.price_fen) }})
                </option>
              </select>
            </div>
            <div class="form-field full"><label>视频配文 / 引导语</label><textarea v-model="gbPubForm.content" class="textarea" rows="2"></textarea></div>
          </div>
          <button class="btn btn-primary" @click="submitGroupBuyPublishTask">确认提交视频号 POI 挂载</button>
        </div>

        <div class="card stack">
          <div class="card-title">视频号 POI 挂载与发布记录（{{ publishTasks.length }} 条）</div>
          <div class="table-wrap">
            <table class="data-table">
              <thead><tr><th>挂载方式 / 标题</th><th>视频链接 / 素材</th><th>状态</th><th>时间</th></tr></thead>
              <tbody>
                <tr v-for="pt in publishTasks" :key="pt.id">
                  <td>
                    <span class="badge" :class="pt.mount_mode === 'external_video_link' ? 'badge-blue' : 'badge-red'">
                      {{ pt.mount_mode === 'external_video_link' ? '视频号链接挂载' : '平台成片发布' }}
                    </span>
                    <div style="font-weight: 700; margin-top: 2px">{{ pt.title }}</div>
                  </td>
                  <td class="mono field-hint" style="max-width: 200px; word-break: break-all">
                    {{ pt.video_url || (pt.asset_id ? `视频素材 #${pt.asset_id}` : '-') }}
                  </td>
                  <td><span class="badge badge-green">{{ pt.status }}</span></td>
                  <td class="mono field-hint">{{ String(pt.created_at || '').slice(5, 16).replace('T', ' ') }}</td>
                </tr>
                <tr v-if="!publishTasks.length"><td colspan="4" class="empty-state">暂无视频号挂载发布记录</td></tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- C. 团购视频合成 -->
      <div v-if="contentSubTab === 'compose'" class="card stack">
        <div class="card-title">团购视频合成（中段素材必选，片头/片尾可选，按算力计费）</div>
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
              <span v-if="!videoAssets.length" class="field-hint">请先在素材中心上传视频，或去「视频生成」「视频矩阵」生成成片</span>
            </div>
          </div>
          <div class="form-field full"><label>口播文案（每行一条）</label><textarea v-model="videoForm.scripts_text" class="textarea" rows="2"></textarea></div>
        </div>
        <button class="btn btn-primary btn-sm" @click="composeGroupBuyVideo">提交团购视频合成</button>
      </div>

      <!-- 图 5 右侧抽屉：新增 / 编辑 · POI 挂载地址 -->
      <div v-if="showPoiDrawer" class="drawer-mask" @click.self="showPoiDrawer = false">
        <div class="drawer-box">
          <div class="modal-header">
            <h3>{{ editingPoiId ? '编辑 · POI 挂载地址' : '新增 · POI 挂载地址' }}</h3>
            <button class="btn btn-sm" @click="showPoiDrawer = false">关闭</button>
          </div>
          <div class="stack" style="gap: 12px; padding: 12px 0; overflow-y: auto; flex: 1">
            <div class="card-title" style="font-size: 13px">📍 基本资料</div>
            <div class="form-grid">
              <div class="form-field">
                <label>* 挂载名称</label>
                <input v-model="poiForm.poi_name" class="input" placeholder="如：拾光咖啡南街店 · 双人餐入口" />
              </div>
              <div class="form-field">
                <label>* 挂载分类</label>
                <select v-model="poiForm.category_id" class="select" @change="syncPoiCategoryName">
                  <option :value="null">默认分类（不绑定分类项）</option>
                  <option v-for="c in poiCategories" :key="c.id" :value="c.id">{{ c.name }}</option>
                </select>
              </div>
              <div class="form-field">
                <label>关联门店</label>
                <select v-model.number="poiForm.store_id" class="select">
                  <option v-for="s in stores" :key="s.id" :value="s.id">{{ s.name }}</option>
                </select>
              </div>
              <div class="form-field">
                <label>快捷填入本店小程序商品链接</label>
                <select class="select" @change="fillPoiMiniappLink(($event.target as HTMLSelectElement).value)">
                  <option value="">选择商品自动生成小程序路径</option>
                  <option value="home">本店小程序首页 (pages/index/index)</option>
                  <option value="menu">本店点单选购页 (pages/menu/menu)</option>
                  <option v-for="pr in products" :key="pr.id" :value="String(pr.id)">商品页：{{ pr.title }}</option>
                </select>
              </div>
              <div class="form-field full">
                <label>* 挂载链接（填写平台提供的 POI 或小程序挂载链接）</label>
                <input v-model="poiForm.poi_link" class="input mono" placeholder="如：pages/product/product?id=1 或 https://map.qq.com/..." />
              </div>
              <div class="form-field full">
                <label>对应小程序跳转路径（选填）</label>
                <input v-model="poiForm.miniapp_path" class="input mono" placeholder="如：pages/product/product?id=1" />
              </div>
            </div>

            <div class="card-title" style="font-size: 13px">🖼️ 图片与展示</div>
            <div class="form-grid">
              <div class="form-field full">
                <label>展示封面图 URL（选填）</label>
                <input v-model="poiForm.cover_image_url" class="input mono" placeholder="https://... 或 /media/..." />
              </div>
              <div class="form-field full">
                <label>说明</label>
                <textarea v-model="poiForm.description" class="textarea" rows="2" placeholder="填写该挂载点用于哪些视频推广或活动说明"></textarea>
              </div>
              <div class="form-field full">
                <label>备注</label>
                <textarea v-model="poiForm.remark" class="textarea" rows="2" placeholder="内部备注信息"></textarea>
              </div>
              <div class="form-field">
                <label>排序（数字越小越靠前）</label>
                <input v-model.number="poiForm.sort_order" type="number" class="input mono" />
              </div>
              <div class="form-field">
                <label>启用状态</label>
                <label class="row" style="gap: 6px; padding-top: 8px; font-weight: 400">
                  <input type="checkbox" v-model="poiForm.enabled" /> 启用此挂载地址
                </label>
              </div>
            </div>
          </div>
          <div class="modal-footer">
            <button class="btn" @click="showPoiDrawer = false">取消</button>
            <button class="btn btn-primary" @click="savePoi">{{ editingPoiId ? '保存修改' : '确认新增 POI' }}</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { hasStoreCoordinates } from '@/utils/storeNavigation'
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, getStoredToken, makeIdempotencyKey } from '@/api/client'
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
const gbPubForm = reactive<any>({
  mount_mode: 'external_video_link',
  video_url: '',
  title: '门店热销双人套餐推荐',
  asset_id: 0,
  poi_id: 0,
  product_id: 0,
  content: '到店扫码核销立享优惠，随时可退！',
})

const videoAssets = computed(() => assets.value.filter((a) => (a.asset_type || a.file_type) === 'video'))

const emptyStore = () => ({ name: '', phone: '', address: '', business_hours: '09:00-22:00', is_branch: false, enabled: true, lng: '' as string | number, lat: '' as string | number })
const storeForm = reactive(emptyStore())
const editingStoreId = ref<number | null>(null), savingStore = ref(false), resolvingStore = ref(false)
const storeEditor = ref<HTMLElement | null>(null)
const coordinateCandidates = ref<any[]>([]), coordinateTip = ref('')
let coordinateRequest = 0
function resetStoreForm() { coordinateRequest++; editingStoreId.value = null; Object.assign(storeForm, emptyStore()); coordinateCandidates.value = []; coordinateTip.value = ''; resolvingStore.value = false }
function editStore(store: any) {
  if (savingStore.value) return
  coordinateRequest++; resolvingStore.value = false; editingStoreId.value = store.id
  for (const key of Object.keys(emptyStore())) (storeForm as any)[key] = store[key] ?? (emptyStore() as any)[key]
  coordinateCandidates.value = []; coordinateTip.value = ''
  storeEditor.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
function chooseStoreCoordinates(item: any) {
  if (!hasStoreCoordinates(item)) return pushToast('该地点没有有效坐标，请换一个地点', 'warn')
  storeForm.lng = item.lng; storeForm.lat = item.lat; coordinateCandidates.value = []
  coordinateTip.value = '坐标已填入，请确认门店地址后保存。'
}
async function resolveStoreCoordinates() {
  if (resolvingStore.value || savingStore.value) return
  const keyword = storeForm.address.trim()
  if (!keyword) return pushToast('请先填写门店完整地址', 'warn')
  const request = ++coordinateRequest
  resolvingStore.value = true; coordinateCandidates.value = []; coordinateTip.value = ''
  try {
    const result = await api.get('/api/v1/merchant/map-leads/suggest', { keyword })
    if (request !== coordinateRequest || keyword !== storeForm.address.trim()) return
    if (result.mode === 'demo') { coordinateTip.value = '当前为模拟地图数据，不能用于真实到店导航。请在地图获客配置真实高德服务，或手动填写坐标。'; return }
    const items = (result.items || []).filter(hasStoreCoordinates)
    if (items.length === 1) chooseStoreCoordinates(items[0])
    else { coordinateCandidates.value = items; coordinateTip.value = items.length ? '找到多个地点，请选择地址完全匹配的门店。' : '未查到坐标，请补充省、市、街道和门牌号重试。' }
  } catch (e: any) { coordinateTip.value = e.message || '地址解析失败，请重试或手动填写经纬度'; pushToast(coordinateTip.value, 'error') }
  finally { if (request === coordinateRequest) resolvingStore.value = false }
}
const verifierForm = reactive({ employee_name: '', phone: '', store_ids: [] as number[], enabled: true })
const emptyProduct = () => ({ title: '', content_desc: '', usage_rules: '全时段可用', stock: 100, valid_days: 30, applicable_store_ids: [] as number[], status: 'on_sale', cover_image_url: '', detail_images: [] as string[] })
const prodForm = reactive(emptyProduct())
const coverInput = ref<HTMLInputElement | null>(null)
const detailInput = ref<HTMLInputElement | null>(null)
const showImagePicker = ref(false)
const editingProductId = ref<number | null>(null)
const savingProduct = ref(false)
const uploadingImages = ref(false)
const uploadedCount = ref(0)
const productEditor = ref<HTMLElement | null>(null)
const imageLibrary = ref<any[]>([])
const imageAssets = computed(() => imageLibrary.value.filter((a) => a.url))
const loadingImageAssets = ref(false)
const hasMoreImageAssets = ref(false)
let imageAssetPage = 1
const prodPriceYuan = ref('59.90')
const prodOrigYuan = ref('98.00')
const voucherVerify = reactive({ voucher_code: '', store_id: 0, count: 1 })
const verifyingVoucher = ref(false)
const verifyingBooking = ref(false)
const bookingVerify = reactive({ booking_code: '', store_id: 0 })
const bookingFormCreate = reactive({ service_name: '', store_id: 0 })
const campForm = reactive({ campaign_type: 'full_reduction', title: '', enabled: true, points_cost: 50, stock: 20 })
const videoForm = reactive({ task_name: '团购套餐推广短片', aspect_ratio: '9:16', quantity: 1, middle_asset_ids: [] as number[], scripts_text: '双人套餐限时特惠，点击下方门店地址立即抢购！' })
const poiForm = reactive<any>({
  store_id: 0,
  poi_name: '',
  category_id: null as number | null,
  category: '门店定位',
  poi_link: '',
  miniapp_path: '',
  address: '',
  cover_image_url: '',
  description: '',
  remark: '',
  sort_order: 0,
  enabled: true,
  product_id: null,
})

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
  if (savingStore.value || resolvingStore.value) return
  if (!storeForm.name.trim()) return pushToast('请填写门店名称', 'warn')
  const hasAny = String(storeForm.lng).trim() !== '' || String(storeForm.lat).trim() !== ''
  if (hasAny && !hasStoreCoordinates(storeForm)) return pushToast('请同时填写合法经度（-180～180）和纬度（-90～90）', 'warn')
  savingStore.value = true
  try {
    const payload = { ...storeForm, lng: hasAny ? Number(storeForm.lng) : null, lat: hasAny ? Number(storeForm.lat) : null }
    if (editingStoreId.value) await api.put(`/api/v1/merchant/group-buy/stores/${editingStoreId.value}`, payload)
    else await api.post('/api/v1/merchant/group-buy/stores', payload)
    pushToast('门店已保存', 'success'); resetStoreForm()
    await loadAll()
  } catch (e: any) { pushToast(e.message || '保存门店失败', 'error') }
  finally { savingStore.value = false }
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
  if (savingProduct.value || uploadingImages.value) return
  if (!prodForm.title.trim()) return pushToast('请填写套餐标题', 'warn')
  savingProduct.value = true
  try {
    const payload = {
      ...prodForm,
      detail_images: [...prodForm.detail_images],
      applicable_store_ids: [...prodForm.applicable_store_ids],
      price_fen: Math.round(Number(prodPriceYuan.value) * 100),
      original_price_fen: Math.round(Number(prodOrigYuan.value) * 100),
    }
    if (editingProductId.value) await api.put(`/api/v1/merchant/group-buy/products/${editingProductId.value}`, payload)
    else await api.post('/api/v1/merchant/group-buy/products', payload)
    pushToast(editingProductId.value ? '商品修改已保存' : '团购套餐已上架', 'success')
    resetProductForm()
    await loadAll()
  } catch (e: any) { pushToast(e.message || '保存商品失败', 'error') }
  finally { savingProduct.value = false }
}

function resetProductForm() {
  editingProductId.value = null
  Object.assign(prodForm, emptyProduct())
  prodPriceYuan.value = '59.90'
  prodOrigYuan.value = '98.00'
}

function editProduct(product: any) {
  if (uploadingImages.value || savingProduct.value) return
  editingProductId.value = product.id
  const defaults = emptyProduct()
  for (const key of Object.keys(defaults) as Array<keyof typeof defaults>) {
    (prodForm as any)[key] = product[key] ?? defaults[key]
  }
  prodForm.detail_images = [...(product.detail_images || [])]
  prodForm.applicable_store_ids = [...(product.applicable_store_ids || [])]
  prodPriceYuan.value = fenToYuan(product.price_fen)
  prodOrigYuan.value = fenToYuan(product.original_price_fen)
  productEditor.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

function chooseProductImage(url: string, target: 'cover' | 'detail') {
  if (target === 'cover') prodForm.cover_image_url = url
  else if (!prodForm.detail_images.includes(url)) prodForm.detail_images.push(url)
}

async function loadImageAssets(append = false) {
  if (loadingImageAssets.value) return
  loadingImageAssets.value = true
  const page = append ? imageAssetPage + 1 : 1
  try {
    const res = await api.get('/api/v1/merchant/assets', { media_type: 'image', page, page_size: 40 })
    const items = Array.isArray(res) ? res : res?.items || []
    imageLibrary.value = append ? [...imageLibrary.value, ...items] : items
    imageAssetPage = page
    hasMoreImageAssets.value = res?.total != null ? page * 40 < res.total : items.length === 40
  } catch (e: any) { pushToast(e.message || '加载图片素材失败', 'error') }
  finally { loadingImageAssets.value = false }
}

async function uploadProductImages(event: Event, target: 'cover' | 'detail') {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || [])
  await uploadImageFiles(files, target)
  input.value = ''
}

async function dropProductImages(event: DragEvent, target: 'cover' | 'detail') {
  await uploadImageFiles(Array.from(event.dataTransfer?.files || []), target)
}

async function uploadImageFiles(files: File[], target: 'cover' | 'detail') {
  if (!files.length || uploadingImages.value || savingProduct.value) return
  uploadingImages.value = true
  uploadedCount.value = 0
  try {
    for (const file of target === 'cover' ? files.slice(0, 1) : files) {
      try {
        if (!/\.(png|jpe?g|webp|gif)$/i.test(file.name) || (file.type && !/^image\/(png|jpeg|webp|gif)$/.test(file.type))) throw new Error('请选择 PNG、JPG、WebP 或 GIF 图片')
        const plan = await api.post('/api/v1/merchant/assets/presign', { filename: file.name, media_type: 'image', size_bytes: file.size })
        const data = new FormData()
        data.append('file', file)
        data.append('media_type', 'image')
        const uploaded = await api.post(plan.upload_url, data, { isFormData: true })
        const asset = await api.post('/api/v1/merchant/assets/confirm', { asset_id: uploaded.id })
        if (!asset.url) throw new Error('上传确认未返回图片地址')
        chooseProductImage(asset.url, target)
        uploadedCount.value++
      } catch (e: any) { pushToast(`${file.name}：${e.message || '上传失败，请重试'}`, 'error') }
    }
    if (uploadedCount.value) {
      pushToast(`已上传 ${uploadedCount.value} 张图片`, 'success')
      await loadImageAssets()
    }
  } finally {
    uploadingImages.value = false
  }
}

function fillVoucher(order: any) {
  voucherVerify.voucher_code = order.voucher_code; voucherVerify.count = 1
  if (order.store_id) voucherVerify.store_id = order.store_id
  const input = document.getElementById('voucher-verify-code'); input?.scrollIntoView({ behavior: 'smooth', block: 'center' }); input?.focus({ preventScroll: true })
}
function fillBooking(booking: any) {
  bookingVerify.booking_code = booking.booking_code
  if (booking.store_id) bookingVerify.store_id = booking.store_id
  const input = document.getElementById('booking-verify-code'); input?.scrollIntoView({ behavior: 'smooth', block: 'center' }); input?.focus({ preventScroll: true })
}
async function verifyVoucher() {
  if (!voucherVerify.voucher_code.trim() || verifyingVoucher.value) return
  verifyingVoucher.value = true
  try {
    await api.post('/api/v1/merchant/group-buy/verify/voucher', voucherVerify, { idempotencyKey: makeIdempotencyKey('gb_verify') })
    pushToast('团购券核销成功！', 'success')
    voucherVerify.voucher_code = ''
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
  if (!bookingVerify.booking_code.trim() || verifyingBooking.value) return
  verifyingBooking.value = true
  try {
    await api.post('/api/v1/merchant/group-buy/verify/booking', bookingVerify, { idempotencyKey: makeIdempotencyKey('gb_bk_verify') })
    pushToast('预约到店核销成功', 'success')
    bookingVerify.booking_code = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '核销失败', 'error') } finally { verifyingBooking.value = false }
}

async function rescheduleBooking(b: any) {
  const newDate = prompt('请输入改期后的日期（YYYY-MM-DD）', b.booking_date || new Date(Date.now() + 8 * 3600 * 1000).toISOString().slice(0, 10))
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

const contentSubTab = ref<'poi' | 'mount' | 'compose'>('poi')
const poiViewMode = ref<'list' | 'categories'>('list')
const poiCategories = ref<any[]>([])
const newPoiCatName = ref('')
const poiSummary = reactive({ total: 0, enabled: 0, disabled: 0, updated_today: 0 })
const poiFilter = reactive({ keyword: '', enabled: '', category: '' })
const showPoiDrawer = ref(false)
const editingPoiId = ref<number | null>(null)
const allEnabledPois = ref<any[]>([])

async function fetchAllPages(url: string, extraParams: Record<string, any> = {}) {
  const all: any[] = []
  for (let page = 1; page <= 20; page++) {
    const res = await api.get(url, { ...extraParams, page, page_size: 100 }).catch(() => [])
    const items = Array.isArray(res) ? res : res?.items || []
    all.push(...items)
    const total = typeof res?.total === 'number' ? res.total : items.length
    if (!items.length || all.length >= total || Array.isArray(res)) break
  }
  return all
}

async function loadAllEnabledPois() {
  const items = await fetchAllPages('/api/v1/merchant/group-buy/pois', { enabled: 'true' })
  allEnabledPois.value = items.filter((p: any) => p.enabled !== false)
  if (!allEnabledPois.value.some((p: any) => p.id === gbPubForm.poi_id)) {
    gbPubForm.poi_id = allEnabledPois.value[0]?.id || 0
  }
}

async function loadAllPoiCategories() {
  poiCategories.value = await fetchAllPages('/api/v1/merchant/group-buy/poi-categories')
}

function syncPoiCategoryName() {
  const cat = poiCategories.value.find((c) => c.id === poiForm.category_id)
  poiForm.category = cat ? cat.name : '门店定位'
}

async function loadPois() {
  const res = await api.get('/api/v1/merchant/group-buy/pois', {
    keyword: poiFilter.keyword || undefined,
    enabled: poiFilter.enabled || undefined,
    category: poiFilter.category || undefined,
    page: 1,
    page_size: 50,
  })
  pois.value = Array.isArray(res) ? res : res?.items || []
  if (res?.summary) {
    Object.assign(poiSummary, res.summary)
  } else {
    poiSummary.total = pois.value.length
    poiSummary.enabled = pois.value.filter((p: any) => p.enabled !== false).length
    poiSummary.disabled = pois.value.length - poiSummary.enabled
    poiSummary.updated_today = 0
  }
  await loadAllEnabledPois()
}

function resetPoiFilter() {
  poiFilter.keyword = ''
  poiFilter.enabled = ''
  poiFilter.category = ''
  loadPois()
}

function openPoiDrawer(row?: any) {
  editingPoiId.value = row ? row.id : null
  const matchedCat = row?.category_id != null
    ? poiCategories.value.find((c) => c.id === row.category_id)
    : null
  Object.assign(poiForm, {
    store_id: row?.store_id || stores.value[0]?.id || 1,
    poi_name: row?.poi_name || '',
    category_id: row ? (row.category_id ?? null) : (poiCategories.value[0]?.id ?? null),
    category: matchedCat ? matchedCat.name : (row?.category || poiCategories.value[0]?.name || '门店定位'),
    poi_link: row?.poi_link || '',
    miniapp_path: row?.miniapp_path || '',
    address: row?.address || stores.value[0]?.address || '',
    cover_image_url: row?.cover_image_url || '',
    description: row?.description || '',
    remark: row?.remark || '',
    sort_order: row?.sort_order ?? 0,
    enabled: row ? row.enabled !== false : true,
    product_id: row?.product_id || null,
  })
  showPoiDrawer.value = true
}

function fillPoiMiniappLink(val: string) {
  if (!val) return
  if (val === 'home') {
    poiForm.product_id = null
    poiForm.miniapp_path = `pages/index/index?merchant_id=${session.user?.merchant_id || 1}`
    poiForm.poi_link = poiForm.miniapp_path
  } else if (val === 'menu') {
    poiForm.product_id = null
    poiForm.miniapp_path = `pages/menu/menu?merchant_id=${session.user?.merchant_id || 1}`
    poiForm.poi_link = poiForm.miniapp_path
  } else {
    const prod = products.value.find((p) => String(p.id) === val)
    if (prod) {
      poiForm.product_id = prod.id
      poiForm.miniapp_path = `pages/product/product?id=${prod.id}`
      poiForm.poi_link = poiForm.miniapp_path
      if (!poiForm.poi_name) poiForm.poi_name = `${prod.title} · 小程序团购挂载`
    }
  }
}

async function savePoi() {
  if (!poiForm.poi_name.trim() || !poiForm.poi_link.trim()) {
    return pushToast('请填写挂载名称与挂载链接', 'warn')
  }
  try {
    if (editingPoiId.value) {
      await api.put(`/api/v1/merchant/group-buy/pois/${editingPoiId.value}`, poiForm)
      pushToast('POI 挂载地址已更新', 'success')
    } else {
      await api.post('/api/v1/merchant/group-buy/pois', poiForm)
      pushToast('POI 挂载地址已新增', 'success')
    }
    showPoiDrawer.value = false
    await loadPois()
  } catch (e: any) { pushToast(e.message || '保存 POI 失败', 'error') }
}

async function togglePoiEnabled(p: any) {
  try {
    await api.put(`/api/v1/merchant/group-buy/pois/${p.id}`, { ...p, enabled: p.enabled === false })
    pushToast('POI 启用状态已切换', 'success')
    await loadPois()
  } catch (e: any) { pushToast(e.message || '切换失败', 'error') }
}

async function deletePoi(id: number) {
  if (!confirm('确认删除此 POI 挂载地址？')) return
  try {
    await api.delete(`/api/v1/merchant/group-buy/pois/${id}`)
    pushToast('POI 挂载地址已删除', 'success')
    await loadPois()
  } catch (e: any) { pushToast(e.message || '删除失败', 'error') }
}

async function exportPoisCsv() {
  try {
    const res = await fetch('/api/v1/merchant/group-buy/pois/export-csv', {
      headers: { Authorization: `Bearer ${getStoredToken()}` },
    })
    if (!res.ok) throw new Error(`导出失败 (${res.status})`)
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = 'poi-mounts.csv'
    a.click()
    URL.revokeObjectURL(url)
    pushToast('POI 挂载地址 CSV 已导出', 'success')
  } catch (e: any) { pushToast(e.message || '导出失败', 'error') }
}

async function createPoiCategory() {
  if (!newPoiCatName.value.trim()) return pushToast('请输入分类名称', 'warn')
  try {
    await api.post('/api/v1/merchant/group-buy/poi-categories', { name: newPoiCatName.value.trim() })
    newPoiCatName.value = ''
    const res = await api.get('/api/v1/merchant/group-buy/poi-categories').catch(() => [])
    poiCategories.value = Array.isArray(res) ? res : res?.items || []
    pushToast('挂载分类已新增', 'success')
  } catch (e: any) { pushToast(e.message || '新增分类失败', 'error') }
}

async function deletePoiCategory(id: number) {
  try {
    await api.delete(`/api/v1/merchant/group-buy/poi-categories/${id}`)
    poiCategories.value = poiCategories.value.filter((c) => c.id !== id)
    pushToast('挂载分类已删除', 'success')
  } catch (e: any) { pushToast(e.message || '删除失败', 'error') }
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
  if (!gbPubForm.poi_id) return pushToast('请选择已启用的挂载 POI 地址', 'warn')
  if (gbPubForm.mount_mode === 'external_video_link') {
    if (!String(gbPubForm.video_url || '').trim()) return pushToast('请填写微信视频号视频链接', 'warn')
  } else if (!gbPubForm.asset_id) {
    return pushToast('请选择要发布的视频素材', 'warn')
  }
  try {
    const payload: any = {
      poi_id: gbPubForm.poi_id,
      product_id: gbPubForm.product_id || null,
      title: gbPubForm.title,
      content: gbPubForm.content,
      mount_mode: gbPubForm.mount_mode || 'platform_video',
    }
    if (gbPubForm.mount_mode === 'external_video_link') {
      payload.video_url = String(gbPubForm.video_url || '').trim()
    } else {
      payload.asset_id = gbPubForm.asset_id
    }
    await api.post('/api/v1/merchant/group-buy/publish-tasks', payload, { idempotencyKey: makeIdempotencyKey('gb_pub') })
    pushToast('视频号 POI 挂载记录已提交成功', 'success')
    gbPubForm.video_url = ''
    await loadAll()
  } catch (e: any) { pushToast(e.message || '提交挂载失败', 'error') }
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
    if (pi?.summary) Object.assign(poiSummary, pi.summary)
    else {
      poiSummary.total = pois.value.length
      poiSummary.enabled = pois.value.filter((p: any) => p.enabled !== false).length
      poiSummary.disabled = pois.value.length - poiSummary.enabled
    }
    await loadAllPoiCategories()
    await loadAllEnabledPois()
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

onMounted(() => { loadAll(); loadImageAssets() })
</script>

<style scoped>
.editing-banner { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; padding: 12px 16px; background: #fff4ed; color: #9a3412; border: 1px solid #fed7aa; border-radius: 10px; }
.product-section { margin: 14px 0 0; padding-top: 16px; border-top: 1px solid var(--border-color); font-size: 16px; }
.upload-drop { border: 2px dashed #94a3b8; background: var(--bg-subtle); border-radius: 12px; color: #334155; cursor: pointer; display: flex; align-items: center; justify-content: center; padding: 12px; }
.upload-drop:hover, .upload-drop:focus-visible { border-color: var(--brand-red); outline: 2px solid var(--brand-red-soft); }
.upload-drop:disabled { opacity: .6; cursor: wait; }
.upload-drop small { display: block; font-size: 12px; margin-top: 8px; }
.cover-drop { width: 100%; min-height: 220px; aspect-ratio: 4 / 3; overflow: hidden; }
.cover-drop img { width: 100%; height: 100%; max-height: 360px; object-fit: contain; }
.detail-add { width: 140px; min-height: 132px; flex-direction: column; }
.detail-tile { position: relative; }
.image-remove { position: absolute; top: 4px; right: 10px; width: 30px; height: 30px; border-radius: 50%; border: 0; color: white; background: #334155; cursor: pointer; font-size: 22px; }
.product-image-grid { display: flex; flex-wrap: wrap; gap: 12px; margin-top: 10px; max-height: 360px; overflow: auto; }
.product-image-item { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; width: 112px; overflow-wrap: anywhere; }
.product-image-item img { width: 104px; height: 104px; object-fit: cover; border-radius: 8px; border: 1px solid var(--border-color); }
.product-cover-thumb { display: block; width: 56px; height: 56px; object-fit: cover; border-radius: 6px; margin-bottom: 6px; }
.mount-mode {
  flex: 1; display: flex; align-items: center; gap: 6px; padding: 8px 10px;
  border: 1px solid var(--border-color); border-radius: 8px; cursor: pointer;
  background: var(--bg-subtle); font-size: 12px; font-weight: 600;
}
.mount-mode.active { border-color: var(--brand-red); background: var(--brand-red-soft); color: var(--brand-red); }
.drawer-mask {
  position: fixed; inset: 0; background: rgba(15, 23, 42, 0.45);
  display: flex; justify-content: flex-end; z-index: 60;
}
.drawer-box {
  width: 560px; max-width: 96vw; height: 100vh; background: var(--bg-card);
  padding: 20px; display: flex; flex-direction: column; box-shadow: -8px 0 30px rgba(15, 23, 42, 0.18);
}
</style>
