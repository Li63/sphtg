package douyinlife

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
)

var douyinUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// The public official component uses douyinUID as the option value and
// douyinNickname as its label. A list is exposed only when one complete,
// successful response for the bound merchant has been observed.
func parseAccountOptions(raw []byte) ([]Account, error) {
	var response struct {
		StatusCode *int `json:"status_code"`
		Data       struct {
			Relations []struct {
				UID      json.RawMessage `json:"douyinUID"`
				Nickname string          `json:"douyinNickname"`
			} `json:"relations"`
			Total json.RawMessage `json:"total"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &response) != nil || response.StatusCode == nil || *response.StatusCode != 0 || response.Data.Relations == nil {
		return nil, errors.New("账号列表响应无效")
	}
	total, err := parseMillis(response.Data.Total)
	if err != nil || total < 0 || total != int64(len(response.Data.Relations)) || total > 200 {
		return nil, errors.New("账号列表不完整")
	}
	accounts := make([]Account, 0, len(response.Data.Relations))
	seenIDs := map[string]bool{}
	seenNames := map[string]bool{}
	for _, relation := range response.Data.Relations {
		id, err := accountIDValue(relation.UID)
		name := strings.TrimSpace(relation.Nickname)
		if err != nil || !douyinUIDPattern.MatchString(id) || name == "" || len(name) > 256 || seenIDs[id] || seenNames[name] {
			return nil, errors.New("账号选项不唯一或无效")
		}
		seenIDs[id] = true
		seenNames[name] = true
		accounts = append(accounts, Account{ID: id, Name: name})
	}
	return accounts, nil
}

func accountIDValue(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", errors.New("账号 ID 缺失")
	}
	if raw[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", err
		}
		return value, nil
	}
	var value json.Number
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value.String(), nil
}

func validAccountListRequest(postData string) bool {
	var request struct {
		Page    json.RawMessage `json:"page"`
		Size    json.RawMessage `json:"size"`
		Keyword string          `json:"keyword"`
	}
	if json.Unmarshal([]byte(postData), &request) != nil || request.Keyword != "" {
		return false
	}
	page, pageErr := rawCount(request.Page)
	size, sizeErr := rawCount(request.Size)
	return pageErr == nil && sizeErr == nil && (page == 0 || page == 1) && size == 200
}

func requestAccountMatch(postData, accountID string) bool {
	var body map[string]json.RawMessage
	if json.Unmarshal([]byte(postData), &body) != nil {
		return false
	}
	raw, exists := body["douyinUIDs"]
	if accountID == "" {
		return !exists || string(raw) == "null"
	}
	if !douyinUIDPattern.MatchString(accountID) || !exists {
		return false
	}
	var ids []json.RawMessage
	if json.Unmarshal(raw, &ids) != nil || len(ids) != 1 {
		return false
	}
	id, err := accountIDValue(ids[0])
	return err == nil && id == accountID
}

func openAccountDropdown(page *rod.Page) error {
	result, err := page.Timeout(5 * time.Second).Eval(`() => {
		const visible=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
		const triggers=[...document.querySelectorAll('span.leads-popper-trigger.leads-select-input-trigger.leads-multiple-select-input-trigger')]
			.filter(e=>visible(e)&&e.textContent.includes('抖音账号'));
		if(triggers.length!==1)return false;
		const arrow=triggers[0].querySelector('.leads-select-arrow');
		const input=triggers[0].querySelector('.leads-select-input[tabindex="0"]');
		const target=arrow&&visible(arrow)?arrow:input;
		if(!target)return false;
		target.click();return true;
	}`)
	if err != nil || !result.Value.Bool() {
		return errors.New("无法打开官方抖音账号筛选控件")
	}
	return nil
}

func selectOfficialAccount(page *rod.Page, account Account) error {
	trySelect := func() (bool, error) {
		result, err := page.Timeout(5*time.Second).Eval(`(name) => {
		const visible=e=>!!(e.offsetWidth||e.offsetHeight||e.getClientRects().length);
			const buttons=[...document.querySelectorAll('button')]
				.filter(e=>visible(e)&&e.innerText.trim()==='确定');
			if(buttons.length!==1)return false;
			let root=buttons[0].parentElement;
			while(root && !(root.innerText.includes('全选') && root.innerText.includes(name)))root=root.parentElement;
			if(!root)return false;
			const items=[...root.querySelectorAll('*')]
				.filter(e=>visible(e)&&e.children.length===0&&e.textContent.trim()===name);
			if(items.length!==1)return false;
			items[0].click();
			buttons[0].click();
			return true;
	}`, account.Name)
		return err == nil && result.Value.Bool(), err
	}
	if selected, err := trySelect(); err == nil && selected {
		return nil
	}
	if err := openAccountDropdown(page); err != nil {
		return err
	}
	if selected, err := trySelect(); err != nil || !selected {
		return errors.New("官方账号控件没有唯一匹配的选项")
	}
	// Request body validation is the final proof that this UI action selected
	// the intended ID. A visible name alone is insufficient.
	return nil
}

func accountInOptions(options []Account, id string) (Account, bool) {
	for _, option := range options {
		if option.ID == id {
			return option, true
		}
	}
	return Account{}, false
}
