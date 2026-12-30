<template>
  <div class="page-wrap">
    <PageHeader
      eyebrow="04 内容发布"
      title="网站发布"
      subtitle="选择默认网站分类，管理自有网站，查看每篇文章的发布结果。"
    />

    <a-card>
      <a-tabs v-model:active-key="activeTab">
        <!-- ── Tab 1:站点配置 ─────────────────────────────────── -->
        <a-tab-pane key="sites" tab="站点配置">
          <a-card v-if="platform" size="small" class="mb-3" title="城市行业站群">
            <template #extra><a-tag color="green">{{ platform.environment === 'production' ? '正式发布' : '本地预览' }}</a-tag></template>
            <p>发文时直接选择网站分类，每篇文章自动分配到一个站点。以下偏好可选，不占用自有网站名额。</p>
            <a-form layout="vertical">
              <a-row :gutter="16">
                <a-col :xs="24" :md="8">
                  <a-form-item label="默认网站分类">
                    <a-select v-model:value="defaultCategory" allow-clear placeholder="发文时选择" :options="categoryOptions" />
                  </a-form-item>
                </a-col>
                <a-col :xs="24" :md="16">
                  <a-form-item label="优先站点（可多选）">
                    <a-select v-model:value="preferred" mode="multiple" allow-clear :max-tag-count="3"
                      :loading="catalogLoading" :options="platformChoices" :filter-option="filterByLabel"
                      placeholder="搜索城市或行业，留空使用全部站点" @focus="loadPlatformChoices" />
                  </a-form-item>
                </a-col>
              </a-row>
              <a-button type="primary" :loading="savingPrefs" @click="savePrefs">保存发布偏好</a-button>
              <span class="text-xs text-gray-400" style="margin-left:12px">城市明确时优先匹配当地站点。已保存任务的分类保持不变。</span>
            </a-form>
          </a-card>
          <div class="flex-between mb-3">
            <span class="text-gray-400 text-xs">
              <template v-if="siteLimit > 0">已配 {{ rows.length }} / 上限 {{ siteLimit }} 个;</template>
              自有网站添加后请先测试连接。
            </span>
            <a-button type="primary" :disabled="limitReached" @click="onCreate">
              <template #icon><i class="i-mdi-plus" /></template>
              添加站点
            </a-button>
          </div>

          <a-table
            :columns="siteColumns"
            :data-source="rows"
            :loading="loading"
            row-key="id"
            :pagination="false"
            :locale="{ emptyText: platform ? '暂未添加自有网站。城市行业站群已可直接使用。' : '点击「添加站点」接入网站' }"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'name'">
                <div>{{ record.name }}</div>
                <a v-if="record.home_url" class="text-xs" :href="record.home_url" target="_blank" rel="noopener">{{ record.home_url }}</a>
              </template>
              <template v-else-if="column.key === 'type'">
                <a-tag :color="typeColor(record.site_type)">{{ typeLabel(record.site_type) }}</a-tag>
                <div v-if="isCmsType(record.site_type) && record.cms_category_name" class="text-xs text-gray-400">
                  栏目:{{ record.cms_category_name }}
                </div>
                <div v-else-if="isCmsType(record.site_type)" class="text-xs" style="color: var(--g-warning, #faad14)">未选栏目</div>
                <div
                  v-else-if="record.site_type === 'webhook' && (record.cms_category_name || record.cms_category_id)"
                  class="text-xs text-gray-400"
                >
                  栏目:{{ record.cms_category_name || record.cms_category_id }}
                </div>
              </template>
              <template v-else-if="column.key === 'mode'">
                <a-tag v-if="record.site_type === 'city_cluster'" :color="record.cluster_environment === 'production' ? 'orange' : 'blue'">{{ record.cluster_environment === 'production' ? '正式发布' : '本地预览' }}</a-tag>
                <a-tag v-else :bordered="false">{{ record.publish_status === 'draft' ? '存草稿' : '直接发布' }}</a-tag>
                <a-tag :bordered="false">{{ record.image_mode === 'link' ? '图片外链' : '图片上传' }}</a-tag>
                <a-tag v-if="record.daily_limit > 0" :bordered="false">日限 {{ record.daily_limit }}</a-tag>
              </template>
              <template v-else-if="column.key === 'test'">
                <template v-if="record.last_test_at">
                  <a-tag :color="record.last_test_ok === 1 ? 'green' : 'red'">
                    {{ record.last_test_ok === 1 ? '连接正常' : '连接失败' }}
                  </a-tag>
                  <div class="text-xs text-gray-400">{{ fmtTime(record.last_test_at) }}</div>
                </template>
                <span v-else class="text-xs text-gray-400">未测试</span>
              </template>
              <template v-else-if="column.key === 'enabled'">
                <a-switch :checked="record.enabled === 1" @change="(c: boolean) => onToggle(record, c)" />
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space>
                  <a-button type="link" size="small" :loading="testingId === record.id" @click="onTest(record)">测试连接</a-button>
                  <a-popconfirm v-if="record.site_type !== 'city_cluster'" title="发送一篇接入测试稿到该站点(存草稿)？" @confirm="onTestPublish(record)">
                    <a-button type="link" size="small" :loading="testPubId === record.id">发测试稿</a-button>
                  </a-popconfirm>
                  <a-button type="link" size="small" @click="onEdit(record)">编辑</a-button>
                  <a-popconfirm title="确认删除该站点？已产生的发布记录会保留。" @confirm="onDelete(record)">
                    <a-button type="link" size="small" danger>删除</a-button>
                  </a-popconfirm>
                </a-space>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- ── Tab 2:发布记录 ─────────────────────────────────── -->
        <a-tab-pane key="records" tab="发布记录">
          <div class="flex-between mb-3">
            <a-space>
              <a-select
                v-model:value="recSiteFilter" allow-clear placeholder="按站点筛选" style="width: 200px"
                :options="[...categoryOptions, ...rows.map((s) => ({ value: s.id, label: s.name }))]" @change="reloadRecords(1)"
              />
              <a-select
                v-model:value="recStatusFilter" allow-clear placeholder="按状态筛选" style="width: 140px"
                :options="Object.entries(RECORD_STATUS_LABELS).map(([v, l]) => ({ value: v, label: l }))"
                @change="reloadRecords(1)"
              />
            </a-space>
            <a-space>
              <a-button size="small" :disabled="recordsLoading || !records.some(item => !isPreview(item) && linkAddress(item))" @click="copyPublishedLinks(records)">复制本页发布链接</a-button>
              <a-button size="small" @click="reloadRecords()">
                <template #icon><i class="i-mdi-refresh" /></template>
                刷新
              </a-button>
            </a-space>
          </div>
          <a-table
            :columns="recordColumns"
            :data-source="records"
            :loading="recordsLoading"
            row-key="id"
            size="small"
            :pagination="{ current: recPage, pageSize: REC_PAGE_SIZE, total: recTotal, showSizeChanger: false }"
            :locale="{ emptyText: '还没有发布记录。可在文章列表点击「发官网」，或在批量生成和自动任务中选择「网站发布」。' }"
            @change="onRecordsTableChange"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'article_id'">
                <router-link v-if="record.article_title" :to="{name:'article-detail',params:{id:record.article_id}}">{{ record.article_title }}</router-link>
                <span v-else>文章 #{{ record.article_id }}</span>
              </template>
              <template v-else-if="column.key === 'site'">
                {{ record.extra?.cluster?.siteName || record.extra?.site_name || siteNameOf(record.account_id) }}
                <div v-if="record.extra?.cluster?.jobId" class="text-xs text-gray-400">{{ record.extra.cluster.matchReason }} · 任务 #{{ record.extra.cluster.jobId }}</div>
              </template>
              <template v-else-if="column.key === 'status'">
                <a-tag :color="recStatusColor(record.status)">{{ record.status === 'success' && record.extra?.cluster?.environment === 'preview' ? '预览已生成' : record.error_code === 'cluster_building' ? '等待构建' : RECORD_STATUS_LABELS[record.status] || record.status }}</a-tag>
                <div v-if="record.status === 'pending' && record.error_code !== 'cluster_building' && record.extra?.next_retry_at" class="text-xs text-gray-400">
                  重试中(第 {{ (record.extra?.attempts || 0) + 1 }} 次,{{ fmtTime(record.extra.next_retry_at) }} 后)
                </div>
              </template>
              <template v-else-if="column.key === 'result'">
                <WebsiteLink v-if="record.status !== 'failed'" :item="record" />
                <span v-else-if="record.error_message" class="text-xs" style="color: var(--g-danger, #ff4d4f)">{{ record.error_message }}</span>
                <span v-else class="text-gray-400 text-xs">—</span>
              </template>
              <template v-else-if="column.key === 'created_at'">
                {{ fmtTime(record.created_at) }}
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-button v-if="record.status === 'failed'" type="link" size="small" @click="onRetry(record)">重试</a-button>
              </template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </a-card>

    <!-- ── 新建 / 编辑站点 ─────────────────────────────────── -->
    <a-modal
      v-model:open="editorOpen"
      :title="editing.id ? '编辑站点' : '添加站点'"
      width="680px"
      ok-text="保存"
      cancel-text="取消"
      :confirm-loading="saving"
      :destroy-on-close="true"
      @ok="onSave"
    >
      <a-form layout="vertical">
        <a-form-item label="接入类型" required>
          <a-radio-group v-model:value="editing.site_type" @change="resetConnectionFields" button-style="solid" :disabled="!!editing.id">
            <a-radio-button value="wordpress">WordPress</a-radio-button>
            <a-radio-button value="pbootcms">PbootCMS</a-radio-button>
            <a-radio-button value="eyoucms">EyouCMS</a-radio-button>
            <a-radio-button value="webhook">通用 Webhook</a-radio-button>
            <a-radio-button v-if="!platform" value="city_cluster">城市行业站群</a-radio-button>
          </a-radio-group>
          <div class="hint">
            <template v-if="editing.site_type === 'wordpress'">
              适合现成 WordPress 站:零开发,用 WP 自带「应用密码」认证(后台 → 用户 → 应用密码 生成,可随时吊销)。
            </template>
            <template v-else-if="editing.site_type === 'city_cluster'">按城市和行业自动选站，每篇只发布一次。正式环境将直接上线。</template>
            <template v-else-if="isCmsType(editing.site_type)">
              适合 {{ typeLabel(editing.site_type) }} 建的站:下载我方接入插件上传到网站根目录即可,无需改代码、无需后台账号。
            </template>
            <template v-else>
              适合自研网站/其它系统:我们把文章 POST 到你的接收地址(HMAC-SHA256 签名),接收端按协议入库即可。
            </template>
            <template v-if="editing.id">接入类型不可修改,如需更换请删除后重建。</template>
          </div>
        </a-form-item>

        <a-row :gutter="16">
          <a-col :span="editing.site_type === 'city_cluster' ? 24 : 12">
            <a-form-item label="站点名称" required>
              <a-input v-model:value="editing.name" placeholder="如:公司官网 / 行业博客A" :maxlength="120" />
            </a-form-item>
          </a-col>
          <a-col v-if="editing.site_type !== 'city_cluster'" :span="12">
            <a-form-item label="站点首页（可选）">
              <a-input v-model:value="editing.home_url" placeholder="https://www.example.com" />
            </a-form-item>
          </a-col>
        </a-row>

        <template v-if="editing.site_type === 'city_cluster'">
          <a-form-item label="发布环境" required>
            <a-radio-group v-model:value="editing.cluster_environment" :disabled="!!editing.id">
              <a-radio-button value="preview">本地预览</a-radio-button>
              <a-radio-button value="production">正式发布</a-radio-button>
            </a-radio-group>
          </a-form-item>
          <a-form-item label="站群服务根地址" required>
            <a-input v-model:value="editing.wh_url" :disabled="!!editing.id" :placeholder="editing.cluster_environment === 'preview' ? 'http://127.0.0.1:8777' : 'https://publish.example.com'" />
          </a-form-item>
          <a-form-item label="站群专用令牌" :required="!editing.id">
            <a-input-password v-model:value="editing.wh_secret" autocomplete="new-password" :placeholder="editingHasCredential ? '已配置，留空保持原值' : '在站群后台按 GEO 实例和企业 ID 生成'" />
          </a-form-item>
          <a-form-item label="默认候选站点">
            <a-select v-model:value="editing.cluster_sites" mode="tags" :options="clusterChoices" :filter-option="filterByLabel"
              :max-tag-count="4" placeholder="输入站点键，如 beijing-it-tech，按回车添加" />
            <div class="hint">留空时从完整目录中选站。保存并测试连接后，重新编辑可按城市或行业搜索。明确地域的稿件会自动匹配预设外的对应站点。</div>
          </a-form-item>
        </template>
        <template v-else-if="editing.site_type === 'wordpress'">
          <a-form-item label="WordPress 站点地址" required>
            <a-input v-model:value="editing.wp_base_url" placeholder="https://blog.example.com(不带 /wp-admin)" />
          </a-form-item>
          <a-row :gutter="16">
            <a-col :span="12">
              <a-form-item label="用户名" required>
                <a-input v-model:value="editing.wp_username" placeholder="WP 后台登录用户名" />
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="应用密码" :required="!editing.id">
                <a-input-password
                  v-model:value="editing.wp_app_password"
                  :placeholder="editing.id && editingHasCredential ? '已配置,留空表示不修改' : 'xxxx xxxx xxxx xxxx(WP 后台生成)'"
                />
              </a-form-item>
            </a-col>
          </a-row>
          <a-row :gutter="16">
            <a-col :span="12">
              <a-form-item label="默认分类(可选)">
                <a-select
                  v-if="wpCats.length"
                  v-model:value="editing.wp_category_id"
                  :options="[{ value: 0, label: '对方站默认分类' }, ...wpCats.map((c) => ({ value: c.id, label: c.name }))]"
                  show-search :filter-option="filterByLabel"
                />
                <a-input-number v-else v-model:value="editing.wp_category_id" :min="0" :precision="0" style="width: 100%" placeholder="分类 ID,0=默认" />
                <div class="hint">保存后点列表里的「测试连接」可拉取远端分类,回来这里就能下拉选。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="默认标签(可选)">
                <a-input v-model:value="editing.wp_tags" placeholder="逗号分隔,如:行业资讯,公司动态" />
              </a-form-item>
            </a-col>
          </a-row>
        </template>

        <!-- PbootCMS / EyouCMS 接入插件专属 -->
        <template v-else-if="isCmsType(editing.site_type)">
          <a-alert type="info" show-icon class="mb-3" :message="`${typeLabel(editing.site_type)} 接入步骤`">
            <template #description>
              ① 保存站点后点「下载接入插件」(插件已内置本站点的通信密钥);
              ② 把插件文件上传到网站<b>根目录</b>(与 index.php 同级);
              ③ 回来点「测试连接」拉取栏目,再编辑选定「默认栏目」;
              ④ 「发测试稿」验证全链路。插件仅响应带正确签名的请求,不影响网站其它功能。
              <div class="mt-2">
                <a-button size="small" :disabled="!editing.id" :loading="pluginDownloading" @click="onDownloadPlugin">
                  <template #icon><i class="i-mdi-download" /></template>
                  下载接入插件
                </a-button>
                <span v-if="!editing.id" class="hint" style="display: inline; margin-left: 8px">先保存站点,再回来下载(需先生成通信密钥)</span>
              </div>
            </template>
          </a-alert>
          <a-form-item label="插件地址" required>
            <a-input v-model:value="editing.wh_url" :placeholder="`https://www.example.com/${PLUGIN_FILENAME}`" />
            <div class="hint">插件上传到网站根目录后的访问地址;若放到了子目录,按实际路径填。</div>
          </a-form-item>
          <a-row :gutter="16">
            <a-col :span="12">
              <a-form-item label="通信密钥" :required="!editing.id">
                <a-input-password
                  v-model:value="editing.wh_secret"
                  :placeholder="editing.id && editingHasCredential ? '已配置,留空表示不修改' : '点右侧「随机生成」'"
                >
                  <template #addonAfter>
                    <a class="gen-secret" @click="genSecret">随机生成</a>
                  </template>
                </a-input-password>
                <div class="hint">下载的插件会自动内置同一密钥;修改密钥后需保存并重新下载、上传插件。</div>
              </a-form-item>
            </a-col>
            <a-col :span="12">
              <a-form-item label="默认栏目" required>
                <a-select
                  v-model:value="editing.cms_category_id"
                  :options="cmsCatOptions"
                  :placeholder="cmsCatOptions.length ? '选择文章要发到的栏目' : '先「测试连接」拉取栏目'"
                  :disabled="!cmsCatOptions.length"
                  show-search :filter-option="filterByLabel"
                  @change="onCmsCategoryChange"
                />
                <div class="hint">发过去的文章会挂到该栏目;保存后点列表里的「测试连接」即可拉取。</div>
              </a-form-item>
            </a-col>
          </a-row>
        </template>

        <!-- Webhook 专属 -->
        <template v-else>
          <a-form-item label="接收地址" required>
            <a-input v-model:value="editing.wh_url" placeholder="https://www.example.com/api/geo-receive(建议 https)" />
          </a-form-item>
          <a-row :gutter="16">
            <a-col :span="12">
              <a-form-item label="签名密钥" :required="!editing.id">
                <a-input-password
                  v-model:value="editing.wh_secret"
                  :placeholder="editing.id && editingHasCredential ? '已配置,留空表示不修改' : '双方共享的签名密钥'"
                />
              </a-form-item>
            </a-col>
            <a-col :span="6">
              <a-form-item label="内容格式">
                <a-radio-group v-model:value="editing.wh_format">
                  <a-radio-button value="html">HTML</a-radio-button>
                  <a-radio-button value="markdown">Markdown</a-radio-button>
                </a-radio-group>
              </a-form-item>
            </a-col>
            <a-col :span="6">
              <a-form-item label="超时(秒)">
                <a-input-number v-model:value="editing.wh_timeout_sec" :min="5" :max="60" :precision="0" style="width: 100%" />
              </a-form-item>
            </a-col>
          </a-row>
          <a-form-item label="默认栏目(可选)">
            <a-select
              v-if="cmsCats.length"
              :value="editing.cms_category_id || undefined"
              :options="cmsCatOptions"
              allow-clear
              show-search
              :filter-option="filterByLabel"
              placeholder="选择默认栏目(留空则使用对方官网默认栏目)"
              @change="onWebhookCategoryChange"
            />
            <a-input
              v-else
              v-model:value="editing.cms_category_id"
              allow-clear
              placeholder="栏目 ID(留空则使用对方官网默认栏目)"
              @input="editing.cms_category_name = ''"
            />
            <div class="hint">保存后点列表里的「测试连接」，若接收端支持返回栏目列表，回来这里即可下拉选择；留空则使用对方官网默认栏目。</div>
          </a-form-item>
          <a-form-item label="自定义请求头(可选)">
            <div v-for="(h, i) in whHeaderRows" :key="i" class="hdr-row">
              <a-input v-model:value="h.k" placeholder="Header 名称" style="width: 40%" />
              <a-input v-model:value="h.v" placeholder="值" style="width: 48%" />
              <a-button type="text" danger @click="whHeaderRows.splice(i, 1)">删</a-button>
            </div>
            <a-button size="small" type="dashed" @click="whHeaderRows.push({ k: '', v: '' })">
              <template #icon><i class="i-mdi-plus" /></template>
              加一个请求头
            </a-button>
            <div class="hint">应对你方网关的额外要求(如固定 token);签名头 X-Geo-Timestamp / X-Geo-Signature 由系统追加,不会被覆盖。</div>
          </a-form-item>
          <a-alert
            type="info" show-icon class="mb-3"
            message="接收端协议"
            description="我们 POST JSON {type:'article.publish', article:{title, content_html/content_md, summary, cover, images, keywords, publish_status, source_id}};签名 = hex(HMAC-SHA256(密钥, 时间戳 + '.' + 请求体)),放 X-Geo-Signature 头。接收端校验后回 200 + {ok:true, url:'文章地址'}。「测试连接」会发 type:'ping' 探活。详询服务方获取接入文档与示例代码。"
          />
        </template>

        <!-- 通用发布选项 -->
        <a-row :gutter="16">
          <a-col v-if="editing.site_type !== 'city_cluster'" :span="8">
            <a-form-item label="发布状态">
              <a-radio-group v-model:value="editing.publish_status">
                <a-radio-button value="publish">直接发布</a-radio-button>
                <a-radio-button value="draft">存草稿</a-radio-button>
              </a-radio-group>
              <div class="hint">想在自己后台再审一道就选「存草稿」。</div>
            </a-form-item>
          </a-col>
          <a-col v-if="editing.site_type !== 'city_cluster'" :span="8">
            <a-form-item label="图片处理">
              <a-radio-group v-model:value="editing.image_mode">
                <a-radio-button value="upload">传对方站</a-radio-button>
                <a-radio-button value="link">保留外链</a-radio-button>
              </a-radio-group>
              <div class="hint">「传对方站」最稳(WP 进媒体库 / Webhook 内联字节);「保留外链」依赖本平台图床可访问。</div>
            </a-form-item>
          </a-col>
          <a-col :span="8">
            <a-form-item label="每日发布上限">
              <a-input-number v-model:value="editing.daily_limit" :min="0" :precision="0" style="width: 100%" placeholder="0 = 不限" />
              <div class="hint">防自动任务把站点刷爆;0=不限。</div>
            </a-form-item>
          </a-col>
        </a-row>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup lang="ts">
