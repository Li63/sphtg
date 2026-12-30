<template>
  <div class="page-wrap">
    <div class="b2b-header">
      <div>
        <h2 class="b2b-title">B2B 店铺（黄页88）</h2>
        <div class="b2b-sub">
          一站式开通黄页88企业商铺、完成资质认证、装修商铺 TDK/相册并发布公司新闻资讯。
        </div>
      </div>
      <a-space v-if="overview">
        <a-tag color="blue">账户余额：¥{{ yuan(overview.balance_cents) }}</a-tag>
        <a-tag>开店：¥{{ yuan(overview.open_price_cents) }}</a-tag>
        <a-tag>发文：¥{{ yuan(overview.news_price_cents) }}/篇</a-tag>
        <a-button v-if="authStore.canViewFinance" size="small" @click="goWallet">去充值</a-button>
      </a-space>
    </div>

    <!-- 未开通功能兜底 -->
    <a-result
      v-if="!loading && (!authStore.tenant || authStore.tenant.b2b_shop_enabled !== 1)"
      status="403"
      title="暂未开通 B2B 店铺功能"
      sub-title="请联系平台或您的服务代理开启此功能。"
    />

    <a-spin v-else :spinning="loading">
      <!-- 余额不足提示条 -->
      <a-alert
        v-if="overview && balanceAlertText"
        type="warning"
        show-icon
        class="mb-4"
        :message="balanceAlertText"
      >
        <template #action>
          <a-button v-if="authStore.canViewFinance" type="primary" size="small" @click="goWallet">
            立即充值
          </a-button>
        </template>
      </a-alert>

      <!-- 未开店状态：开店引导表单 -->
      <a-card v-if="overview && (!overview.shop || overview.shop.status !== 'active')" title="开通黄页88 B2B 企业店铺">
        <a-alert
          class="mb-4"
          type="info"
          show-icon
          :message="`开店费用为 ¥${yuan(overview.open_price_cents)}（一次性），开通后即可发布公司新闻、提交资质认证与管理商铺。`"
        />
        <a-form layout="vertical" style="max-width: 860px" :disabled="authStore.readOnly">
          <a-divider orientation="left">1. 黄页88账号信息</a-divider>
          <a-row :gutter="16">
            <a-col :xs="24" :sm="12">
              <a-form-item label="注册手机号" required>
                <a-input v-model:value="openForm.user_mobile" placeholder="请输入 11 位手机号" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="登录密码（仅支持大小写字母和数字）" required>
                <a-input-password v-model:value="openForm.user_password" placeholder="6~20位字母与数字组合" />
              </a-form-item>
            </a-col>
          </a-row>

          <a-divider orientation="left">2. 地区与行业分类</a-divider>
          <a-row :gutter="16">
            <a-col :xs="24" :sm="12">
              <a-form-item label="所在地区 ID" required>
                <a-space style="width: 100%" direction="vertical" :size="6">
                  <a-select
                    v-model:value="openForm.areaid"
                    show-search
                    option-filter-prop="label"
                    placeholder="请选择地区（或点击加载地区字典）"
                    :options="areaOptions"
                    :loading="loadingAreas"
                    style="width: 100%"
                  />
                  <a-space wrap>
                    <a-input-number v-model:value="openForm.areaid" :min="1" placeholder="或直接输入地区ID" style="width: 150px" />
                    <a-button size="small" :loading="loadingAreas" @click="loadAreas(0)">加载省级</a-button>
                    <a-button v-if="openForm.areaid" size="small" :loading="loadingAreas" @click="loadAreas(openForm.areaid)">加载下级地区</a-button>
                  </a-space>
                </a-space>
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="行业分类 ID" required>
                <a-space style="width: 100%" direction="vertical" :size="6">
                  <a-select
                    v-model:value="openForm.categoryid"
                    show-search
                    option-filter-prop="label"
                    placeholder="请选择行业分类（或点击加载分类字典）"
                    :options="categoryOptions"
                    :loading="loadingCategories"
                    style="width: 100%"
                  />
                  <a-space wrap>
                    <a-input-number v-model:value="openForm.categoryid" :min="1" placeholder="或直接输入分类ID" style="width: 150px" />
                    <a-button size="small" :loading="loadingCategories" @click="loadCategories(0)">加载一级分类</a-button>
                    <a-button v-if="openForm.categoryid" size="small" :loading="loadingCategories" @click="loadCategories(openForm.categoryid)">加载下级分类</a-button>
                    <a-button v-if="openForm.categoryid" size="small" :loading="loadingCatProps" @click="loadCategoryProps(openForm.categoryid)">查看分类属性</a-button>
                  </a-space>
                  <div v-if="categoryProps.length" class="meta">
                    分类属性（{{ categoryProps.length }} 项）：{{ categoryProps.map((p: any) => p.displayname || p.fieldname || p.name || p.id).slice(0, 6).join('、') }}
                  </div>
                </a-space>
              </a-form-item>
            </a-col>
          </a-row>

          <a-divider orientation="left">3. 企业基本信息</a-divider>
          <a-row :gutter="16">
            <a-col :xs="24" :sm="12">
              <a-form-item label="公司全称" required>
                <a-input v-model:value="openForm.coname" placeholder="与营业执照一致" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="公司简称">
                <a-input v-model:value="openForm.shortname" placeholder="例如：XX科技" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="主营产品（英文逗号分隔）" required>
                <a-input v-model:value="openForm.mainproduct" placeholder="例如：机械加工,精密零件,自动化设备" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="联系人姓名" required>
                <a-input v-model:value="openForm.realname" placeholder="联系人真实姓名" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="8">
              <a-form-item label="联系人手机">
                <a-input v-model:value="openForm.con_mobile" placeholder="联系电话" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="8">
              <a-form-item label="企业类型">
                <a-select v-model:value="openForm.genre" :options="GENRE_OPTIONS" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="8">
              <a-form-item label="经营模式">
                <a-select v-model:value="openForm.property" :options="PROPERTY_OPTIONS" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="企业地址">
                <a-input v-model:value="openForm.address" placeholder="详细办公/厂房地址" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="统一社会信用代码">
                <a-input v-model:value="openForm.idcard" placeholder="18位统一信用代码" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="法定代表人">
                <a-input v-model:value="openForm.legalman" placeholder="法人姓名" />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :sm="12">
              <a-form-item label="营业执照图片（可选，转 Base64 上传）">
                <input type="file" accept="image/*" @change="(e) => onPickBase64(e, (b64) => (openForm.license_base64 = b64))" />
                <a-tag v-if="openForm.license_base64" color="green" style="margin-left: 8px">已选择图片</a-tag>
              </a-form-item>
            </a-col>
            <a-col :span="24">
              <a-form-item label="公司简介" required>
                <a-textarea v-model:value="openForm.description" :rows="4" placeholder="请填写公司介绍（建议 50 字以上）" />
              </a-form-item>
            </a-col>
          </a-row>

          <a-button
            type="primary"
            size="large"
            :loading="openingShop"
            :disabled="!overview.can_open || authStore.readOnly"
            @click="submitOpenShop"
          >
            确认支付 ¥{{ yuan(overview.open_price_cents) }} 并开通店铺
          </a-button>
        </a-form>
      </a-card>

      <!-- 已开店状态：完整 5 Tab 工作台 -->
      <a-card v-else-if="overview && overview.shop" :body-style="{ padding: '12px 20px 20px' }">
        <div class="shop-summary mb-3">
          <a-space wrap>
            <strong>{{ overview.shop.company_name || '已开通黄页88商铺' }}</strong>
            <a-tag color="green">已开通</a-tag>
            <span class="meta">黄页88 UID：{{ overview.shop.hy_uid }}</span>
            <span v-if="overview.shop.hy_company_id" class="meta">公司 ID：{{ overview.shop.hy_company_id }}</span>
            <a-tag :color="certColor(overview.shop.enterprise_cert_status)">
              企业认证：{{ certLabel(overview.shop.enterprise_cert_status) }}
            </a-tag>
            <a-tag :color="certColor(overview.shop.personal_cert_status)">
              个人认证：{{ certLabel(overview.shop.personal_cert_status) }}
            </a-tag>
          </a-space>
        </div>

        <a-tabs v-model:activeKey="activeTab">
          <!-- Tab 1: 新闻发布与管理 -->
          <a-tab-pane key="news" tab="新闻发布与管理">
            <div class="toolbar mb-3">
              <a-space>
                <a-button
                  type="primary"
                  :disabled="!overview.can_publish_news || authStore.readOnly"
                  @click="openPublishModal"
                >
                  发布公司新闻（¥{{ yuan(overview.news_price_cents) }}/篇）
                </a-button>
                <a-button :loading="loadingNews" @click="loadNews(newsPage)">刷新列表</a-button>
              </a-space>
              <span class="meta">编辑已发布新闻不重复扣费</span>
            </div>

            <a-table
              :columns="newsCols"
              :data-source="newsList"
              :loading="loadingNews"
              :pagination="newsPagination"
              row-key="id"
              size="middle"
              @change="onNewsPageChange"
            >
              <template #emptyText>
                <a-empty description="还没有发布过公司新闻，点击上方按钮发布第一篇" />
              </template>
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'status'">
                  <a-tag :color="newsStatusColor(record.status)">{{ newsStatusLabel(record.status) }}</a-tag>
                </template>
                <template v-else-if="column.key === 'published_at'">
                  {{ record.published_at ? formatDateTime(record.published_at) : '-' }}
                </template>
                <template v-else-if="column.key === 'action'">
                  <a-button
                    v-if="record.status === 'published' && !authStore.readOnly"
                    type="link"
                    size="small"
                    @click="openEditNewsModal(record)"
                  >
                    编辑
                  </a-button>
                </template>
              </template>
            </a-table>
          </a-tab-pane>

          <!-- Tab 2: 店铺与公司资料 -->
          <a-tab-pane key="company" tab="公司与账号资料">
            <a-row :gutter="24">
              <a-col :xs="24" :lg="14">
                <a-card size="small" title="修改公司资料（免费）" class="mb-4">
                  <a-form layout="vertical" :disabled="authStore.readOnly">
                    <a-row :gutter="12">
                      <a-col :span="12">
                        <a-form-item label="公司全称"><a-input v-model:value="companyEdit.coname" /></a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="公司简称"><a-input v-model:value="companyEdit.shortname" /></a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="行业分类 ID（需与营业执照一致）">
                          <a-space direction="vertical" style="width: 100%" :size="6">
                            <a-select
                              v-model:value="companyEdit.categoryid"
                              show-search
                              option-filter-prop="label"
                              placeholder="点击下方按钮加载分类并选择"
                              :options="categoryOptions"
                              :loading="loadingCategories"
                              style="width: 100%"
                            />
                            <a-space wrap>
                              <a-input-number v-model:value="companyEdit.categoryid" :min="1" style="width: 120px" />
                              <a-button size="small" :loading="loadingCategories" @click="loadCategories(0)">加载一级</a-button>
                              <a-button v-if="companyEdit.categoryid" size="small" :loading="loadingCategories" @click="loadCategories(companyEdit.categoryid)">加载下级</a-button>
                            </a-space>
                          </a-space>
                        </a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="所在地区 ID">
                          <a-space direction="vertical" style="width: 100%" :size="6">
                            <a-select
                              v-model:value="companyEdit.areaid"
                              show-search
                              option-filter-prop="label"
                              placeholder="点击下方按钮加载地区并选择"
                              :options="areaOptions"
                              :loading="loadingAreas"
                              style="width: 100%"
                            />
                            <a-space wrap>
                              <a-input-number v-model:value="companyEdit.areaid" :min="1" style="width: 120px" />
                              <a-button size="small" :loading="loadingAreas" @click="loadAreas(0)">加载省级</a-button>
                              <a-button v-if="companyEdit.areaid" size="small" :loading="loadingAreas" @click="loadAreas(companyEdit.areaid)">加载下级</a-button>
                            </a-space>
                          </a-space>
                        </a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="主营产品（英文逗号分隔）"><a-input v-model:value="companyEdit.mainproduct" /></a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="联系人"><a-input v-model:value="companyEdit.realname" /></a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="联系电话"><a-input v-model:value="companyEdit.phone" /></a-form-item>
                      </a-col>
                      <a-col :span="12">
                        <a-form-item label="联系邮箱"><a-input v-model:value="companyEdit.email" /></a-form-item>
                      </a-col>
                      <a-col :span="24">
                        <a-form-item label="企业地址"><a-input v-model:value="companyEdit.address" /></a-form-item>
                      </a-col>
                      <a-col :span="24">
                        <a-form-item label="公司简介"><a-textarea v-model:value="companyEdit.description" :rows="4" /></a-form-item>
                      </a-col>
                    </a-row>
                    <a-button type="primary" :loading="savingCompany" @click="saveCompany">保存公司资料</a-button>
                  </a-form>
                </a-card>
              </a-col>

              <a-col :xs="24" :lg="10">
                <a-card size="small" title="修改黄页88账号资料" class="mb-4">
                  <a-form layout="vertical" :disabled="authStore.readOnly">
                    <a-form-item label="QQ"><a-input v-model:value="userEdit.qq" /></a-form-item>
                    <a-form-item label="新浪微博"><a-input v-model:value="userEdit.sinaweibo" /></a-form-item>
                    <a-form-item label="新密码（留空不修改，仅字母数字）">
                      <a-input-password v-model:value="userEdit.user_password" autocomplete="new-password" />
                    </a-form-item>
                    <a-button type="primary" :loading="savingUser" @click="saveUser">保存账号资料</a-button>
                  </a-form>
                </a-card>

                <a-card size="small" title="更新个人资料">
                  <a-form layout="vertical" :disabled="authStore.readOnly">
                    <a-row :gutter="12">
                      <a-col :span="12"><a-form-item label="真实姓名"><a-input v-model:value="personEdit.realname" /></a-form-item></a-col>
                      <a-col :span="12">
                        <a-form-item label="性别">
                          <a-select v-model:value="personEdit.sex">
                            <a-select-option value="male">男</a-select-option>
                            <a-select-option value="female">女</a-select-option>
                            <a-select-option value="unknow">保密</a-select-option>
                          </a-select>
                        </a-form-item>
                      </a-col>
                      <a-col :span="12"><a-form-item label="手机号"><a-input v-model:value="personEdit.mobile" /></a-form-item></a-col>
                      <a-col :span="12"><a-form-item label="微信"><a-input v-model:value="personEdit.msn" /></a-form-item></a-col>
                      <a-col :span="24"><a-form-item label="通信地址"><a-input v-model:value="personEdit.txarea" /></a-form-item></a-col>
                    </a-row>
                    <a-button type="primary" :loading="savingPerson" @click="savePerson">保存个人资料</a-button>
                  </a-form>
                </a-card>
              </a-col>
            </a-row>
          </a-tab-pane>

          <!-- Tab 3: 资质认证 -->
          <a-tab-pane key="certs" tab="资质认证">
            <a-card size="small" title="资质认证状态同步" class="mb-4">
              <a-space wrap>
                <a-button size="small" :loading="syncingCerts" @click="syncCerts">从黄页88同步认证状态</a-button>
                <span class="meta">同步企业认证与个人认证的最新审核结果</span>
              </a-space>
            </a-card>

            <a-row :gutter="20">
              <a-col :xs="24" :lg="12">
                <a-card size="small" title="企业认证（营业执照）" class="mb-4">
                  <a-alert
                    v-if="overview.shop.enterprise_cert_status === 'approved'"
                    type="success"
                    show-icon
                    class="mb-3"
                    message="企业认证已通过，已自动锁定（避免重复提交触发黄页88重新审核）。"
                  />
                  <a-alert
                    v-else-if="enterpriseRejectReason"
                    type="error"
                    show-icon
                    class="mb-3"
                    :message="`黄页88审核驳回：${enterpriseRejectReason}`"
                    description="请先按驳回原因修改公司资料（如行业分类），再重新点击「修改认证资料」提交审核（免费）。"
                  />
                  <a-form
                    layout="vertical"
                    :disabled="authStore.readOnly || overview.shop.enterprise_cert_status === 'approved'"
                  >
                    <a-form-item label="公司名称" required><a-input v-model:value="entCert.name" /></a-form-item>
                    <a-form-item label="统一社会信用代码" required><a-input v-model:value="entCert.idcard" /></a-form-item>
                    <a-form-item label="营业执照图片" required>
                      <input type="file" accept="image/*" @change="(e) => onPickBase64(e, (b64) => (entCert.license_base64 = b64))" />
                      <a-tag v-if="entCert.license_base64" color="green" style="margin-left: 8px">已选择</a-tag>
                    </a-form-item>
                    <a-space>
                      <a-button type="primary" :loading="submittingEntCert" @click="submitEnterpriseCert(false)">首次提交企业认证</a-button>
                      <a-button :loading="submittingEntCert" @click="submitEnterpriseCert(true)">修改认证资料</a-button>
                    </a-space>
                  </a-form>
                </a-card>
              </a-col>

              <a-col :xs="24" :lg="12">
                <a-card size="small" title="个人认证（身份证）" class="mb-4">
                  <a-alert
                    v-if="personalRejectReason"
                    type="error"
                    show-icon
                    class="mb-3"
                    :message="`黄页88审核驳回：${personalRejectReason}`"
                  />
                  <a-form layout="vertical" :disabled="authStore.readOnly">
                    <a-form-item label="真实姓名" required><a-input v-model:value="perCert.name" /></a-form-item>
                    <a-form-item label="身份证号码" required><a-input v-model:value="perCert.idcard" /></a-form-item>
                    <a-form-item label="身份证人像面" required>
                      <input type="file" accept="image/*" @change="(e) => onPickBase64(e, (b64) => (perCert.license_base64 = b64))" />
                      <a-tag v-if="perCert.license_base64" color="green" style="margin-left: 8px">已选择</a-tag>
                    </a-form-item>
                    <a-form-item label="身份证国徽面" required>
                      <input type="file" accept="image/*" @change="(e) => onPickBase64(e, (b64) => (perCert.license2_base64 = b64))" />
                      <a-tag v-if="perCert.license2_base64" color="green" style="margin-left: 8px">已选择</a-tag>
                    </a-form-item>
                    <a-space>
                      <a-button type="primary" :loading="submittingPerCert" @click="submitPersonalCert(false)">首次提交个人认证</a-button>
                      <a-button :loading="submittingPerCert" @click="submitPersonalCert(true)">修改个人认证</a-button>
                    </a-space>
                  </a-form>
                </a-card>
              </a-col>
            </a-row>

            <a-card size="small" title="特许经营证">
              <div class="mb-3">
                <a-button size="small" :loading="loadingSpecial" @click="loadSpecialLicenses">刷新所需特许经营证列表</a-button>
              </div>
              <a-table :columns="specialCols" :data-source="specialLicenses" :loading="loadingSpecial" row-key="id" size="small" :pagination="false">
                <template #emptyText><a-empty description="当前行业无需上传特许经营证" /></template>
                <template #bodyCell="{ column, record }">
                  <template v-if="column.key === 'status'">
                    <a-tag :color="Number(record.status) === 2 ? 'green' : 'orange'">
                      {{ Number(record.status) === 2 ? '审核通过' : '等待审核/待上传' }}
                    </a-tag>
                  </template>
                  <template v-else-if="column.key === 'action'">
                    <input
                      v-if="Number(record.status) !== 2 && !authStore.readOnly"
                      type="file"
                      accept="image/*"
                      @change="(e) => onUploadSpecial(record.id, e)"
                    />
                  </template>
                </template>
              </a-table>
            </a-card>
          </a-tab-pane>

          <!-- Tab 4: 商铺装修与相册 -->
          <a-tab-pane key="decor" tab="商铺装修与相册">
            <a-row :gutter="20" class="mb-4">
              <a-col :xs="24" :lg="12">
                <a-card size="small" title="商铺 SEO TDK 设置">
                  <a-form layout="vertical" :disabled="authStore.readOnly">
                    <a-form-item label="SEO 标题 (seo_title)"><a-input v-model:value="tdkForm.seo_title" /></a-form-item>
                    <a-form-item label="SEO 关键词 (seo_keyword)"><a-input v-model:value="tdkForm.seo_keyword" /></a-form-item>
                    <a-form-item label="SEO 描述 (seo_description)"><a-textarea v-model:value="tdkForm.seo_description" :rows="3" /></a-form-item>
                    <a-button type="primary" :loading="savingTdk" @click="saveTDK">保存 TDK</a-button>
                  </a-form>
                </a-card>
              </a-col>
              <a-col :xs="24" :lg="12">
                <a-card size="small" title="商铺 LOGO / 企业形象图（需黄页88人工审核）">
                  <a-form layout="vertical" :disabled="authStore.readOnly">
                    <a-form-item label="图片类型">
                      <a-radio-group v-model:value="lookForm.itype">
                        <a-radio value="logo">企业 LOGO 图</a-radio>
                        <a-radio value="image">企业形象图</a-radio>
                      </a-radio-group>
                    </a-form-item>
                    <a-form-item label="完整图片 URL">
                      <a-input v-model:value="lookForm.url" placeholder="https://..." />
                    </a-form-item>
                    <a-button type="primary" :loading="savingLook" @click="saveLook">提交审核</a-button>
                  </a-form>
                </a-card>
              </a-col>
            </a-row>

            <a-card size="small" title="企业相册与图片管理">
              <a-space class="mb-3" wrap>
                <a-input v-model:value="newAlbumName" placeholder="新相册名称" style="width: 180px" />
                <a-button type="primary" :disabled="authStore.readOnly" :loading="creatingAlbum" @click="createAlbum">新建相册</a-button>
                <a-button :loading="loadingAlbums" @click="loadAlbums">刷新相册</a-button>
              </a-space>
              <a-row :gutter="16">
                <a-col :xs="24" :md="10">
                  <a-list :data-source="albums" bordered size="small" :loading="loadingAlbums">
                    <template #renderItem="{ item }">
                      <a-list-item
                        :class="{ 'album-selected': selectedAlbumId === Number(item.id || item.albumid || 0) }"
                        style="cursor: pointer"
                        @click="selectAlbum(Number(item.id || item.albumid || 0))"
                      >
                        <span>{{ item.name || `相册 #${item.id || item.albumid}` }}</span>
                        <template #actions>
                          <a-button
                            v-if="!authStore.readOnly"
                            type="link"
                            size="small"
                            @click.stop="openRenameAlbum(item)"
                          >
                            修改
                          </a-button>
                        </template>
                      </a-list-item>
                    </template>
                  </a-list>
                </a-col>
                <a-col :xs="24" :md="14">
                  <div class="mb-2">
                    <a-space wrap>
                      <span>当前相册 ID：{{ selectedAlbumId }}</span>
                      <a-input v-model:value="uploadImgTag" placeholder="图片标签" style="width: 140px" size="small" />
                      <input type="file" accept="image/*" :disabled="authStore.readOnly" @change="onUploadAlbumImage" />
                    </a-space>
                  </div>
                  <a-spin :spinning="loadingAlbumImgs">
                    <div v-if="albumImages.length" class="img-grid">
                      <div v-for="(img, idx) in albumImages" :key="idx" class="img-card">
                        <img :src="img.url || img.src || img.path" alt="album" />
                        <div class="img-tag">{{ img.tag || img.title || '图片' }}</div>
                      </div>
                    </div>
                    <a-empty v-else description="该相册暂无图片" />
                  </a-spin>
                </a-col>
              </a-row>
            </a-card>
          </a-tab-pane>

          <!-- Tab 5: 消费记录 -->
          <a-tab-pane key="orders" tab="消费记录">
            <a-table
              :columns="orderCols"
              :data-source="orders"
              :loading="loadingOrders"
              :pagination="{ pageSize: 20, total: orderTotal, current: orderPage }"
              row-key="id"
              size="small"
              @change="(p: any) => loadOrders(p.current || 1)"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'biz_type'">
                  {{ record.biz_type === 'shop_open' ? 'B2B 开店' : 'B2B 发文' }}
                </template>
                <template v-else-if="column.key === 'gross'">¥{{ yuan(record.gross_cents) }}</template>
                <template v-else-if="column.key === 'status'">
                  <a-tag :color="orderStatusColor(record.status)">{{ orderStatusLabel(record.status) }}</a-tag>
                </template>
                <template v-else-if="column.key === 'created_at'">{{ formatDateTime(record.created_at) }}</template>
              </template>
            </a-table>
          </a-tab-pane>
        </a-tabs>
      </a-card>
    </a-spin>

    <!-- 修改相册弹窗 -->
    <a-modal
      v-model:open="renameAlbumOpen"
      title="修改相册信息"
      :confirm-loading="updatingAlbum"
      @ok="submitUpdateAlbum"
    >
      <a-form layout="vertical">
        <a-form-item label="相册名称" required>
          <a-input v-model:value="renameAlbumForm.name" />
        </a-form-item>
        <a-form-item label="相册描述">
          <a-input v-model:value="renameAlbumForm.description" />
        </a-form-item>
      </a-form>
    </a-modal>

    <!-- 发布 / 编辑新闻弹窗 -->
    <a-modal
      v-model:open="newsModalOpen"
      :title="editingNewsId ? '编辑公司新闻（免费）' : `发布公司新闻（消耗 ¥${yuan(overview?.news_price_cents)}）`"
      width="760px"
      :confirm-loading="savingNews"
      @ok="submitNews"
    >
      <a-form layout="vertical">
        <a-form-item v-if="!editingNewsId" label="从系统「文章管理」一键导入（可选，支持输入关键词搜索全部文章）">
          <a-select
            v-model:value="newsForm.source_article_id"
            allow-clear
            show-search
            :filter-option="false"
            placeholder="输入文章标题关键词搜索，或从最新文章中选择"
            :options="systemArticleOptions"
            :loading="loadingSysArticles"
            @search="onSearchSystemArticles"
            @change="onPickSystemArticle"
          />
        </a-form-item>
        <a-form-item label="新闻标题" required>
          <a-input v-model:value="newsForm.subject" placeholder="请输入新闻标题" />
        </a-form-item>
        <a-row :gutter="12">
          <a-col :span="12">
            <a-form-item label="首图 URL（可选）">
              <a-input v-model:value="newsForm.surface" placeholder="https://..." />
            </a-form-item>
          </a-col>
          <a-col :span="12">
            <a-form-item label="标签词（英文逗号分隔）">
              <a-input v-model:value="newsForm.tags" placeholder="例如：行业动态,产品新闻" />
            </a-form-item>
          </a-col>
        </a-row>
        <a-form-item label="新闻正文" required>
          <a-textarea v-model:value="newsForm.content" :rows="8" placeholder="请输入新闻正文内容" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import { articlesApi, type Article } from '@/api/articles'
