// certstatus.go 自有域名「证书签发状态 + 预计签发时间」推导(企业官网 / 代理白标共用)。
//
// 取向:纯推导,不引入任何持久化状态——证书是否已签发以【本机证书目录落盘文件】为单一事实来源
// (与 nginx 变量证书、cron geo-cert-cron.sh 读写同一目录),DNS/资格条件由调用方据各自口径算好传入。
// 因此既无需新增 DB 列、也无需 cron 回调,且永远反映真实落盘状态。仅做只读 stat + 解析,可被前端轮询。
package customdomain

import (
	"crypto/x509"
	"encoding/pem"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CertCronIntervalSecs 平台自动签发/续期 cron 周期。
// 与 deploy/scripts/geo-cert-setup.sh 写入 crontab 的「*/10 * * * *」一致,用于估算签发等待上界。
// 改 cron 周期须同步改这里(仅影响前端展示文案,不影响签发本身)。
const CertCronIntervalSecs = 600

// certIssueGraceSecs cron 命中后 acme HTTP-01 验证 + 签发 + 落盘的额外耗时余量(经验值)。
// 「已等待」超过 cron 周期 + 该余量仍无证书 → 判为「签发偏慢」,提示排查 DNS / 80 端口。
const certIssueGraceSecs = 180

// certDomainRe 严格 FQDN(至少一个点、各 label 合法、无 .. / 斜杠),拼证书目录路径前兜底防穿越。
var certDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CertFile 某自有域名在证书目录里的落盘状态(纯文件系统读取,不依赖 DB / 网络)。
type CertFile struct {
	Exists    bool      // fullchain.pem 存在(= 已自动签发或已手动上传)
	Manual    bool      // .manual 标记存在(用户手动上传,cron 自动签会跳过不覆盖)
	NotBefore time.Time // 叶子证书生效时间(解析失败为零值)
	NotAfter  time.Time // 叶子证书到期时间(解析失败为零值)
}

// ReadCertFile 读取 <certDir>/<domain>/ 下的证书落盘状态。
// certDir 为空、domain 非法、或 fullchain.pem 不存在时返回 Exists=false 的零值。
func ReadCertFile(certDir, domain string) CertFile {
	var cf CertFile
	certDir = strings.TrimSpace(certDir)
	domain = strings.ToLower(strings.TrimSpace(domain))
	if certDir == "" || domain == "" || !certDomainRe.MatchString(domain) {
		return cf
	}
	dir := filepath.Join(certDir, domain)
	if _, err := os.Stat(filepath.Join(dir, ".manual")); err == nil {
		cf.Manual = true
	}
	b, err := os.ReadFile(filepath.Join(dir, "fullchain.pem"))
	if err != nil {
		return cf // 不存在 = 尚未签发
	}
	cf.Exists = true
	if leaf := parseLeafCert(b); leaf != nil {
		cf.NotBefore = leaf.NotBefore
		cf.NotAfter = leaf.NotAfter
	}
	return cf
}

// parseLeafCert 取 PEM 链里第一张证书(叶子)解析有效期;失败返回 nil(不致命,状态仍可展示)。
func parseLeafCert(pemBytes []byte) *x509.Certificate {
	for {
		block, rest := pem.Decode(pemBytes)
		if block == nil {
			return nil
		}
		if block.Type == "CERTIFICATE" {
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil
			}
			return c
		}
		pemBytes = rest
	}
}

// DomainTLSStatus 自有域名「签发状态 + 预计签发时间」统一视图(企业官网 / 代理白标共用,前端直接渲染)。
type DomainTLSStatus struct {
	Domain           string   `json:"domain"`
	State            string   `json:"state"` // unbound|awaiting|issuing|issued|manual|delayed
	Label            string   `json:"label"` // 中文状态短语
	Hint             string   `json:"hint"`  // 一句话说明/指引
	Eligible         bool     `json:"eligible"`
	Blockers         []string `json:"blockers,omitempty"`  // 未满足的签发前置条件(中文)
	CertIssued       bool     `json:"cert_issued"`         // 证书已落盘(自动签或手动)
	Manual           bool     `json:"manual"`              // 证书为手动上传
	NotAfter         string   `json:"not_after,omitempty"` // 有效期至(RFC3339;无证书/解析失败为空)
	DaysRemaining    *int     `json:"days_remaining,omitempty"`
	WaitedSecs       *int     `json:"waited_secs,omitempty"` // 自满足条件起已等待
	EtaSecs          *int     `json:"eta_secs,omitempty"`    // 预计还需(上界,基于 cron 周期)
	CronIntervalSecs int      `json:"cron_interval_secs"`
}