import WebsiteLink from './WebsiteLink.vue'
import { copyPublishedLinks, isPreview, isWaiting, linkAddress, usePublicationRefresh } from './websiteLinks'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { message, Modal } from 'ant-design-vue'
import PageHeader from '@/components/PageHeader.vue'
import { useAuthStore } from '@/stores/auth'
import { formatDateTimeMinute } from '@/utils/dateTime'
import {
  customSitesApi,
  isCmsType,
  RECORD_STATUS_LABELS,
  type ClusterPlatform,
  type CustomSite,
  type CustomSiteRecord,
  type CustomSiteSaveReq,
} from '@/api/customSites'

// CMS 接入插件在客户站点上的建议文件名(服务端下载响应同名;客户放子目录则自行改「插件地址」)。
const PLUGIN_FILENAME = 'geo-connector.php'

const auth = useAuthStore()
const activeTab = ref('sites')
const platform = ref<ClusterPlatform>()
const defaultCategory = ref<number>()
const preferred = ref<string[]>([])
const categoryOptions = computed(() => platform.value?.categories.map(c => ({value:c.id,label:c.name})) || [])
const platformChoices = ref<{value:string; label:string}[]>([])
const savingPrefs = ref(false)
const catalogLoading = ref(false)
async function loadPlatformChoices() {
  if (catalogLoading.value || platformChoices.value.length) return
  catalogLoading.value = true
  try { platformChoices.value = (await customSitesApi.clusterChoices()).data.choices }
  catch { message.error('暂时无法加载优先站点，请重试') }
  finally { catalogLoading.value = false }
}
async function savePrefs() {
  savingPrefs.value = true
  try {
    await customSitesApi.setPreference({category_id:defaultCategory.value || 0,sites:preferred.value})
    message.success('已保存发布偏好')
  } catch { message.error('保存失败，请检查站点后重试') }
  finally { savingPrefs.value = false }
}

