package meiti

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const chaoPageSize = 200

var chaoAreas = map[int]string{
	100: "综合全国", 1: "北京", 2: "天津", 3: "上海", 4: "重庆", 5: "河北", 6: "山西",
	7: "辽宁", 8: "吉林", 9: "黑龙江", 10: "江苏", 11: "浙江", 12: "安徽", 13: "福建",
	14: "江西", 15: "山东", 16: "河南", 17: "湖北", 18: "湖南", 19: "广东", 20: "甘肃",
	21: "四川", 22: "贵州", 23: "海南", 24: "云南", 25: "青海", 26: "陕西", 27: "新疆",
	28: "宁夏", 29: "内蒙古", 30: "西藏", 31: "广西", 32: "港澳台", 33: "海外",
}

var chaoChannels = map[int]string{
	1: "IT科技", 2: "生活消费", 3: "女性时尚", 4: "娱乐休闲", 5: "游戏网站", 6: "汽车网站",
	7: "教育培训", 8: "酒店旅游", 9: "健康医疗", 10: "房产家居", 11: "财经商业", 12: "新闻资讯",
	13: "套餐系列", 14: "最新秒杀", 15: "十元专区", 16: "文化艺术", 17: "体育运动", 18: "食品餐饮",
	19: "工业贸易", 20: "亲子母婴", 21: "慈善公益", 100: "其他频道",
}

var chaoPortals = map[int]string{
	1: "新浪网", 2: "搜狐网", 3: "腾讯网", 4: "网易网", 5: "凤凰网", 6: "中华网", 7: "人民网",
	8: "央视网", 9: "千龙网", 10: "新华网", 11: "中国网", 12: "慧聪网", 13: "大众网", 14: "东方网",
	15: "中国日报网", 16: "中国经济网", 17: "中国新闻网", 18: "中国广播网", 19: "和讯网", 20: "北青网",
	21: "光明网", 22: "环球网", 23: "国际在线", 24: "中国青年网", 25: "人民日报客户端", 27: "官方百家号",
	29: "垂直媒体", 30: "其他门户", 31: "海外媒体",
}

var chaoPlatforms = map[int]string{
	1: "腾讯号", 2: "哔哩哔哩", 3: "网易号", 4: "搜狐网", 5: "百家号", 6: "今日头条", 7: "微博",
	8: "一点资讯", 9: "新浪号", 10: "小红书", 11: "知乎号", 12: "zaker", 13: "豆瓣", 14: "UC头条",
	15: "东方头条", 16: "东方财富号", 17: "车家号", 18: "中金在线号", 19: "雪球号", 20: "凤凰号",
	21: "微信公众号", 22: "其他", 23: "简书", 24: "懂车帝", 25: "抖音", 26: "微信视频号",
}

var chaoIndustries = map[int]string{
	1: "文化", 2: "历史", 3: "三农", 4: "财经", 5: "科技", 6: "体育", 7: "汽车", 8: "娱乐",
	9: "时尚", 10: "健康", 11: "教育", 12: "母婴", 13: "美食", 14: "旅游", 15: "公益", 16: "游戏",
	17: "动漫", 18: "社会", 19: "房产", 20: "职场", 21: "情感", 22: "搞笑", 23: "新闻", 24: "家居",
	25: "生活", 100: "其他",
}

var chaoSpecialIndustries = map[int]string{1: "金融区块链", 3: "党政加分", 4: "健康", 6: "白名单来源", 7: "移动端媒体", 8: "需要来源媒体", 9: "首页焦点图/首页文字链"}
var chaoFans = map[int]string{1: "0-1000", 2: "1001-5000", 3: "5001-1万", 4: "1万-5万", 5: "5万-10万", 6: "10万-100万", 7: "100万-500万", 8: "500万-1000万", 9: "1000万以上"}
var chaoSpeeds = map[int]string{1: "一小时内", 2: "二小时内", 12: "半天", 24: "当天", 48: "隔天", 49: "2天以上"}
var chaoLinks = map[int]string{1: "不带联系方式", 3: "网址"}