import { formatDateTime } from '@/utils/dateTime'
import {
  portalB2bShopApi,
  type B2BNewsItem,
  type B2BOrder,
  type B2BOverview,
} from '@/api/b2bShop'

const router = useRouter()
const authStore = useAuthStore()

const loading = ref(false)
const overview = ref<B2BOverview | null>(null)
const activeTab = ref('news')

const GENRE_OPTIONS = [
  { value: '1', label: '个体经营' },
  { value: '2', label: '私营独资企业' },
  { value: '3', label: '私营合伙企业' },
  { value: '4', label: '私营有限责任公司' },
  { value: '5', label: '私营股份有限公司' },
  { value: '6', label: '国有企业' },
  { value: '12', label: '股份有限公司' },
  { value: '27', label: '其他' },
]

const PROPERTY_OPTIONS = [
  { value: '1', label: '生产型' },
  { value: '2', label: '贸易型' },
  { value: '3', label: '服务型' },
  { value: '4', label: '政府或其他机构' },
  { value: '5', label: '生产+贸易型' },
]

function yuan(cents: number | null | undefined): string {
  return ((cents || 0) / 100).toFixed(2)
}

function goWallet() {
  router.push('/wallet')
}

const balanceAlertText = computed(() => {
  if (!overview.value) return ''
  const bal = overview.value.balance_cents || 0
  const opened = overview.value.shop?.status === 'active'
  if (bal <= 0) {
    return '当前企业账户余额为 ¥0.00，需先充值有余额后才可使用开店及发文功能。'
  }
  if (!opened && !overview.value.can_open) {
    return `当前余额 ¥${yuan(bal)} 不足开店费用 ¥${yuan(overview.value.open_price_cents)}，请先充值后再开通店铺。`
  }
  if (opened && !overview.value.can_publish_news) {
    return `当前余额 ¥${yuan(bal)} 不足单篇发文费用 ¥${yuan(overview.value.news_price_cents)}，请先充值后再发布新闻。`
  }
  return ''
})