// ── 站点列表 ──
const rows = ref<CustomSite[]>([])
const loading = ref(false)
const siteLimit = computed(() => auth.tenant?.custom_site_limit ?? 0)
const limitReached = computed(() => siteLimit.value > 0 && rows.value.length >= siteLimit.value)

const siteColumns = [
  { title: '序号', dataIndex: 'seq_no', key: 'seq_no', width: 64 },
  { title: '站点', key: 'name' },
  { title: '类型', key: 'type', width: 110 },
  { title: '发布选项', key: 'mode', width: 230 },
  { title: '最近测试', key: 'test', width: 130 },
  { title: '启用', key: 'enabled', width: 70 },
  { title: '操作', key: 'actions', width: 280 },
]

const TYPE_META: Record<string, { label: string; color: string }> = {
  wordpress: { label: 'WordPress', color: 'blue' },
  pbootcms: { label: 'PbootCMS', color: 'cyan' },
  eyoucms: { label: 'EyouCMS', color: 'geekblue' },
  city_cluster: { label: '城市行业站群', color: 'green' },
  webhook: { label: 'Webhook', color: 'purple' },
}
function typeLabel(t: string) {
  return TYPE_META[t]?.label || t
}
function typeColor(t: string) {
  return TYPE_META[t]?.color || 'default'
}
const fmtTime = (value: string) => formatDateTimeMinute(value)
function filterByLabel(input: string, opt: { label?: string }) {
  return (opt.label || '').toLowerCase().includes(input.toLowerCase())
}

