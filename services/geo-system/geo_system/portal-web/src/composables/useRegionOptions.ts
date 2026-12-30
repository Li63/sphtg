import { computed, ref } from 'vue'

export interface RegionOption {
  value: string
  label: string
}

// 客户地域字典:直辖市 + 省 + 省会 + 主要二三线城市,覆盖客户输入概率较高的地名。
// 字典外的细分地名(如"保定满城区""无锡梁溪区")由 AutoComplete 自由输入承接,
// 不强求维护到区/县颗粒度 —— 字典只是"快速选择"。
// "全国"作为首个显式选项,值用 "全国":既与后端 AI 预填的返回值、以及 service.go 中
// region=="全国" 的哨兵判断一致(AutoComplete 选中后输入框回显的是 value,用空串会显示为空)。
// 同时 AutoComplete 留空也等同全国 —— 后端对 region=="" 与 region=="全国" 一视同仁。
export const regionAll: RegionOption[] = [
  // 全国(问题不带地域前缀)
  { value: '全国', label: '全国' },
  // 直辖市
  { value: '北京', label: '北京' },
  { value: '上海', label: '上海' },
  { value: '天津', label: '天津' },
  { value: '重庆', label: '重庆' },
  // 省 / 自治区
  { value: '广东', label: '广东' },
  { value: '江苏', label: '江苏' },
  { value: '浙江', label: '浙江' },
  { value: '山东', label: '山东' },
  { value: '河南', label: '河南' },
  { value: '河北', label: '河北' },
  { value: '湖北', label: '湖北' },
  { value: '湖南', label: '湖南' },
  { value: '四川', label: '四川' },
  { value: '安徽', label: '安徽' },
  { value: '福建', label: '福建' },
  { value: '江西', label: '江西' },
  { value: '辽宁', label: '辽宁' },
  { value: '吉林', label: '吉林' },
  { value: '黑龙江', label: '黑龙江' },
  { value: '山西', label: '山西' },
  { value: '陕西', label: '陕西' },
  { value: '甘肃', label: '甘肃' },
  { value: '青海', label: '青海' },
  { value: '云南', label: '云南' },
  { value: '贵州', label: '贵州' },
  { value: '海南', label: '海南' },
  { value: '广西', label: '广西' },
  { value: '内蒙古', label: '内蒙古' },
  { value: '宁夏', label: '宁夏' },
  { value: '新疆', label: '新疆' },
  { value: '西藏', label: '西藏' },
  { value: '香港', label: '香港' },
  { value: '澳门', label: '澳门' },
  { value: '台湾', label: '台湾' },
  // 主要城市 (省会 + 经济重镇)
  { value: '广州', label: '广州' },
  { value: '深圳', label: '深圳' },
  { value: '佛山', label: '佛山' },
  { value: '东莞', label: '东莞' },
  { value: '珠海', label: '珠海' },
  { value: '中山', label: '中山' },
  { value: '汕头', label: '汕头' },
  { value: '惠州', label: '惠州' },
  { value: '杭州', label: '杭州' },
  { value: '宁波', label: '宁波' },
  { value: '温州', label: '温州' },
  { value: '绍兴', label: '绍兴' },
  { value: '嘉兴', label: '嘉兴' },
  { value: '台州', label: '台州' },
  { value: '金华', label: '金华' },
  { value: '南京', label: '南京' },
  { value: '苏州', label: '苏州' },
  { value: '无锡', label: '无锡' },
  { value: '常州', label: '常州' },
  { value: '南通', label: '南通' },
  { value: '徐州', label: '徐州' },
  { value: '扬州', label: '扬州' },
  { value: '盐城', label: '盐城' },
  { value: '济南', label: '济南' },
  { value: '青岛', label: '青岛' },
  { value: '烟台', label: '烟台' },
  { value: '潍坊', label: '潍坊' },
  { value: '临沂', label: '临沂' },
  { value: '淄博', label: '淄博' },
  { value: '威海', label: '威海' },
  { value: '济宁', label: '济宁' },
  { value: '泰安', label: '泰安' },
  { value: '德州', label: '德州' },
  { value: '郑州', label: '郑州' },
  { value: '洛阳', label: '洛阳' },
  { value: '南阳', label: '南阳' },
  { value: '开封', label: '开封' },
  { value: '新乡', label: '新乡' },
  { value: '许昌', label: '许昌' },
  { value: '焦作', label: '焦作' },
  { value: '石家庄', label: '石家庄' },
  { value: '保定', label: '保定' },
  { value: '唐山', label: '唐山' },
  { value: '邯郸', label: '邯郸' },
  { value: '廊坊', label: '廊坊' },
  { value: '沧州', label: '沧州' },
  { value: '邢台', label: '邢台' },
  { value: '秦皇岛', label: '秦皇岛' },
  { value: '武汉', label: '武汉' },
  { value: '宜昌', label: '宜昌' },
  { value: '襄阳', label: '襄阳' },
  { value: '长沙', label: '长沙' },
  { value: '株洲', label: '株洲' },
  { value: '湘潭', label: '湘潭' },
  { value: '岳阳', label: '岳阳' },
  { value: '衡阳', label: '衡阳' },
  { value: '常德', label: '常德' },
  { value: '成都', label: '成都' },
  { value: '绵阳', label: '绵阳' },
  { value: '宜宾', label: '宜宾' },
  { value: '泸州', label: '泸州' },
  { value: '南充', label: '南充' },
  { value: '德阳', label: '德阳' },
  { value: '合肥', label: '合肥' },
  { value: '芜湖', label: '芜湖' },
  { value: '蚌埠', label: '蚌埠' },
  { value: '阜阳', label: '阜阳' },
  { value: '福州', label: '福州' },
  { value: '厦门', label: '厦门' },
  { value: '泉州', label: '泉州' },
  { value: '漳州', label: '漳州' },
  { value: '南昌', label: '南昌' },
  { value: '赣州', label: '赣州' },
  { value: '九江', label: '九江' },
  { value: '沈阳', label: '沈阳' },
  { value: '大连', label: '大连' },
  { value: '鞍山', label: '鞍山' },
  { value: '抚顺', label: '抚顺' },
  { value: '长春', label: '长春' },
  { value: '吉林市', label: '吉林市' },
  { value: '哈尔滨', label: '哈尔滨' },
  { value: '齐齐哈尔', label: '齐齐哈尔' },
  { value: '大庆', label: '大庆' },
  { value: '太原', label: '太原' },
  { value: '大同', label: '大同' },
  { value: '运城', label: '运城' },
  { value: '临汾', label: '临汾' },
  { value: '西安', label: '西安' },
  { value: '咸阳', label: '咸阳' },
  { value: '宝鸡', label: '宝鸡' },
  { value: '渭南', label: '渭南' },
  { value: '兰州', label: '兰州' },
  { value: '天水', label: '天水' },
  { value: '银川', label: '银川' },
  { value: '西宁', label: '西宁' },
  { value: '乌鲁木齐', label: '乌鲁木齐' },
  { value: '呼和浩特', label: '呼和浩特' },
  { value: '包头', label: '包头' },
  { value: '鄂尔多斯', label: '鄂尔多斯' },
  { value: '昆明', label: '昆明' },
  { value: '大理', label: '大理' },
  { value: '丽江', label: '丽江' },
  { value: '贵阳', label: '贵阳' },
  { value: '遵义', label: '遵义' },
  { value: '南宁', label: '南宁' },
  { value: '柳州', label: '柳州' },
  { value: '桂林', label: '桂林' },
  { value: '海口', label: '海口' },
  { value: '三亚', label: '三亚' },
  { value: '拉萨', label: '拉萨' },
]

/**
 * useRegionOptions 给"客户地域"AutoComplete 提供:
 * - filteredRegionOpts:按输入关键词 includes 过滤的下拉建议(空查询返回全量)
 * - onRegionSearch:绑定 AutoComplete 的 @search 事件,更新搜索关键词
 *
 * AutoComplete(而非 Select)的关键收益:用户可自由输入字典外的细颗粒度地名,
 * 不被固定选项限制。新建测效果页与自动评测配置页共用同一份字典与过滤逻辑。
 */
export function useRegionOptions() {
  const regionSearchKey = ref('')

  function onRegionSearch(v: string) {
    regionSearchKey.value = (v || '').trim()
  }

  const filteredRegionOpts = computed<RegionOption[]>(() => {
    const kw = regionSearchKey.value
    if (!kw) return regionAll
    return regionAll.filter((o) => o.label.includes(kw))
  })

  return { regionAll, filteredRegionOpts, onRegionSearch }
}