function certColor(s: string) {
  return ({ approved: 'green', pending: 'blue', rejected: 'red' } as Record<string, string>)[s] || 'default'
}
function certLabel(s: string) {
  return ({ approved: '已通过', pending: '审核中', rejected: '已驳回', unsubmitted: '未提交' } as Record<string, string>)[s] || '未提交'
}

// ── 字典 ──
const loadingAreas = ref(false)
const loadingCategories = ref(false)
const loadingCatProps = ref(false)
const areaOptions = ref<{ value: number; label: string }[]>([])
const categoryOptions = ref<{ value: number; label: string }[]>([])
const categoryProps = ref<any[]>([])

async function loadCategoryProps(cid: number) {
  if (!cid) return
  loadingCatProps.value = true
  try {
    const { data } = await portalB2bShopApi.getCategoryProperties(cid)
    categoryProps.value = data.items || []
    if (!categoryProps.value.length) message.info('该分类暂无附加属性')
  } finally {
    loadingCatProps.value = false
  }
}

async function loadAreas(pid = 0) {
  loadingAreas.value = true
  try {
    const { data } = await portalB2bShopApi.getAreas(pid)
    const list = (data.items || []).map((it: any) => ({
      value: Number(it.id || it.areaid || 0),
      label: String(it.area_name || it.name || it.areaname || it.title || it.id),
    })).filter((it) => it.value > 0)
    if (list.length) {
      areaOptions.value = list
    } else if (pid > 0) {
      message.info('当前地区已是末级，无下级地区')
    }
  } finally {
    loadingAreas.value = false
  }
}