async function reload() {
  loading.value = true
  try {
    const { data } = await customSitesApi.list()
    rows.value = data.items || []
    platform.value = data.cluster || undefined
    defaultCategory.value = data.cluster?.preference.category_id || undefined
    preferred.value = data.cluster?.preference.sites || []
    if (preferred.value.length) void loadPlatformChoices()
  } finally {
    loading.value = false
  }
}

// ── 新建 / 编辑 ──
const editorOpen = ref(false)
const saving = ref(false)
const editingHasCredential = ref(false)
const wpCats = ref<{ id: number; name: string }[]>([])
const cmsCats = ref<{ id: string; name: string }[]>([])
const catsSiteId = ref(0) // wpCats/cmsCats 属于哪个站点(最近一次测试连接的)
const whHeaderRows = ref<{ k: string; v: string }[]>([])
const defaultEditing = (): CustomSiteSaveReq => ({
  name: '',
  home_url: '',
  site_type: 'wordpress',
  cluster_environment: 'preview',
  cluster_sites: [],
  publish_status: 'publish',
  image_mode: 'upload',
  daily_limit: 0,
  wp_base_url: '',
  wp_username: '',
  wp_app_password: '',
  wp_category_id: 0,
  wp_tags: '',
  wh_url: '',
  wh_secret: '',
  wh_format: 'html',
  wh_timeout_sec: 15,
  cms_category_id: '',
  cms_category_name: '',
})
const editing = reactive<CustomSiteSaveReq>(defaultEditing())

