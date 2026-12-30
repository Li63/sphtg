package douyinlife

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"
)

const dateInputSelector = `input[placeholder="开始时间 ～ 结束时间"]`

var isoDatePattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

func matchesDateValue(value, start, end string) bool {
	dates := isoDatePattern.FindAllString(value, -1)
	return len(dates) == 2 && dates[0] == start && dates[1] == end
}

func DateRangeMatches(page *rod.Page, start, end string) bool {
	res, err := page.Timeout(5 * time.Second).Eval(`() => {
		const el=document.querySelector('input[placeholder="开始时间 ～ 结束时间"]');
		return el ? el.value : '';
	}`)
	return err == nil && matchesDateValue(res.Value.Str(), start, end)
}

// SelectDateRange operates the official date control and checks the value
// displayed by that control before any metric is read. A failed selection
// never falls through to data from a previous date range.
func SelectDateRange(page *rod.Page, start, end string) error {
	matches := func() bool { return DateRangeMatches(page, start, end) }
	if matches() {
		return nil
	}
	el, err := page.Timeout(5 * time.Second).Element(dateInputSelector)
	if err != nil {
		return errors.New("未找到来客日期筛选控件")
	}
	// The observed official control is readonly. Keep the text-entry path only
	// for a future version that explicitly permits editing.
	readonly, _ := el.Attribute("readonly")
	if readonly == nil {
		_ = el.Click(proto.InputMouseButtonLeft, 1)
		_ = el.SelectAllText()
		if el.Input(start+" ～ "+end) == nil {
			_ = el.Type(input.Enter)
			time.Sleep(800 * time.Millisecond)
			if matches() {
				return nil
			}
		}
	}
	// The observed site exposes a double-month .leads-date-view calendar.
	if err := selectCalendarDate(page, start); err != nil {
		return err
	}
	if err := selectCalendarDate(page, end); err != nil {
		return err
	}
	for attempt := 0; attempt < 20; attempt++ {
		if matches() {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("来客日期控件未确认请求的日期范围")
}

func selectCalendarDate(page *rod.Page, target string) error {
	parsed, err := time.Parse("2006-01-02", target)
	if err != nil || parsed.Format("2006-01-02") != target {
		return errors.New("请求日期格式无效")
	}
	if _, err := page.Timeout(5 * time.Second).Element(dateInputSelector); err != nil {
		return err
	}
	open, err := page.Timeout(5 * time.Second).Eval(`() => [...document.querySelectorAll('.leads-date-view')].some(e => !!(e.offsetWidth || e.offsetHeight || e.getClientRects().length))`)
	if err != nil {
		return err
	}
	if !open.Value.Bool() {
		if err := openDatePicker(page); err != nil {
			return err
		}
	}
	for attempt := 0; attempt < 16; attempt++ {
		res, err := page.Timeout(5 * time.Second).Eval(`() => {
			const vis=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
			const views=[...document.querySelectorAll('.leads-date-view')].filter(vis);
			return JSON.stringify(views.map(v=>{
				const title=v.querySelector('.leads-date-nav')?.textContent||'';
				const match=title.match(/(\d{4})\s*年\s*(\d{1,2})\s*月/);
				return match?match[1]+'-'+match[2].padStart(2,'0'):'';
			}));
		}`)
		if err != nil {
			return err
		}
		var months []string
		if json.Unmarshal([]byte(res.Value.Str()), &months) != nil {
			return errors.New("无法读取来客日历")
		}
		viewIndex, direction, err := calendarDecision(months, target)
		if err != nil {
			return err
		}
		if viewIndex >= 0 {
			day := fmt.Sprintf("%d", parsed.Day())
			return clickCalendarDay(page, viewIndex, target[:7], day)
		}
		clicked, navErr := clickCalendarNavigation(page, direction)
		if navErr != nil {
			return navErr
		}
		if !clicked {
			return errors.New("无法切换来客日历月份")
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("请求日期超出来客日历可选范围")
}

// The month heading can render before its day grid. Rod may also fail to
// resolve a freshly rendered node even when a later DOM probe finds one.
// Retry only within the confirmed month; never navigate away or select an
// ambiguous day. The caller checks the selected range before reading data.
func clickCalendarDay(page *rod.Page, viewIndex int, month, day string) error {
	lastCount, selected, err := retryCalendarDaySelection(6,
		func() (int, error) { return calendarDayCount(page, viewIndex, month, day) },
		func() error {
			cell, err := page.Timeout(600 * time.Millisecond).ElementByJS(rod.Eval(calendarDayElementJS, viewIndex, month, day))
			if err != nil {
				return err
			}
			// Click the inner day item; its wrapper can leave the range unchanged.
			return cell.Click(proto.InputMouseButtonLeft, 1)
		},
		func() { time.Sleep(150 * time.Millisecond) },
	)
	if err != nil {
		return err
	}
	if lastCount > 1 {
		return fmt.Errorf("来客日历日期不唯一（%s，候选 %d）", month, lastCount)
	}
	if selected {
		return nil
	}
	// A unique DOM day is sufficient for an atomic in-page click when Rod
	// cannot retain its remote element across a calendar rerender.
	res, err := page.Timeout(2*time.Second).Eval(`(index, month, day) => {
			const vis=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
			const views=[...document.querySelectorAll('.leads-date-view')].filter(vis);
			const view=views[index];
			if(!view)return false;
			const title=view.querySelector('.leads-date-nav')?.textContent||'';
			const match=title.match(/(\d{4})\s*年\s*(\d{1,2})\s*月/);
			if(!match||match[1]+'-'+match[2].padStart(2,'0')!==month)return false;
			const cells=[...view.querySelectorAll('.leads-date-date.leads-date-item')]
				.filter(e=>vis(e)&&e.textContent.trim()===day&&e.closest('.leads-date-grid-in,.leads-date-grid-start')&&
					!e.closest('.leads-date-grid-prev,.leads-date-grid-next,.leads-date-disabled,[aria-disabled="true"]'));
			if(cells.length!==1)return false;
			cells[0].click();
			return true;
	}`, viewIndex, month, day)
	if err == nil && res.Value.Bool() {
		return nil
	}
	return fmt.Errorf("来客日历中的日期不可选择（%s，候选 %d）", month, lastCount)
}

func retryCalendarDaySelection(attempts int, count func() (int, error), click func() error, pause func()) (lastCount int, selected bool, err error) {
	for attempt := 0; attempt < attempts; attempt++ {
		lastCount, err = count()
		if err != nil || lastCount > 1 {
			return lastCount, false, err
		}
		if lastCount == 1 && click() == nil {
			return lastCount, true, nil
		}
		if attempt+1 < attempts {
			pause()
		}
	}
	return lastCount, false, nil
}

const calendarDayElementJS = `(index, month, day) => {
	const vis=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
	const views=[...document.querySelectorAll('.leads-date-view')].filter(vis);
	const view=views[index];
	if(!view)return null;
	const title=view.querySelector('.leads-date-nav')?.textContent||'';
	const match=title.match(/(\d{4})\s*年\s*(\d{1,2})\s*月/);
	if(!match||match[1]+'-'+match[2].padStart(2,'0')!==month)return null;
	const cells=[...view.querySelectorAll('.leads-date-date.leads-date-item')]
		.filter(e=>vis(e)&&e.textContent.trim()===day&&e.closest('.leads-date-grid-in,.leads-date-grid-start')&&
			!e.closest('.leads-date-grid-prev,.leads-date-grid-next,.leads-date-disabled,[aria-disabled="true"]'));
	return cells.length===1?cells[0]:null;
}`

func calendarDayCount(page *rod.Page, viewIndex int, month, day string) (int, error) {
	res, err := page.Timeout(2*time.Second).Eval(`(index, month, day) => {
		const vis=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
		const views=[...document.querySelectorAll('.leads-date-view')].filter(vis);
		const view=views[index];
		if(!view)return 0;
		const title=view.querySelector('.leads-date-nav')?.textContent||'';
		const match=title.match(/(\d{4})\s*年\s*(\d{1,2})\s*月/);
		if(!match||match[1]+'-'+match[2].padStart(2,'0')!==month)return 0;
		return [...view.querySelectorAll('.leads-date-date.leads-date-item')]
			.filter(e=>vis(e)&&e.textContent.trim()===day&&e.closest('.leads-date-grid-in,.leads-date-grid-start')&&
				!e.closest('.leads-date-grid-prev,.leads-date-grid-next,.leads-date-disabled,[aria-disabled="true"]')).length;
	}`, viewIndex, month, day)
	if err != nil {
		return 0, err
	}
	return res.Value.Int(), nil
}

func calendarDecision(months []string, target string) (viewIndex int, direction string, err error) {
	if len(months) == 0 {
		return -1, "", errors.New("来客日历没有可用日期")
	}
	month := target[:7]
	for index, candidate := range months {
		if candidate == "" {
			return -1, "", errors.New("无法识别来客日历月份")
		}
		if candidate == month {
			return index, "", nil
		}
	}
	if strings.Compare(month, months[0]) < 0 {
		return -1, "prev", nil
	}
	if strings.Compare(month, months[len(months)-1]) > 0 {
		return -1, "next", nil
	}
	return -1, "", errors.New("来客日历月份排列异常")
}

func openDatePicker(page *rod.Page) error {
	res, err := page.Timeout(5 * time.Second).Eval(`() => {
		const inputs=[...document.querySelectorAll('input[placeholder="开始时间 ～ 结束时间"]')]
			.filter(e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length));
		if(inputs.length!==1)return false;
		let target=inputs[0];
		for(let depth=0;target&&depth<5;depth++,target=target.parentElement){
			if(getComputedStyle(target).pointerEvents==='none')continue;
			target.click();return true;
		}
		return false;
	}`)
	if err != nil {
		return err
	}
	if !res.Value.Bool() {
		return errors.New("无法打开来客日期筛选控件")
	}
	return nil
}

func clickCalendarNavigation(page *rod.Page, direction string) (bool, error) {
	res, err := page.Timeout(2*time.Second).Eval(`(direction) => {
		const vis=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
		const views=[...document.querySelectorAll('.leads-date-view')].filter(vis);
		if(!views.length)return false;
		const view=direction==='prev'?views[0]:views[views.length-1];
		const selector=direction==='prev'?'.leads-date-nav-prev':'.leads-date-nav-next';
		const hit=view.querySelector(selector);
		return !!hit&&vis(hit);
	}`, direction)
	if err != nil {
		return false, err
	}
	if !res.Value.Bool() {
		return false, nil
	}
	button, err := page.Timeout(3 * time.Second).ElementByJS(rod.Eval(`(direction) => {
		const vis=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
		const views=[...document.querySelectorAll('.leads-date-view')].filter(vis);
		const view=direction==='prev'?views[0]:views[views.length-1];
		return view?.querySelector(direction==='prev'?'.leads-date-nav-prev':'.leads-date-nav-next')||null;
	}`, direction))
	if err != nil {
		return false, err
	}
	if err := button.Click(proto.InputMouseButtonLeft, 1); err != nil {
		return false, err
	}
	return true, nil
}