async function loadCategories(pid = 0) {
  loadingCategories.value = true
  try {
    const { data } = await portalB2bShopApi.getCategories(pid)
    const list = (data.items || []).map((it: any) => ({
      value: Number(it.id || it.categoryid || 0),
      label: String(it.cat_name || it.name || it.catname || it.title || it.id),
    })).filter((it) => it.value > 0)
    if (list.length) {
      categoryOptions.value = list
    } else if (pid > 0) {
      message.info('当前分类已是末级，无下级分类')
    }
  } finally {
    loadingCategories.value = false
  }
}

function onPickBase64(ev: Event, cb: (b64: string) => void) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  const reader = new FileReader()
  reader.onload = () => {
    const res = String(reader.result || '')
    const b64 = res.includes(',') ? res.split(',')[1] : res
    cb(b64)
  }
  reader.readAsDataURL(file)
}

// ── 开店表单 ──
const openingShop = ref(false)
const openForm = reactive({
  user_mobile: '',
  user_password: '',
  areaid: undefined as number | undefined,
  categoryid: undefined as number | undefined,
  coname: '',
  shortname: '',
  mainproduct: '',
  realname: '',
  con_mobile: '',
  genre: '4',
  property: '3',
  address: '',
  idcard: '',
  legalman: '',
  description: '',
  license_base64: '',
})

