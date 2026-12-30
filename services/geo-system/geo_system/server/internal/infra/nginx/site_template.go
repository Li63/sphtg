package nginx

import "strings"

// 「客户自有域名」HTTPS 站点配置的统一渲染器。
//
// 同一份模板供两处使用,确保 nginx 文件里的路径/端口与 config.yaml(custom_certs_dir /
// custom_domains_conf)、cron(GEO_WEBROOT)三者永远一致,杜绝手动对齐出错:
//   - 节点发布包打包期:用节点默认值渲染,随包带出 deploy/nginx/(见 domain/node);
//   - 安装向导生成期:用实际探测到的端口/路径渲染,直接落到安装目录(见 domain/install)。
//
// 模板是 panel 无关的 stock nginx 变量证书方案(nginx >= 1.15.9):据 SNI 动态选证书,
// 证书文件变更下次握手即生效、无需 reload;server_name 清单由 geo-server reconciler 维护。

// SiteParams 渲染参数。所有路径用绝对路径。
type SiteParams struct {
	BackendAddr string // 后端地址,如 127.0.0.1:8300(节点)/ 127.0.0.1:8200(中心)
	CertDir     string // 自有域名证书根目录;须 == config.yaml site.custom_certs_dir
	DomainsConf string // server_name 清单文件;须 == config.yaml site.custom_domains_conf
	AcmeWebroot string // ACME HTTP-01 webroot;须 == cron 的 GEO_WEBROOT
	Var         string // nginx map 变量前缀(仅字母数字下划线),如 node / center;多文件共存时须互不相同
}

// DomainsListPlaceholder 返回 server_name 清单文件的初始占位内容(geo-server 会自动覆盖维护)。
func DomainsListPlaceholder() string {
	return "# 本文件由 geo-server 自动维护(客户自有域名 server_name 清单),请勿手改。\n" +
		"# 来源 = 代理白标已校验域名 + 企业官网已发布且有 ICP 域名;增删后 geo-server 自动 nginx reload。\n" +
		"server_name " + noCustomerPlaceholder + ";\n"
}

// RenderCustomerDomainsSite 渲染「客户自有域名」HTTPS 站点配置。
func RenderCustomerDomainsSite(p SiteParams) string {
	v := sanitizeVar(p.Var)
	certDir := strings.TrimRight(p.CertDir, "/")
	r := strings.NewReplacer(
		"{{VAR}}", v,
		"{{CERT_DIR}}", certDir,
		"{{DOMAINS_CONF}}", p.DomainsConf,
		"{{ACME}}", strings.TrimRight(p.AcmeWebroot, "/"),
		"{{BACKEND}}", p.BackendAddr,
	)
	return r.Replace(customerDomainsSiteTemplate)
}

// SanitizeVar 导出版,供其它包(如 customdomain)算出与本模板一致的 map 变量名 / marker。
func SanitizeVar(s string) string { return sanitizeVar(s) }

// sanitizeVar 把变量前缀里的非 [A-Za-z0-9_] 字符换成下划线,保证是合法 nginx 变量名;空则用 cust。
func sanitizeVar(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "cust"
	}
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
			b.WriteRune(c)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

const customerDomainsSiteTemplate = `# =============================================================================
#「客户自有域名」HTTPS 站点(stock nginx,变量证书)—— 自动生成,可手改。
#
# 作为一个【新增的独立站点】,只精确接管「已接入的客户自有域名」,反代到后端 {{BACKEND}},
# 与你的主域名 vhost 并存、互不影响。证书据 SNI 动态选,变更下次握手即生效、无需 reload。
#
# 三处路径已对齐(改一处就要同步改另两处):
#   - 证书目录 {{CERT_DIR}}            == config.yaml: site.custom_certs_dir
#   - 清单文件 {{DOMAINS_CONF}}        == config.yaml: site.custom_domains_conf
#   - /.well-known root {{ACME}}       == cron 的 GEO_WEBROOT(geo-cert-cron.sh)
#
# 客户域名在其证书签好【之前】访问会是 TLS 错误(找不到证书文件),签好即恢复 —— 预期行为。
# =============================================================================

# 按 SNI 映射客户证书路径;空 SNI(无 SNI 老客户端)兜底到 _fallback 证书。
map $ssl_server_name $geo_{{VAR}}_cust_cert {
    default                         {{CERT_DIR}}/_fallback/fullchain.pem;  # 兜底证书:换成你主域名证书或自签证书
    "~*^(?<sni_c>[A-Za-z0-9.-]+)$"  {{CERT_DIR}}/$sni_c/fullchain.pem;
}
map $ssl_server_name $geo_{{VAR}}_cust_key {
    default                         {{CERT_DIR}}/_fallback/privkey.pem;
    "~*^(?<sni_k>[A-Za-z0-9.-]+)$"  {{CERT_DIR}}/$sni_k/privkey.pem;
}

server {
    listen 80;
    listen 443 ssl;
    http2 on;

    # 【共享 IP 时绝不能加 default_server,否则会抢本机其他站点(含主域名)的漏网流量】
    # 客户域名清单由 geo-server 自动维护:增删后自动 nginx reload(无客户域名时是 .invalid 占位)。
    include {{DOMAINS_CONF}};

    ssl_certificate     $geo_{{VAR}}_cust_cert;
    ssl_certificate_key $geo_{{VAR}}_cust_key;

    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_ciphers EECDH+CHACHA20:EECDH+AES128:RSA+AES128:EECDH+AES256:RSA+AES256:!MD5;
    ssl_prefer_server_ciphers on;
    ssl_session_cache shared:SSL:10m;
    ssl_session_timeout 10m;
    add_header Strict-Transport-Security "max-age=31536000";
    error_page 497 https://$host$request_uri;

    # ACME HTTP-01 验证目录(acme.sh --webroot 写到这里;须与 cron 的 GEO_WEBROOT 一致)
    location /.well-known/ {
        root {{ACME}};
    }
    if ($uri ~ "^/\.well-known/.*\.(php|jsp|py|js|css|lua|ts|go|zip|tar\.gz|rar|7z|sql|bak)$") {
        return 403;
    }

    # HTTP -> HTTPS(放过 .well-known,避免打断 ACME 验证)
    set $geo_{{VAR}}_redir 1;
    if ($server_port != 443) { set $geo_{{VAR}}_redir 2; }
    if ($uri ~ /\.well-known/) { set $geo_{{VAR}}_redir 1; }
    if ($geo_{{VAR}}_redir = 2) { rewrite ^(/.*)$ https://$host$1 permanent; }

    # 反代到后端(Host 必须透传:后端按 Host 反查客户官网站点)
    location / {
        proxy_pass http://{{BACKEND}};
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        # SSE 流式输出友好
        proxy_buffering off;
        proxy_connect_timeout 30s;
        proxy_read_timeout 86400s;
        proxy_send_timeout 30s;
    }
}
`