func mapChaoResource(providerID int64, modelID int, raw json.RawMessage) (Resource, error) {
	var item struct {
		ID           int64       `json:"id"`
		Name         string      `json:"name"`
		Price        json.Number `json:"price"`
		Area         int         `json:"area"`
		Channel      int         `json:"channel_type"`
		Portal       int         `json:"comprehensive_portal"`
		Special      int         `json:"special_industry"`
		Platform     int         `json:"platform"`
		Industry     int         `json:"industry_category"`
		PCWeight     int         `json:"pc_weight"`
		MobileWeight int         `json:"mobile_weight"`
		Fans         int         `json:"fans_number"`
		Speed        int         `json:"publish_speed"`
		LinkType     int         `json:"link_type"`
		CaseLink     string      `json:"case_link"`
		Remark       string      `json:"remark"`
		Status       int         `json:"status"`
		GEO          []struct {
			Label string `json:"label"`
		} `json:"geo_platforms"`
	}
	if err := json.Unmarshal(raw, &item); err != nil || item.ID <= 0 {
		return Resource{}, errors.New("媒体资源数据无效")
	}
	price, err := item.Price.Float64()
	if item.Status == 2 && (err != nil || price < 0 || strings.TrimSpace(item.Name) == "") {
		return Resource{}, errors.New("媒体资源缺少有效名称或价格")
	}
	var labels []string
	for _, platform := range item.GEO {
		if label := strings.TrimSpace(platform.Label); label != "" {
			labels = append(labels, label)
		}
	}
	now := time.Now()
	resource := Resource{
		ProviderID: providerID, ModelID: modelID, ResourceID: item.ID, Name: item.Name,
		Area: chaoAreas[item.Area], Price: price, AIInclude: strings.Join(labels, ","),
		Weight: max(item.PCWeight, item.MobileWeight), Fans: chaoFans[item.Fans],
		Speed: chaoSpeeds[item.Speed], LinkType: chaoLinks[item.LinkType],
		CaseLink: safeExternalURL(item.CaseLink), Remark: sanitizeChaoText(item.Remark), Raw: raw, FetchedAt: &now,
	}
	if item.Status == 2 {
		resource.Status = 1
	}
	if modelID == ModelNews {
		resource.Category = chaoChannels[item.Channel]
		resource.Platform = chaoPortals[item.Portal]
		resource.Industry = chaoSpecialIndustries[item.Special]
	} else {
		resource.Platform = chaoPlatforms[item.Platform]
		resource.Industry = chaoIndustries[item.Industry]
	}
	return resource, nil
}

func (c *Client) chaoResourcePage(ctx context.Context, modelID, page, size int, out any) error {
	prefix, err := chaoPrefix(modelID)
	if err != nil {
		return err
	}
	return c.chaoRequest(ctx, http.MethodGet, prefix+"/resource", map[string]any{"page": page, "size": size}, out)
}

func (s *SyncService) syncChao(ctx context.Context, client *Client, providerID int64, modelID int, excluded []string, cutoff time.Time) (int, int, error) {
	if modelID == ModelQA {
		return 0, 0, nil
	}
	count, total, pages := 0, 0, 1
	seen := make(map[int64]struct{})
	for page := 1; page <= pages; page++ {
		var data struct {
			Total *int              `json:"total"`
			Items []json.RawMessage `json:"items"`
		}
		if err := client.chaoResourcePage(ctx, modelID, page, chaoPageSize, &data); err != nil {
			return count, 1, err
		}
		if data.Total == nil || *data.Total < 0 || data.Items == nil || *data.Total > 10000*chaoPageSize || len(data.Items) > chaoPageSize {
			return count, 1, errors.New("媒体资源分页信息无效")
		}
		if page == 1 {
			total = *data.Total
			pages = (total + chaoPageSize - 1) / chaoPageSize
			s.progUpdate(providerID, func(progress *SyncProgress) {
				progress.DeclaredTotal, progress.TotalPages = total, pages
			})
		}
		batch := make([]Resource, 0, len(data.Items))
		for _, raw := range data.Items {
			resource, err := mapChaoResource(providerID, modelID, raw)
			if err != nil {
				return count, 1, err
			}
			if _, duplicate := seen[resource.ResourceID]; duplicate {
				return count, 1, errors.New("媒体资源分页重复，已跳过下架清理")
			}
			seen[resource.ResourceID] = struct{}{}
			if !nameExcluded(resource.Name, excluded) {
				batch = append(batch, resource)
			}
		}
		affected, err := s.repo.upsert(batch)
		count += affected
		if err != nil {
			return count, 1, err
		}
		s.progUpdate(providerID, func(progress *SyncProgress) {
			progress.PagesDone++
			progress.Affected += affected
		})
	}
	if len(seen) != total {
		return count, 1, errors.New("媒体资源分页数量不一致，已跳过下架清理")
	}
	if total > 0 {
		if _, err := s.repo.PurgeStale(providerID, modelID, cutoff); err != nil {
			return count, 0, err
		}
	}
	return count, 0, nil
}

func (s *SyncService) syncOneChao(ctx context.Context, client *Client, providerID int64, modelID int, id int64, excluded []string) error {
	if modelID == ModelQA {
		return nil
	}
	prefix, err := chaoPrefix(modelID)
	if err != nil {
		return err
	}
	params := map[string]any{"id": []string{strconv.FormatInt(id, 10)}}
	var items []json.RawMessage
	if err := client.chaoRequest(ctx, http.MethodGet, prefix+"/resource/query", params, &items); err != nil {
		return err
	}
	if len(items) > 0 {
		resource, err := mapChaoResource(providerID, modelID, items[0])
		if err != nil || resource.ResourceID != id || len(items) != 1 {
			return errors.New("媒体资源查询结果不匹配")
		}
		if !nameExcluded(resource.Name, excluded) {
			_, err = s.repo.upsert([]Resource{resource})
			return err
		}
	}
	return s.db.WithContext(ctx).Model(&Resource{}).
		Where("provider_id = ? AND model_id = ? AND resource_id = ?", providerID, modelID, id).
		Update("status", 0).Error
}