// 默认栏目下拉:测试连接拉回的栏目 ∪ 当前已选(没拉过也能回显已保存的选择)。
const cmsCatOptions = computed(() => {
  const opts = cmsCats.value.map((c) => ({ value: c.id, label: c.name }))
  const cur = editing.cms_category_id
  if (cur && !opts.some((o) => o.value === cur)) {
    opts.unshift({ value: cur, label: editing.cms_category_name || `栏目 ${cur}` })
  }
  return opts
})

function onCmsCategoryChange(v: unknown) {
  const hit = cmsCatOptions.value.find((o) => o.value === v)
  editing.cms_category_name = hit?.label || ''
}

function onWebhookCategoryChange(v: unknown) {
  const id = typeof v === 'string' ? v : ''
  editing.cms_category_id = id
  if (!id) {
    editing.cms_category_name = ''
    return
  }
  const hit = cmsCatOptions.value.find((o) => o.value === id)
  editing.cms_category_name = hit?.label || ''
}

// 随机生成通信密钥(32 字节 hex;浏览器密码学随机源)。
function genSecret() {
  const buf = new Uint8Array(32)
  crypto.getRandomValues(buf)
  editing.wh_secret = Array.from(buf, (b) => b.toString(16).padStart(2, '0')).join('')
  message.success('已生成随机密钥,保存后下载插件即自动内置')
}