// TLSStatusInput BuildDomainTLSStatus 的输入。调用方据各自资格口径算好 Eligible/Blockers/EligibleSince:
//   - 企业官网:已发布 + 有 ICP + 已 DNS 校验;EligibleSince = max(domain_verified_at, published_at)
//   - 代理白标:已 DNS 校验;EligibleSince = domain_verified_at
type TLSStatusInput struct {
	Domain        string
	Eligible      bool
	Blockers      []string
	EligibleSince *time.Time
	CertDir       string
	Now           time.Time // 可空,零值时取 time.Now()(便于测试注入)
}

// BuildDomainTLSStatus 据「DB 资格 + 本机证书目录落盘」推导统一状态(单一事实来源,两端共用)。
func BuildDomainTLSStatus(in TLSStatusInput) DomainTLSStatus {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	st := DomainTLSStatus{
		Domain:           strings.ToLower(strings.TrimSpace(in.Domain)),
		Eligible:         in.Eligible,
		Blockers:         in.Blockers,
		CronIntervalSecs: CertCronIntervalSecs,
	}
	if st.Domain == "" {
		st.State = "unbound"
		st.Label = "未绑定域名"
		st.Hint = "填写并保存自有域名、完成 DNS 校验后,平台会自动签发 HTTPS 证书。"
		return st
	}

	cf := ReadCertFile(in.CertDir, st.Domain)
	st.CertIssued = cf.Exists
	st.Manual = cf.Manual
	if !cf.NotAfter.IsZero() {
		st.NotAfter = cf.NotAfter.Format(time.RFC3339)
		// 向上取整:剩 12 小时应显示「剩 1 天」而非「0 天」(0 天会被误读为已过期)。
		days := int(math.Ceil(cf.NotAfter.Sub(now).Hours() / 24))
		st.DaysRemaining = &days
	}

	switch {
	case cf.Manual:
		st.State = "manual"
		st.Label = "已启用(手动上传证书)"
		st.Hint = "当前使用你手动上传的证书,平台不再自动签发/续期;到期前请自行更新,或移除以改回平台自动签。"
	case cf.Exists:
		st.State = "issued"
		st.Label = "已签发,HTTPS 已生效"
		if !cf.NotAfter.IsZero() {
			st.Hint = "证书已生效,有效期至 " + cf.NotAfter.Format("2006-01-02") + ",平台会在到期前自动续期,无需操作。"
		} else {
			st.Hint = "证书已自动签发并生效,平台会在到期前自动续期,无需操作。"
		}
	case !in.Eligible:
		st.State = "awaiting"
		st.Label = "待满足签发条件"
		st.Hint = blockersHint(in.Blockers)
	default:
		// 已满足签发条件、证书尚未落盘 → 排队等后台 cron 自动签。
		etaUpper := CertCronIntervalSecs + certIssueGraceSecs
		if in.EligibleSince != nil {
			waited := max(int(now.Sub(*in.EligibleSince).Seconds()), 0)
			st.WaitedSecs = &waited
			if waited > etaUpper {
				st.State = "delayed"
				st.Label = "签发用时偏长"
				st.Hint = "已等待 " + humanMins(waited) + ",证书仍未签出。请检查:① 域名是否仍 CNAME 指向平台靶点;" +
					"② 服务器 80 端口是否可达(acme 走 HTTP-01 验证)。后台仍每 10 分钟自动重试。"
				return st
			}
			eta := etaUpper - waited
			st.EtaSecs = &eta
		} else {
			eta := etaUpper
			st.EtaSecs = &eta
		}
		st.State = "issuing"
		st.Label = "证书签发中"
		st.Hint = "已满足签发条件,平台后台每 10 分钟自动签发一次,通常 10 分钟内完成,请稍候。"
	}
	return st
}

// blockersHint 据未满足项拼「待配置」指引。
func blockersHint(blockers []string) string {
	if len(blockers) == 0 {
		return "完成相关配置后,平台会自动签发 HTTPS 证书。"
	}
	return "请先完成:" + strings.Join(blockers, "、") + "。完成后平台每 10 分钟自动签发一次,通常 10 分钟内生效。"
}

// humanMins 把秒数粗化为「N 分钟」文案(不足 1 分钟特判)。
func humanMins(secs int) string {
	m := secs / 60
	if m <= 0 {
		return "不到 1 分钟"
	}
	return strconv.Itoa(m) + " 分钟"
}
