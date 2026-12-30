// sync.go 资源同步:全量(分页) + 单条(回调或租户手动触发)。
//
// 上游 syncResource 返回 Laravel 分页结构 data.data[],字段多为中文字符串标签;
// 本地按统一的字符串列缓存(见 models.go Resource)。
//
// 全量同步 = upsert 上游在售资源 + 差量下架:某类型全部页成功入库后,把该类型下
// fetched_at 早于本轮开始的行(上游列表已不返回 = 已下架)物理删除,使缓存与上游收敛;
// 有失败页时跳过清理防误删(见 syncModel 第 4 步)。
//
// 注意(文档约定):syncResource 每天 09:00-12:00、13:00-19:00 停止访问,
// 因此系统全量同步固定排在凌晨 03:30;企业手动同步在营业时段可能被上游拒绝,会原样提示。
package meiti

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

const (
	// AutoFullSyncCron 全量同步默认调度时刻(凌晨 03:30,避开上游营业时段限制)。
	// 由 app 启动时注册到 scheduler;企业端手动同步已下线,平台同步仅靠此 cron + 超管端手动触发。
	AutoFullSyncCron = "30 3 * * *"

	// syncLimit 拉取每页大小,文档默认 300、最大 1000。
	syncLimit = 300

	// 单页失败时的重试次数与退避基础值。
	syncPageRetry        = 3
	syncPageRetryBaseSec = 1
)

// SyncProgress 一次同步任务的实时进度(内存持有,前端轮询读)。
type SyncProgress struct {
	ProviderID int64      `json:"provider_id"`
	Trigger    string     `json:"trigger"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`

	// Stage 当前正在同步的媒体类型中文名;done=全部完成。
	Stage string `json:"stage"`

	DeclaredTotal int `json:"declared_total"` // 当前类型上游声明的总条数
	TotalPages    int `json:"total_pages"`    // 当前类型总页数
	PagesDone     int `json:"pages_done"`     // 已完成的页数(含失败页)
	PagesFailed   int `json:"pages_failed"`   // 重试仍失败的页数
	Affected      int `json:"affected"`       // 跨类型累计 upsert 条数

	Finished     bool   `json:"finished"`
	Result       string `json:"result"` // success / partial / failed
	ErrorMessage string `json:"error_message,omitempty"`
}

// SyncService 同步入口。同一平台串行，不同平台可并行。
type SyncService struct {
	db   *gorm.DB
	repo *ResourceRepository
	log  *zap.Logger

	runMu    sync.Mutex
	runLocks map[int64]*sync.Mutex

	progMu     sync.RWMutex
	progresses map[int64]*SyncProgress
}

// NewSyncService 构造。log 可为 nil。
func NewSyncService(db *gorm.DB, repo *ResourceRepository, log *zap.Logger) *SyncService {
	if log == nil {
		log = zap.NewNop()
	}
	return &SyncService{
		db:         db,
		repo:       repo,
		log:        log,
		runLocks:   make(map[int64]*sync.Mutex),
		progresses: make(map[int64]*SyncProgress),
	}
}

func (s *SyncService) providerRunLock(providerID int64) *sync.Mutex {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if lock := s.runLocks[providerID]; lock != nil {
		return lock
	}
	lock := &sync.Mutex{}
	s.runLocks[providerID] = lock
	return lock
}

// GetProgress 返回指定平台当前/最近一次同步进度。
func (s *SyncService) GetProgress(providerID int64) *SyncProgress {
	s.progMu.RLock()
	defer s.progMu.RUnlock()
	p, ok := s.progresses[providerID]
	if !ok {
		return nil
	}
	cp := *p
	return &cp
}

func (s *SyncService) progSet(providerID int64, p *SyncProgress) {
	s.progMu.Lock()
	defer s.progMu.Unlock()
	s.progresses[providerID] = p
}