async function submitOpenShop() {
  if (!openForm.user_mobile.trim() || !openForm.user_password.trim()) {
    message.warning('请填写注册手机号和登录密码')
    return
  }
  if (!openForm.areaid || !openForm.categoryid) {
    message.warning('请选择所在地区和行业分类')
    return
  }
  if (!openForm.coname.trim() || !openForm.mainproduct.trim() || !openForm.description.trim()) {
    message.warning('请填写公司全称、主营产品和公司简介')
    return
  }
  openingShop.value = true
  try {
    await portalB2bShopApi.openShop({
      idem_key: `open-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      user_mobile: openForm.user_mobile.trim(),
      user_password: openForm.user_password.trim(),
      areaid: openForm.areaid,
      categoryid: openForm.categoryid,
      company: {
        coname: openForm.coname.trim(),
        shortname: openForm.shortname.trim() || openForm.coname.trim(),
        mainproduct: openForm.mainproduct.trim(),
        realname: openForm.realname.trim(),
        con_mobile: openForm.con_mobile.trim() || openForm.user_mobile.trim(),
        genre: openForm.genre,
        property: openForm.property,
        address: openForm.address.trim(),
        idcard: openForm.idcard.trim(),
        legalman: openForm.legalman.trim(),
        description: openForm.description.trim(),
        license: openForm.license_base64 || undefined,
      },
    })
    message.success('B2B 店铺开通成功！')
    await loadOverview()
  } finally {
    openingShop.value = false
  }
}

// ── 新闻管理 ──
const loadingNews = ref(false)
const newsList = ref<B2BNewsItem[]>([])
const newsTotal = ref(0)
const newsPage = ref(1)
const newsModalOpen = ref(false)
const savingNews = ref(false)
const editingNewsId = ref<number | null>(null)
const loadingSysArticles = ref(false)
const sysArticles = ref<Article[]>([])

const newsForm = reactive({
  source_article_id: undefined as number | undefined,
  subject: '',
  surface: '',
  tags: '',
  content: '',
})

const systemArticleOptions = computed(() =>
  sysArticles.value.map((a) => ({ value: a.id, label: `#${a.seq_no || a.id} ${a.title}` })),
)

const newsCols = [
  { title: 'ID', dataIndex: 'id', width: 70 },
  { title: '黄页88 ID', dataIndex: 'hy_news_id', width: 100 },
  { title: '新闻标题', dataIndex: 'subject', ellipsis: true },
  { title: '标签', dataIndex: 'tags', width: 160, ellipsis: true },
  { title: '状态', key: 'status', width: 100 },
  { title: '发布时间', key: 'published_at', width: 170 },
  { title: '操作', key: 'action', width: 90 },
]

const newsPagination = computed(() => ({
  current: newsPage.value,
  pageSize: 20,
  total: newsTotal.value,
  showTotal: (t: number) => `共 ${t} 篇`,
}))

function newsStatusColor(s: string) {
  return ({ published: 'green', pending: 'blue', failed: 'red', unknown: 'orange' } as Record<string, string>)[s] || 'default'
}
function newsStatusLabel(s: string) {
  return ({ published: '已发布', pending: '发布中', failed: '失败已退', unknown: '状态未知' } as Record<string, string>)[s] || s
}

async function loadNews(page = 1) {
  newsPage.value = page
  loadingNews.value = true
  try {
    const { data } = await portalB2bShopApi.listNews({ page, page_size: 20 })
    newsList.value = data.items || []
    newsTotal.value = data.total || 0
  } finally {
    loadingNews.value = false
  }
}

function onNewsPageChange(pag: { current?: number }) {
  loadNews(pag.current || 1)
}

let articleSearchTimer: ReturnType<typeof setTimeout> | null = null

async function loadSystemArticles(keyword = '') {
  loadingSysArticles.value = true
  try {
    const { data } = await articlesApi.list({
      keyword: keyword.trim() || undefined,
      page: 1,
      page_size: 100,
    })
    sysArticles.value = data.items || []
  } finally {
    loadingSysArticles.value = false
  }
}

function onSearchSystemArticles(val: string) {
  if (articleSearchTimer) clearTimeout(articleSearchTimer)
  articleSearchTimer = setTimeout(() => {
    loadSystemArticles(val)
  }, 300)
}

function openPublishModal() {
  editingNewsId.value = null
  Object.assign(newsForm, { source_article_id: undefined, subject: '', surface: '', tags: '', content: '' })
  newsModalOpen.value = true
  loadSystemArticles('')
}

function openEditNewsModal(row: B2BNewsItem) {
  editingNewsId.value = row.id
  Object.assign(newsForm, {
    source_article_id: undefined,
    subject: row.subject,
    surface: row.surface || '',
    tags: row.tags || '',
    content: row.content || '',
  })
  newsModalOpen.value = true
}

async function onPickSystemArticle(id: number | undefined) {
  if (!id) return
  let art = sysArticles.value.find((a) => a.id === id)
  if (!art || (!art.content && !art.content_md)) {
    try {
      const { data } = await articlesApi.get(id)
      art = data
    } catch {
      // 回落使用列表缓存
    }
  }
  if (!art) return
  newsForm.subject = art.title || ''
  const rawCover = (art.cover_url || '').trim()
  newsForm.surface = rawCover.startsWith('/') ? `${window.location.origin}${rawCover}` : rawCover
  newsForm.content = art.content || art.content_md || ''
  if (Array.isArray(art.keywords)) {
    newsForm.tags = art.keywords.map((k: any) => String(k)).slice(0, 5).join(',')
  }
}

async function submitNews() {
  if (!newsForm.subject.trim() || !newsForm.content.trim()) {
    message.warning('请填写新闻标题和正文内容')
    return
  }
  savingNews.value = true
  try {
    if (editingNewsId.value) {
      await portalB2bShopApi.updateNews(editingNewsId.value, {
        subject: newsForm.subject.trim(),
        surface: newsForm.surface.trim(),
        tags: newsForm.tags.trim(),
        content: newsForm.content,
      })
      message.success('新闻已更新')
    } else {
      await portalB2bShopApi.publishNews({
        idem_key: `news-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        source_article_id: newsForm.source_article_id,
        subject: newsForm.subject.trim(),
        surface: newsForm.surface.trim(),
        tags: newsForm.tags.trim(),
        content: newsForm.content,
      })
      message.success('新闻发布成功')
      await loadOverview()
    }
    newsModalOpen.value = false
    await loadNews(1)
  } finally {
    savingNews.value = false
  }
}

// ── 公司/账号/个人资料 ──
const savingCompany = ref(false)
const savingUser = ref(false)
const savingPerson = ref(false)
const syncingCerts = ref(false)

async function loadRemoteProfiles() {
  try {
    const [uRes, pRes] = await Promise.all([
      portalB2bShopApi.getUser().catch(() => null),
      portalB2bShopApi.getPerson().catch(() => null),
    ])
    if (uRes?.data?.data && typeof uRes.data.data === 'object') {
      const u = uRes.data.data
      if (u.qq) userEdit.qq = String(u.qq)
      if (u.sinaweibo) userEdit.sinaweibo = String(u.sinaweibo)
    }
    if (pRes?.data?.data && typeof pRes.data.data === 'object') {
      const p = pRes.data.data
      if (p.realname) personEdit.realname = String(p.realname)
      if (p.sex) personEdit.sex = String(p.sex)
      if (p.mobile) personEdit.mobile = String(p.mobile)
      if (p.msn) personEdit.msn = String(p.msn)
      if (p.txarea) personEdit.txarea = String(p.txarea)
    }
  } catch {
    // 忽略远端资料未填写时的空态
  }
}

async function syncCerts(silent = false) {
  syncingCerts.value = true
  try {
    const { data } = await portalB2bShopApi.getCerts()
    enterpriseRejectReason.value = data.enterprise_reject_reason || ''
    personalRejectReason.value = data.personal_reject_reason || ''
    await loadOverview()
    if (!silent) message.success('认证状态已同步')
  } finally {
    syncingCerts.value = false
  }
}
const companyEdit = reactive<Record<string, any>>({
  coname: '',
  shortname: '',
  categoryid: undefined as number | undefined,
  areaid: undefined as number | undefined,
  mainproduct: '',
  realname: '',
  phone: '',
  email: '',
  address: '',
  description: '',
})
const enterpriseRejectReason = ref('')
const personalRejectReason = ref('')
const userEdit = reactive({ qq: '', sinaweibo: '', user_password: '' })
const personEdit = reactive<Record<string, any>>({ realname: '', sex: 'male', mobile: '', msn: '', txarea: '' })

async function saveCompany() {
  savingCompany.value = true
  try {
    await portalB2bShopApi.updateCompany({ ...companyEdit })
    message.success('公司资料已更新')
    await loadOverview()
  } finally {
    savingCompany.value = false
  }
}

async function saveUser() {
  savingUser.value = true
  try {
    await portalB2bShopApi.updateUser({
      qq: userEdit.qq || undefined,
      sinaweibo: userEdit.sinaweibo || undefined,
      user_password: userEdit.user_password || undefined,
    })
    userEdit.user_password = ''
    message.success('账号资料已更新')
  } finally {
    savingUser.value = false
  }
}

async function savePerson() {
  savingPerson.value = true
  try {
    await portalB2bShopApi.updatePerson({ ...personEdit })
    message.success('个人资料已更新')
  } finally {
    savingPerson.value = false
  }
}

// ── 资质认证 ──
const submittingEntCert = ref(false)
const submittingPerCert = ref(false)
const loadingSpecial = ref(false)
const specialLicenses = ref<any[]>([])
const entCert = reactive({ name: '', idcard: '', license_base64: '' })
const perCert = reactive({ name: '', idcard: '', license_base64: '', license2_base64: '' })
const specialCols = [
  { title: 'ID', dataIndex: 'id', width: 80 },
  { title: '所需特许经营证', dataIndex: 'text' },
  { title: '状态', key: 'status', width: 140 },
  { title: '上传证书', key: 'action', width: 220 },
]

async function submitEnterpriseCert(isPatch: boolean) {
  if (!entCert.name.trim() || !entCert.idcard.trim() || !entCert.license_base64) {
    message.warning('请填写公司名称、统一信用代码并上传营业执照图片')
    return
  }
  submittingEntCert.value = true
  try {
    await portalB2bShopApi.submitEnterpriseCert({ ...entCert }, isPatch)
    message.success('企业认证资料已提交')
    await loadOverview()
  } finally {
    submittingEntCert.value = false
  }
}

async function submitPersonalCert(isPatch: boolean) {
  if (!perCert.name.trim() || !perCert.idcard.trim() || !perCert.license_base64 || !perCert.license2_base64) {
    message.warning('请完整填写姓名、身份证号并上传身份证正反面')
    return
  }
  submittingPerCert.value = true
  try {
    await portalB2bShopApi.submitPersonalCert({ ...perCert }, isPatch)
    message.success('个人认证资料已提交')
    await loadOverview()
  } finally {
    submittingPerCert.value = false
  }
}

async function loadSpecialLicenses() {
  loadingSpecial.value = true
  try {
    const { data } = await portalB2bShopApi.listSpecialLicenses()
    specialLicenses.value = data.items || []
  } finally {
    loadingSpecial.value = false
  }
}

function onUploadSpecial(id: number | string, ev: Event) {
  onPickBase64(ev, async (b64) => {
    await portalB2bShopApi.uploadSpecialLicense(id, b64)
    message.success('特许经营证已提交')
    loadSpecialLicenses()
  })
}

// ── 装修与相册 ──
const savingTdk = ref(false)
const savingLook = ref(false)
const tdkForm = reactive({ seo_title: '', seo_keyword: '', seo_description: '' })
const lookForm = reactive<{ url: string; itype: 'logo' | 'image' }>({ url: '', itype: 'logo' })

async function saveTDK() {
  savingTdk.value = true
  try {
    await portalB2bShopApi.updateTDK({ ...tdkForm })
    message.success('商铺 TDK 已更新')
  } finally {
    savingTdk.value = false
  }
}

async function saveLook() {
  if (!lookForm.url.trim()) {
    message.warning('请输入完整图片 URL')
    return
  }
  savingLook.value = true
  try {
    await portalB2bShopApi.updateLook({ ...lookForm })
    message.success('已提交黄页88审核')
  } finally {
    savingLook.value = false
  }
}

const loadingAlbums = ref(false)
const creatingAlbum = ref(false)
const loadingAlbumImgs = ref(false)
const albums = ref<any[]>([])
const newAlbumName = ref('')
const selectedAlbumId = ref(0)
const albumImages = ref<any[]>([])
const uploadImgTag = ref('')
const renameAlbumOpen = ref(false)
const updatingAlbum = ref(false)
const renameAlbumForm = reactive({ id: 0, name: '', description: '' })

function openRenameAlbum(item: any) {
  renameAlbumForm.id = Number(item.id || item.albumid || 0)
  renameAlbumForm.name = String(item.name || '')
  renameAlbumForm.description = String(item.description || '')
  renameAlbumOpen.value = true
}

async function submitUpdateAlbum() {
  if (!renameAlbumForm.id || !renameAlbumForm.name.trim()) {
    message.warning('请输入相册名称')
    return
  }
  updatingAlbum.value = true
  try {
    await portalB2bShopApi.updateAlbum(renameAlbumForm.id, {
      name: renameAlbumForm.name.trim(),
      description: renameAlbumForm.description.trim(),
      isopen: '1',
    })
    message.success('相册已更新')
    renameAlbumOpen.value = false
    loadAlbums()
  } finally {
    updatingAlbum.value = false
  }
}

async function loadAlbums() {
  loadingAlbums.value = true
  try {
    const { data } = await portalB2bShopApi.listAlbums()
    albums.value = data.items || []
  } finally {
    loadingAlbums.value = false
  }
}

async function createAlbum() {
  if (!newAlbumName.value.trim()) {
    message.warning('请输入相册名称')
    return
  }
  creatingAlbum.value = true
  try {
    await portalB2bShopApi.createAlbum({ name: newAlbumName.value.trim(), isopen: '1' })
    newAlbumName.value = ''
    message.success('相册已创建')
    loadAlbums()
  } finally {
    creatingAlbum.value = false
  }
}

async function selectAlbum(id: number) {
  selectedAlbumId.value = id
  loadingAlbumImgs.value = true
  try {
    const { data } = await portalB2bShopApi.listAlbumImages(id, 20)
    albumImages.value = data.items || []
  } finally {
    loadingAlbumImgs.value = false
  }
}

function onUploadAlbumImage(ev: Event) {
  onPickBase64(ev, async (b64) => {
    await portalB2bShopApi.uploadAlbumImages(selectedAlbumId.value, [
      { data_base64: b64, tag: uploadImgTag.value.trim() || '企业图片' },
    ])
    message.success('图片已上传至黄页88相册')
    selectAlbum(selectedAlbumId.value)
  })
}

// ── 消费记录 ──
const loadingOrders = ref(false)
const orders = ref<B2BOrder[]>([])
const orderTotal = ref(0)
const orderPage = ref(1)
const orderCols = [
  { title: '订单 ID', dataIndex: 'id', width: 80 },
  { title: '业务类型', key: 'biz_type', width: 120 },
  { title: '消费金额', key: 'gross', width: 120 },
  { title: '状态', key: 'status', width: 110 },
  { title: '备注', dataIndex: 'error_msg', ellipsis: true },
  { title: '时间', key: 'created_at', width: 170 },
]

function orderStatusColor(s: string) {
  return ({ succeeded: 'green', refunded: 'orange', paid: 'blue', unknown: 'red' } as Record<string, string>)[s] || 'default'
}
function orderStatusLabel(s: string) {
  return ({ succeeded: '成功', refunded: '已退款', paid: '处理中', unknown: '状态未知' } as Record<string, string>)[s] || s
}

async function loadOrders(page = 1) {
  orderPage.value = page
  loadingOrders.value = true
  try {
    const { data } = await portalB2bShopApi.listOrders({ page, page_size: 20 })
    orders.value = data.items || []
    orderTotal.value = data.total || 0
  } finally {
    loadingOrders.value = false
  }
}

function hydrateShopForms(shop: B2BOverview['shop']) {
  if (!shop) return
  tdkForm.seo_title = shop.seo_title || ''
  tdkForm.seo_keyword = shop.seo_keyword || ''
  tdkForm.seo_description = shop.seo_description || ''
  lookForm.url = shop.logo_url || ''
  entCert.name = shop.company_name || ''
  let payload: Record<string, any> = {}
  if (typeof shop.company_payload_json === 'string' && shop.company_payload_json) {
    try { payload = JSON.parse(shop.company_payload_json) } catch { payload = {} }
  } else if (shop.company_payload_json && typeof shop.company_payload_json === 'object') {
    payload = shop.company_payload_json
  }
  Object.assign(companyEdit, {
    coname: payload.coname || shop.company_name || '',
    shortname: payload.shortname || '',
    categoryid: Number(payload.categoryid || shop.category_id || 0) || undefined,
    areaid: Number(payload.areaid || shop.area_id || 0) || undefined,
    mainproduct: payload.mainproduct || '',
    realname: payload.realname || '',
    phone: payload.phone || '',
    email: payload.email || '',
    address: payload.address || '',
    description: payload.description || '',
  })
}

async function loadOverview() {
  if (authStore.tenant?.b2b_shop_enabled !== 1) return
  loading.value = true
  try {
    const { data } = await portalB2bShopApi.overview()
    overview.value = data
    if (data.shop?.status === 'active') {
      hydrateShopForms(data.shop)
      loadNews(1)
    }
  } finally {
    loading.value = false
  }
}

watch(activeTab, (k) => {
  if (k === 'company') loadRemoteProfiles()
  if (k === 'certs') {
    syncCerts(true).catch(() => undefined)
    loadSpecialLicenses()
  }
  if (k === 'decor') loadAlbums()
  if (k === 'orders') loadOrders(1)
})

onMounted(() => {
  loadOverview()
})
</script>

<style scoped>
.b2b-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 16px;
}
.b2b-title {
  margin: 0;
  font-size: 20px;
  font-weight: 600;
}
.b2b-sub {
  margin-top: 4px;
  font-size: 13px;
  color: var(--ink-3, #64748b);
}
.shop-summary {
  padding: 10px 14px;
  border-radius: 8px;
  background: var(--surface-2, #f8fafc);
  border: 1px solid var(--line, #e2e8f0);
}
.toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.meta {
  font-size: 12px;
  color: var(--ink-3, #64748b);
}
.album-selected {
  background: rgba(37, 99, 235, 0.08);
  font-weight: 600;
}
.img-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(110px, 1fr));
  gap: 10px;
}
.img-card {
  border: 1px solid var(--line, #e2e8f0);
  border-radius: 6px;
  overflow: hidden;
  text-align: center;
}
.img-card img {
  width: 100%;
  height: 84px;
  object-fit: cover;
  display: block;
}
.img-tag {
  font-size: 11px;
  padding: 4px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.mb-2 { margin-bottom: 8px; }
.mb-3 { margin-bottom: 12px; }
.mb-4 { margin-bottom: 16px; }
</style>