// 下载接入插件(服务端注入该站点已保存的通信密钥)。
const pluginDownloading = ref(false)
async function onDownloadPlugin() {
  if (!editing.id || pluginDownloading.value) return
  pluginDownloading.value = true
  try {
    const resp = await customSitesApi.downloadPlugin(editing.id)
    const blob = new Blob([resp.data as unknown as ArrayBuffer], { type: 'application/octet-stream' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = PLUGIN_FILENAME
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(url)
    message.success(`插件已下载,请上传到网站根目录(与 index.php 同级)`)
  } catch {
    message.error('下载失败:请确认站点已保存且通信密钥已配置')
  } finally {
    pluginDownloading.value = false
  }
}

const clusterChoices = ref<{ value: string; label: string }[]>([])
function resetConnectionFields() {
  editing.wh_url = ''
  editing.wh_secret = ''
  editing.wp_app_password = ''
  editing.cluster_sites = []
  editing.cluster_environment = 'preview'
  whHeaderRows.value = []
}
function resetEditing(src?: CustomSite) {
  Object.assign(editing, defaultEditing())
  delete editing.id
  editingHasCredential.value = false
  // 「测试连接」拉回的远端分类/栏目与站点绑定:编辑同一站点时保留(测试→编辑→下拉选,
  // 这正是设计的主流程);换站点/新建才清,防止上一个站的栏目错配进来。
  if (!src || src.id !== catsSiteId.value) {
    clusterChoices.value = []
    wpCats.value = []
    cmsCats.value = []
  }
  whHeaderRows.value = []
  if (src) {
    editing.id = src.id
    editing.name = src.name
    editing.home_url = src.home_url
    editing.site_type = src.site_type
    editing.cluster_environment = src.cluster_environment || 'preview'
    editing.cluster_sites = [...(src.cluster_sites || [])]
    editing.publish_status = src.publish_status
    editing.image_mode = src.image_mode
    editing.daily_limit = src.daily_limit
    editing.wp_base_url = src.wp_base_url
    editing.wp_username = src.wp_username
    editing.wp_category_id = src.wp_category_id
    editing.wp_tags = src.wp_tags
    editing.wh_url = src.wh_url
    editing.wh_format = src.wh_format
    editing.wh_timeout_sec = src.wh_timeout_sec
    editing.cms_category_id = src.cms_category_id || ''
    editing.cms_category_name = src.cms_category_name || ''
    editingHasCredential.value = src.has_credential
    whHeaderRows.value = Object.entries(src.wh_headers || {}).map(([k, v]) => ({ k, v }))
  }
}
function onCreate() {
  resetEditing()
  editorOpen.value = true
}
function onEdit(s: CustomSite) {
  resetEditing(s)
  editorOpen.value = true
}

async function onSave() {
  if (!editing.name?.trim()) {
    message.warning('请填写站点名称')
    return
  }
  if (isCmsType(editing.site_type) && !editing.wh_url?.trim()) {
    message.warning(`请填写插件地址(插件上传到网站根目录后即 https://你的域名/${PLUGIN_FILENAME})`)
    return
  }
  saving.value = true
  try {
    const payload: CustomSiteSaveReq = { ...editing }
    if (payload.site_type === 'city_cluster') {
      payload.home_url = ''
      payload.image_mode = 'upload'
      payload.publish_status = 'publish'
    }
    // 自定义请求头行 → 对象(去空行);仅 webhook 有意义。
    if (editing.site_type === 'webhook') {
      const hdr: Record<string, string> = {}
      for (const r of whHeaderRows.value) {
        if (r.k.trim() && r.v.trim()) hdr[r.k.trim()] = r.v.trim()
      }
      payload.wh_headers = hdr
      payload.cms_category_id = (editing.cms_category_id || '').trim()
      payload.cms_category_name = payload.cms_category_id ? (editing.cms_category_name || '').trim() : ''
    }
    await customSitesApi.save(payload)
    editorOpen.value = false
    message.success(editing.id ? '已保存' : '已添加,请在列表里「测试连接」验证接入')
    reload()
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    message.error(msg || '保存失败')
  } finally {
    saving.value = false
  }
}

async function onDelete(s: CustomSite) {
  await customSitesApi.remove(s.id)
  message.success('已删除')
  reload()
}

async function onToggle(s: CustomSite, checked: boolean) {
  try {
    await customSitesApi.setEnabled(s.id, checked ? 1 : 0)
    s.enabled = checked ? 1 : 0
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    message.error(msg || '操作失败')
  }
}

// ── 测试连接 / 发测试稿 ──
const testingId = ref(0)
const testPubId = ref(0)

async function onTest(s: CustomSite) {
  testingId.value = s.id
  try {
    const { data } = await customSitesApi.test(s.id)
    clusterChoices.value = data.cluster_sites || []
    wpCats.value = data.categories || []
    cmsCats.value = data.cms_categories || []
    catsSiteId.value = s.id
    Modal.success({ title: '连接正常', content: data.detail })
    reload()
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    Modal.error({ title: '连接失败', content: msg || '请检查配置后重试' })
    reload()
  } finally {
    testingId.value = 0
  }
}

async function onTestPublish(s: CustomSite) {
  testPubId.value = s.id
  try {
    const { data } = await customSitesApi.testPublish(s.id)
    Modal.success({ title: '测试稿已发出', content: data.detail })
    reload()
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    Modal.error({ title: '测试稿发送失败', content: msg || '请检查配置后重试' })
    reload()
  } finally {
    testPubId.value = 0
  }
}

// ── 发布记录 ──
const records = ref<CustomSiteRecord[]>([])
const recordsLoading = ref(false)
const recTotal = ref(0)
const recPage = ref(1)
const REC_PAGE_SIZE = 20
const recSiteFilter = ref<number | undefined>(undefined)
const recStatusFilter = ref<string | undefined>(undefined)

const recordColumns = [
  { title: '记录', dataIndex: 'id', key: 'id', width: 70 },
  { title: '文章', dataIndex: 'article_id', key: 'article_id', width: 200 },
  { title: '站点', key: 'site', width: 160 },
  { title: '状态', key: 'status', width: 150 },
  { title: '文章访问链接', key: 'result' },
  { title: '时间', key: 'created_at', width: 140 },
  { title: '操作', key: 'actions', width: 80 },
]

function siteNameOf(id: number) {
  return rows.value.find((s) => s.id === id)?.name || `站点 #${id}`
}
function recStatusColor(s: string) {
  switch (s) {
    case 'success': return 'green'
    case 'failed': return 'red'
    case 'running': return 'blue'
  }
  return 'default'
}

let recordQuery = 0
watch(activeTab, (tab) => { if (tab === 'records') void reloadRecords(1) })
usePublicationRefresh(() => activeTab.value === 'records' && records.value.some(isWaiting), () => reloadRecords())
async function reloadRecords(page?: number) {
  const query = ++recordQuery
  if (page) recPage.value = page
  recordsLoading.value = true
  try {
    const { data } = await customSitesApi.listRecords({
      site_id: recSiteFilter.value,
      status: recStatusFilter.value,
      page: recPage.value,
      page_size: REC_PAGE_SIZE,
    })
    if (query !== recordQuery) return
    records.value = data.items || []
    recTotal.value = data.total || 0
  } finally {
    if (query === recordQuery) recordsLoading.value = false
  }
}

function onRecordsTableChange(p: { current?: number }) {
  reloadRecords(p.current || 1)
}

async function onRetry(r: CustomSiteRecord) {
  try {
    await customSitesApi.retryRecord(r.id)
    message.success('已重新排队')
    reloadRecords()
  } catch (e) {
    const msg = (e as { response?: { data?: { error?: string } } })?.response?.data?.error
    message.error(msg || '重试失败')
  }
}

onMounted(reload)
</script>

<style scoped>
.hint { font-size: 12px; color: var(--g-text-4); margin-top: 4px; }
.hdr-row { display: flex; gap: 8px; margin-bottom: 8px; align-items: center; }
.gen-secret { white-space: nowrap; font-size: 12px; }
.mt-2 { margin-top: 8px; }
@media (max-width: 480px) {
  .hdr-row { align-items: stretch; flex-direction: column; }
  .gen-secret { white-space: normal; }
}
</style>