func (s *SyncService) progUpdate(providerID int64, fn func(*SyncProgress)) {
	s.progMu.Lock()
	defer s.progMu.Unlock()
	if p, ok := s.progresses[providerID]; ok {
		fn(p)
	}
}

// SyncOne 单条同步(用于资源变更回调)。modelID/resourceID 必填。
func (s *SyncService) SyncOne(ctx context.Context, client *Client, providerID int64, modelID int, resourceID int64) error {
	if !IsSupportedModel(modelID) {
		return fmt.Errorf("不支持的媒体类型: %d", modelID)
	}
	if resourceID <= 0 {
		return errors.New("resource_id 必须 > 0")
	}
	if client.isChaojimeijieV2() {
		return s.syncOneChao(ctx, client, providerID, modelID, resourceID, nil)
	}
	if client.isKuaiyiboV2() {
		return s.syncOneKuaiyibo(ctx, client, providerID, modelID, resourceID)
	}
	resp, err := client.post(ctx, pathSyncResource, map[string]string{
		"model_id":    strconv.Itoa(modelID),
		"resource_id": strconv.FormatInt(resourceID, 10),
		"limit":       strconv.Itoa(syncLimit),
		"page":        "1",
	})
	if err != nil {
		return err
	}
	items := parsePaginatorItems(resp.Data)
	res := make([]Resource, 0, len(items))
	for _, it := range items {
		r := mapResource(modelID, it)
		r.ProviderID = providerID
		res = append(res, r)
	}
	_, err = s.repo.upsert(res)
	return err
}

// SyncAll 拉取资源(分页),覆盖本地。
//
// trigger 取 manual/auto；providerID 为目标平台。
// modelID=0 时拉取全部支持类型;否则只拉指定类型。
// excludeKeywords:名称命中任一关键词的资源不入库(测试/测测 等),空切片表示不过滤。
func (s *SyncService) SyncAll(ctx context.Context, client *Client, providerID int64, trigger string, modelID int, excludeKeywords []string) (int, error) {
	if modelID != 0 && !IsSupportedModel(modelID) {
		return 0, fmt.Errorf("不支持的媒体类型: %d", modelID)
	}
	runLock := s.providerRunLock(providerID)
	if !runLock.TryLock() {
		return 0, errors.New("该平台的另一个同步任务正在进行中,请稍后再试")
	}
	defer runLock.Unlock()

	started := time.Now()
	s.progSet(providerID, &SyncProgress{
		ProviderID: providerID,
		Trigger:    trigger,
		StartedAt:  started,
		Stage:      "init",
	})

	logRow := &SyncLog{
		ProviderID:  providerID,
		TenantID:    0,
		ModelID:     modelID,
		TriggerType: trigger,
		StartedAt:   &started,
	}
	if err := s.db.Create(logRow).Error; err != nil {
		s.log.Warn("sync log insert failed (continuing)", zap.Error(err))
	}

	// 同步开始先清理存量:删掉已排除类型(8 类)与命中关键词的历史残留,使本地缓存自愈收敛。
	models := SupportedModels
	if client.isChaojimeijieV2() {
		models = []int{ModelNews, ModelWeMedia}
	}
	if purged, perr := s.repo.PurgeUnsupportedAndExcluded(providerID, models, excludeKeywords); perr != nil {
		s.log.Warn("media-square sync: purge unsupported/excluded failed (continuing)", zap.Error(perr))
	} else if purged > 0 {
		s.log.Info("media-square sync: purged stale resources",
			zap.Int64("deleted", purged), zap.Strings("exclude_keywords", excludeKeywords))
	}

	if modelID != 0 {
		models = []int{modelID}
	}

	// staleCutoff 差量下架的比较基准:本轮 upsert 的行 fetched_at 均取自 started 之后的墙钟,
	// 但 DATETIME 落库按秒取整可能比 started 略小,留 2s 容差防误删本轮刚入库的行;
	// 要清理的下架残留 fetched_at 至少是上一轮(约一天前)的,容差不影响命中。
	staleCutoff := started.Add(-2 * time.Second)

	total := 0
	totalFailed := 0
	var firstFatal error
	if client.isKuaiyiboV2() {
		total, totalFailed, firstFatal = s.syncKuaiyibo(ctx, client, providerID, modelID, excludeKeywords, staleCutoff)
	} else {
		for _, m := range models {
			s.progUpdate(providerID, func(p *SyncProgress) {
				p.Stage = ModelLabel(m)
				p.DeclaredTotal = 0
				p.TotalPages = 0
				p.PagesDone = 0
			})
			n, failedPages, err := s.syncModel(ctx, client, providerID, m, excludeKeywords, staleCutoff)
			total += n
			totalFailed += failedPages
			if err != nil {
				firstFatal = err
				s.log.Warn("media-square sync: model fully failed (continuing)",
					zap.Int("model_id", m), zap.Error(err))
			}
		}
	}

	finished := time.Now()
	var result string
	switch {
	case firstFatal != nil && total == 0:
		result = ResultFailed
	case totalFailed > 0 || firstFatal != nil:
		result = "partial"
	default:
		result = ResultSuccess
	}

	s.progUpdate(providerID, func(p *SyncProgress) {
		p.Stage = "done"
		p.Affected = total
		p.PagesFailed = totalFailed
		p.Finished = true
		p.FinishedAt = &finished
		p.Result = result
		if firstFatal != nil {
			p.ErrorMessage = truncate(firstFatal.Error(), 500)
		}
	})

	updates := map[string]any{
		"affected":    total,
		"finished_at": finished,
		"result":      result,
	}
	if firstFatal != nil {
		updates["error_message"] = truncate(firstFatal.Error(), 500)
	}
	if logRow.ID > 0 {
		_ = s.db.Model(&SyncLog{}).Where("id = ?", logRow.ID).Updates(updates).Error
	}

	if result == ResultFailed {
		return total, firstFatal
	}
	return total, nil
}

// syncModel 单类型分页拉取(逆序 + 重试 + 失败页二次重试 + 失败页不中断),
// 全部页成功时按 staleCutoff 差量清理上游已下架的残留资源。
//
// 返回:upserted, failedPages, fatalErr。
func (s *SyncService) syncModel(ctx context.Context, client *Client, providerID int64, modelID int, excludeKeywords []string, staleCutoff time.Time) (int, int, error) {
	if client.isChaojimeijieV2() {
		return s.syncChao(ctx, client, providerID, modelID, excludeKeywords, staleCutoff)
	}
	mid := modelID
	firstResp, err := s.getPageWithRetry(ctx, client, mid, 1)
	if err != nil {
		return 0, 0, err
	}
	firstItems := parsePaginatorItems(firstResp.Data)
	declaredTotal, lastPage := parsePaginatorMeta(firstResp.Data)
	if declaredTotal <= 0 || len(firstItems) == 0 {
		s.log.Warn("media-square sync: upstream empty",
			zap.Int("model_id", mid),
			zap.Int("total", declaredTotal),
			zap.Int("first_items", len(firstItems)))
		return 0, 0, nil
	}
	pageCount := lastPage
	if pageCount <= 0 {
		pageCount = (declaredTotal + syncLimit - 1) / syncLimit
	}
	if pageCount <= 0 {
		pageCount = 1
	}
	if pageCount > 1000 {
		pageCount = 1000
	}
	s.log.Info("media-square sync start",
		zap.Int("model_id", mid),
		zap.Int("declared_total", declaredTotal),
		zap.Int("page_count", pageCount),
		zap.Int("first_page_items", len(firstItems)))

	s.progUpdate(providerID, func(p *SyncProgress) {
		p.DeclaredTotal = declaredTotal
		p.TotalPages = pageCount
		p.PagesDone = 0
	})

	count := 0
	failedPages := 0
	var failedPageNums []int // 拉取失败(非 upsert 失败)的页号,留待二次重试

	// upsertReversed 把一页逆序入库;命中排除关键词的资源在入库前剔除(测试/测测 等)。
	upsertReversed := func(items []map[string]any) error {
		if len(items) == 0 {
			return nil
		}
		batch := make([]Resource, 0, len(items))
		for i := len(items) - 1; i >= 0; i-- {
			r := mapResource(mid, items[i])
			r.ProviderID = providerID
			if nameExcluded(r.Name, excludeKeywords) {
				continue
			}
			batch = append(batch, r)
		}
		n, err := s.repo.upsert(batch)
		count += n
		return err
	}

	// 1) 从最后一页向前拉(不含 page=1,留到最后让新资源拿最大本地 id)。
	for p := pageCount; p >= 2; p-- {
		resp, err := s.getPageWithRetry(ctx, client, mid, p)
		if err != nil {
			failedPages++
			failedPageNums = append(failedPageNums, p)
			s.log.Warn("media-square sync: page failed after retries (will retry in second pass)",
				zap.Int("model_id", mid), zap.Int("page", p), zap.Error(err))
			s.progUpdate(providerID, func(pr *SyncProgress) {
				pr.PagesDone++
				pr.PagesFailed++
				pr.Affected = count
			})
			continue
		}
		if err := upsertReversed(parsePaginatorItems(resp.Data)); err != nil {
			failedPages++
			s.log.Warn("media-square sync: upsert failed (continuing)",
				zap.Int("model_id", mid), zap.Int("page", p), zap.Error(err))
		}
		s.progUpdate(providerID, func(pr *SyncProgress) {
			pr.PagesDone++
			pr.Affected = count
		})
		select {
		case <-ctx.Done():
			return count, failedPages, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}

	// 2) 最后 upsert 第一页(缓存的 firstItems)。
	if err := upsertReversed(firstItems); err != nil {
		failedPages++
		s.log.Warn("media-square sync: first page upsert failed",
			zap.Int("model_id", mid), zap.Error(err))
	}
	s.progUpdate(providerID, func(pr *SyncProgress) {
		pr.PagesDone++
		pr.Affected = count
	})

	// 3) 失败页二次重试(避免一次性网络抖动丢失整页资源)。仅重试"拉取失败"的页;
	//    upsert 失败属本地 DB 问题,重拉无益,不进入此轮。
	if len(failedPageNums) > 0 {
		s.log.Info("media-square sync: second-pass retry for failed pages",
			zap.Int("model_id", mid), zap.Int("pages", len(failedPageNums)))
		for _, p := range failedPageNums {
			select {
			case <-ctx.Done():
				return count, failedPages, ctx.Err()
			default:
			}
			resp, err := s.getPageWithRetry(ctx, client, mid, p)
			if err != nil {
				s.log.Warn("media-square sync: page still failed after second pass (lost)",
					zap.Int("model_id", mid), zap.Int("page", p), zap.Error(err))
				continue
			}
			if err := upsertReversed(parsePaginatorItems(resp.Data)); err != nil {
				s.log.Warn("media-square sync: second-pass upsert failed",
					zap.Int("model_id", mid), zap.Int("page", p), zap.Error(err))
				continue
			}
			failedPages-- // 本页已找回
			s.progUpdate(providerID, func(pr *SyncProgress) {
				if pr.PagesFailed > 0 {
					pr.PagesFailed--
				}
				pr.Affected = count
			})
		}
	}

	// 4) 差量下架:上游列表里已消失的资源(媒体在供应商侧下架)在本地的残留行,本轮不会被
	//    任何 upsert 刷新 fetched_at,按 cutoff 删除,使缓存与上游收敛。
	//    护栏:仅当本类型全部页拉取+入库成功(failedPages==0)才执行——失败页里的资源同样
	//    没刷 fetched_at,此时清理会误删在售资源;上游空返回已在开头 early-return,不会走到
	//    这里把全表清空。清理失败只告警不影响同步结果,下一轮会再次收敛。
	if failedPages == 0 {
		if purged, perr := s.repo.PurgeStale(providerID, mid, staleCutoff); perr != nil {
			s.log.Warn("media-square sync: purge stale resources failed (continuing)",
				zap.Int("model_id", mid), zap.Error(perr))
		} else if purged > 0 {
			s.log.Info("media-square sync: purged offline resources",
				zap.Int("model_id", mid), zap.Int64("deleted", purged))
		}
	} else {
		s.log.Warn("media-square sync: skip stale purge due to failed pages (offline resources may linger)",
			zap.Int("model_id", mid), zap.Int("failed_pages", failedPages))
	}

	s.log.Info("media-square sync done",
		zap.Int("model_id", mid),
		zap.Int("declared_total", declaredTotal),
		zap.Int("upserted", count),
		zap.Int("failed_pages", failedPages))
	return count, failedPages, nil
}

// getPageWithRetry 单页 syncResource + 指数退避重试。
func (s *SyncService) getPageWithRetry(ctx context.Context, client *Client, modelID, page int) (*envelope, error) {
	var lastErr error
	for attempt := 0; attempt < syncPageRetry; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(syncPageRetryBaseSec*(1<<(attempt-1))) * time.Second
			s.log.Info("media-square sync: retrying page",
				zap.Int("model_id", modelID), zap.Int("page", page),
				zap.Int("attempt", attempt+1), zap.Duration("backoff", backoff),
				zap.Error(lastErr))
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
		resp, err := client.post(ctx, pathSyncResource, map[string]string{
			"model_id": strconv.Itoa(modelID),
			"limit":    strconv.Itoa(syncLimit),
			"page":     strconv.Itoa(page),
		})
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("page %d 重试 %d 次仍失败: %w", page, syncPageRetry, lastErr)
}

// getKuaiyiboPageWithRetry 拉取快易播媒体列表的一页。该接口每页固定 100 条，且不按
// 媒体类型拆分；类型在落库前根据 is_zimeiti/tabbar 映射。
func (s *SyncService) getKuaiyiboPageWithRetry(ctx context.Context, client *Client, page int) (*kuaiyiboEnvelope, error) {
	var lastErr error
	for attempt := 0; attempt < syncPageRetry; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(syncPageRetryBaseSec*(1<<(attempt-1))) * time.Second
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
		resp, err := client.kuaiyiboRequest(ctx, "GET", "/api/media/list", url.Values{
			"page": {strconv.Itoa(page)},
		})
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("page %d 重试 %d 次仍失败: %w", page, syncPageRetry, lastErr)
}

func parseKuaiyiboItems(raw json.RawMessage) []map[string]any {
	var items []map[string]any
	_ = json.Unmarshal(raw, &items)
	return items
}

func kuaiyiboModelID(raw map[string]any) int {
	if mapInt(raw, "is_zimeiti") == 1 || mapInt(raw, "tabbar") == 1 {
		return ModelWeMedia
	}
	return ModelNews
}

// syncKuaiyibo 按快易播 3.0 的单一媒体列表分页同步，再在本地拆分网络媒体/自媒体。
func (s *SyncService) syncKuaiyibo(ctx context.Context, client *Client, providerID int64, onlyModel int, excludeKeywords []string, staleCutoff time.Time) (int, int, error) {
	stage := "全部媒体"
	if onlyModel != 0 {
		stage = ModelLabel(onlyModel)
	}
	s.progUpdate(providerID, func(p *SyncProgress) {
		p.Stage = stage
		p.DeclaredTotal = 0
		p.TotalPages = 0
		p.PagesDone = 0
	})
	first, err := s.getKuaiyiboPageWithRetry(ctx, client, 1)
	if err != nil {
		return 0, 0, err
	}
	firstItems := parseKuaiyiboItems(first.Data)
	if first.Pagination.Total <= 0 || len(firstItems) == 0 {
		s.log.Warn("media-square kuaiyibo sync: upstream empty",
			zap.Int("total", first.Pagination.Total), zap.Int("first_items", len(firstItems)))
		return 0, 0, nil
	}
	pageCount := first.Pagination.LastPage
	if pageCount <= 0 {
		pageCount = (first.Pagination.Total + 99) / 100
	}
	if pageCount < 1 {
		pageCount = 1
	}
	// 快易播线上资源量已超过 10 万（1300+ 页），不能沿用旧协议 1000 页上限。
	// 保留 10000 页硬护栏，避免异常分页元数据导致无限拉取。
	if pageCount > 10000 {
		pageCount = 10000
	}
	s.progUpdate(providerID, func(p *SyncProgress) {
		p.DeclaredTotal = first.Pagination.Total
		p.TotalPages = pageCount
	})

	count := 0
	failedPages := 0
	upsertPage := func(items []map[string]any) error {
		batch := make([]Resource, 0, len(items))
		for i := len(items) - 1; i >= 0; i-- {
			mid := kuaiyiboModelID(items[i])
			if onlyModel != 0 && mid != onlyModel {
				continue
			}
			r := mapKuaiyiboResource(mid, items[i])
			r.ProviderID = providerID
			if r.ResourceID <= 0 || nameExcluded(r.Name, excludeKeywords) {
				continue
			}
			batch = append(batch, r)
		}
		n, err := s.repo.upsert(batch)
		count += n
		return err
	}
	if err := upsertPage(firstItems); err != nil {
		failedPages++
		s.log.Warn("media-square kuaiyibo sync: first page upsert failed", zap.Error(err))
	}
	s.progUpdate(providerID, func(p *SyncProgress) { p.PagesDone = 1; p.Affected = count })
	for page := 2; page <= pageCount; page++ {
		resp, pageErr := s.getKuaiyiboPageWithRetry(ctx, client, page)
		if pageErr != nil {
			failedPages++
			s.log.Warn("media-square kuaiyibo sync: page failed", zap.Int("page", page), zap.Error(pageErr))
		} else if upsertErr := upsertPage(parseKuaiyiboItems(resp.Data)); upsertErr != nil {
			failedPages++
			s.log.Warn("media-square kuaiyibo sync: upsert failed", zap.Int("page", page), zap.Error(upsertErr))
		}
		s.progUpdate(providerID, func(p *SyncProgress) {
			p.PagesDone++
			p.PagesFailed = failedPages
			p.Affected = count
		})
	}
	if failedPages == 0 {
		models := SupportedModels
		if onlyModel != 0 {
			models = []int{onlyModel}
		}
		for _, mid := range models {
			if _, purgeErr := s.repo.PurgeStale(providerID, mid, staleCutoff); purgeErr != nil {
				s.log.Warn("media-square kuaiyibo sync: purge stale failed", zap.Int("model_id", mid), zap.Error(purgeErr))
			}
		}
	}
	return count, failedPages, nil
}

func (s *SyncService) syncOneKuaiyibo(ctx context.Context, client *Client, providerID int64, modelID int, resourceID int64) error {
	first, err := s.getKuaiyiboPageWithRetry(ctx, client, 1)
	if err != nil {
		return err
	}
	pageCount := first.Pagination.LastPage
	if pageCount <= 0 {
		pageCount = 1
	}
	for page := 1; page <= pageCount; page++ {
		resp := first
		if page > 1 {
			resp, err = s.getKuaiyiboPageWithRetry(ctx, client, page)
			if err != nil {
				return err
			}
		}
		for _, item := range parseKuaiyiboItems(resp.Data) {
			if mapInt64(item, "id") != resourceID {
				continue
			}
			actualModel := kuaiyiboModelID(item)
			if actualModel != modelID {
				return fmt.Errorf("资源 %d 类型不匹配", resourceID)
			}
			r := mapKuaiyiboResource(actualModel, item)
			r.ProviderID = providerID
			_, err = s.repo.upsert([]Resource{r})
			return err
		}
	}
	return gorm.ErrRecordNotFound
}

// parsePaginatorItems 从 Laravel 分页 data 里取 data[] 元素。
func parsePaginatorItems(raw json.RawMessage) []map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var pg struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &pg); err == nil && pg.Data != nil {
		return pg.Data
	}
	// 兜底:个别接口可能直接返回数组。
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr
	}
	return nil
}

// parsePaginatorMeta 取分页的 total 与 last_page。
func parsePaginatorMeta(raw json.RawMessage) (total, lastPage int) {
	if len(raw) == 0 {
		return 0, 0
	}
	var pg struct {
		Total    int `json:"total"`
		LastPage int `json:"last_page"`
	}
	_ = json.Unmarshal(raw, &pg)
	return pg.Total, pg.LastPage
}

// ─── 字段映射 ─────────────────────────────────────────────

// aiEngineMap 网络媒体 ai_include 编码 → AI 引擎名(GEO 关键信息)。
var aiEngineMap = map[string]string{
	"1": "百度AI", "2": "豆包", "3": "deepseek", "4": "元宝",
	"5": "kimi", "6": "通义千问", "7": "纳米", "8": "智谱", "9": "夸克",
}

// nameExcluded 判断资源名是否命中任一排除关键词(大小写不敏感的子串匹配)。
func nameExcluded(name string, keywords []string) bool {
	if len(keywords) == 0 {
		return false
	}
	low := strings.ToLower(name)
	for _, kw := range keywords {
		kw = strings.TrimSpace(kw)
		if kw != "" && strings.Contains(low, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

// mapResource 把上游某条资源 JSON 转统一 Resource。
//
// 容错:任何字段缺失/类型不符 → 用零值,不导致整条失败。
func mapResource(modelID int, raw map[string]any) Resource {
	r := Resource{
		ModelID:    modelID,
		ResourceID: mapInt64(raw, "id"),
		Name:       mapStr(raw, "name"),
		Price:      mapFloat(raw, "price_assign"),
		Price2:     mapFloat(raw, "price_yc_assign"),
		Price3:     mapFloat(raw, "price_car_assign"),
		Area:       firstNonEmpty(raw, "quyu"),
		Category:   firstNonEmpty(raw, "pindaoleixing", "hangyefenlei", "hangyeleixing", "changjianfenlei", "baikeleixing"),
		Platform:   firstNonEmpty(raw, "zonghemenhu", "pingtai"),
		Industry:   firstNonEmpty(raw, "tebiehangye", "kefaleixing", "wangzhanleixing"),
		Weight:     mapInt(raw, "meitiquanzhong"),
		Fans:       firstNonEmpty(raw, "cankaofensishu", "wxcankaofensi", "wbcankaofensi", "fensiliang"),
		Speed:      firstNonEmpty(raw, "chugaosudu", "fabusudu", "chugaoshijian"),
		LinkType:   firstNonEmpty(raw, "lianjieleixing", "lianxifangshi"),
		AIInclude:  mapAIInclude(modelID, raw),
		// case_link / logo 会在前端以 <a href>/<img src> 渲染;上游内容不可信,
		// 落库前做协议白名单,过滤 javascript:/data: 等伪协议,防存储型 XSS。
		CaseLink: safeExternalURL(mapStr(raw, "meitianli")),
		Logo:     safeExternalURL(mapStr(raw, "meitiLOGO")),
		Remark:   mapStr(raw, "meitibeizhu"),
	}
	// status:上游显式回传 "0"(暂停)/"-1"(删除)必须保留——旧逻辑把 0 无条件归一成 1,
	// 导致上游明示暂停的资源在本地恒为"正常",照常展示可下单。
	// 字段缺失/空串/异常值仍按 1(正常)兜底,避免解析问题误下架整批资源。
	switch strings.TrimSpace(mapStr(raw, "status")) {
	case "0":
		r.Status = 0
	case "-1":
		r.Status = -1
	default:
		r.Status = 1
	}
	now := time.Now()
	r.FetchedAt = &now
	if b, err := json.Marshal(raw); err == nil {
		r.Raw = b
	}
	return r
}

// mapKuaiyiboResource 把快易播 3.0 /api/media/list 字段映射到统一资源表。
func mapKuaiyiboResource(modelID int, raw map[string]any) Resource {
	weight := mapInt(raw, "weight")
	if weight == 0 {
		weight = mapInt(raw, "pc_weight")
	}
	if mobile := mapInt(raw, "m_weight"); mobile > weight {
		weight = mobile
	}
	aiInclude := strings.Join(mapStringList(raw, "platform_recommend"), ",")
	linkParts := make([]string, 0, 2)
	for _, key := range []string{"url_type", "include_type"} {
		if value := strings.TrimSpace(mapStr(raw, key)); value != "" {
			linkParts = append(linkParts, value)
		}
	}
	r := Resource{
		ModelID:    modelID,
		ResourceID: mapInt64(raw, "id"),
		Name:       mapStr(raw, "name"),
		Price:      mapFloat(raw, "price_gaoji"),
		Area:       mapStr(raw, "area"),
		Category:   mapStr(raw, "taxonomy"),
		Platform:   mapStr(raw, "platform"),
		Industry:   firstNonEmpty(raw, "media", "sort_type", "description"),
		Weight:     weight,
		Fans:       mapStr(raw, "fans_num"),
		Speed:      mapStr(raw, "publish_time"),
		LinkType:   strings.Join(linkParts, " / "),
		AIInclude:  aiInclude,
		CaseLink:   safeExternalURL(mapStr(raw, "case_url")),
		Logo:       safeExternalURL(mapStr(raw, "logo")),
		Remark:     firstNonEmpty(raw, "remark", "description"),
		Status:     1,
	}
	now := time.Now()
	r.FetchedAt = &now
	if b, err := json.Marshal(raw); err == nil {
		r.Raw = b
	}
	return r
}

func mapStringList(m map[string]any, key string) []string {
	values, ok := m[key].([]any)
	if !ok {
		if strings.TrimSpace(mapStr(m, key)) == "" {
			return nil
		}
		return []string{mapStr(m, key)}
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text := strings.TrimSpace(anyToStr(value)); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// mapAIInclude 统一 AI 收录字段为可读字符串。
//
//   - 网络媒体:ai_include 是逗号分隔编码 → 映射为引擎名(如 "百度AI,元宝")
//   - 自媒体及其它:ai_include = 1 表示有 → "AI收录";0/空 → ""
func mapAIInclude(modelID int, raw map[string]any) string {
	s := strings.TrimSpace(mapStr(raw, "ai_include"))
	if s == "" || s == "0" {
		return ""
	}
	if modelID == ModelNews {
		return aiCodesToNames(s)
	}
	if s == "1" {
		return "AI收录"
	}
	return aiCodesToNames(s)
}

func aiCodesToNames(s string) string {
	parts := strings.Split(s, ",")
	names := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if name, ok := aiEngineMap[p]; ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, ",")
}

// safeExternalURL 只放行 http(s):// 的上游 URL,其余(javascript:/data: 等伪协议)一律置空。
//
// 上游资源/回执里的链接会在前端以 <a href>/<img src> 渲染,内容不可信,落库前做协议白名单防 XSS。
func safeExternalURL(u string) string {
	s := strings.TrimSpace(u)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return s
	}
	return ""
}

// firstNonEmpty 按 keys 顺序返回第一个非空字符串值。
func firstNonEmpty(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := mapStr(m, k); strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func mapStr(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func mapInt(m map[string]any, key string) int { return int(mapInt64(m, key)) }

func mapInt64(m map[string]any, key string) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case string:
		var n int64
		fmt.Sscanf(t, "%d", &n)
		return n
	}
	return 0
}

func mapFloat(m map[string]any, key string) float64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f
	}
	return 0
}
