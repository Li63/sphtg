<?php
/**
 * GEO 系统 · PbootCMS 免登录发布接入插件
 *
 * 用途:接收 GEO 系统推送的文章并写入本站(PbootCMS 3.x),无需后台账号、不改动网站任何代码。
 * 部署:把本文件上传到网站根目录(与 index.php、config 目录同级),保持文件名 geo-connector.php;
 *       回到 GEO 系统「自定义站点」点「测试连接」验证。
 * 安全:通信密钥已在下载时自动内置;所有请求须携带 HMAC-SHA256 签名且时间戳在 5 分钟窗口内,
 *       签名不符一律拒绝。本文件只会「新增文章 / 保存图片」,不会读取或修改站点其它数据。
 *
 * 若从 GEO 系统重新生成了密钥,请重新下载本文件覆盖上传。
 */

define('GEO_SECRET', '{{GEO_SECRET}}');
define('GEO_PLUGIN_VERSION', '1.0.0');
define('GEO_CMS_KIND', 'pbootcms');
define('GEO_TS_TOLERANCE', 300);        // 签名时间窗(秒)
define('GEO_MAX_BODY', 67108864);       // 请求体护栏 64MB
define('GEO_MAX_IMAGE', 10485760);      // 单图护栏 10MB(GEO 侧默认单图 ≤5MB)

error_reporting(0);
@ini_set('display_errors', '0');

geo_guard_entry();

try {
    geo_main();
} catch (Throwable $e) {   // PHP 7+
    geo_out(500, array('ok' => false, 'msg' => '插件内部错误:' . $e->getMessage()));
} catch (Exception $e) {   // PHP 5.6 兜底
    geo_out(500, array('ok' => false, 'msg' => '插件内部错误:' . $e->getMessage()));
}

/* ───────────────────────────── 入口与协议 ───────────────────────────── */

/** 非法访问(直接浏览/扫描器)一律 404 空响应,不暴露任何信息。 */
function geo_guard_entry()
{
    if ($_SERVER['REQUEST_METHOD'] !== 'POST'
        || geo_header('X-Geo-Timestamp') === '' || geo_header('X-Geo-Signature') === '') {
        header('HTTP/1.1 404 Not Found');
        exit;
    }
}

function geo_main()
{
    $secret = GEO_SECRET;
    if ($secret === '' || strpos($secret, '{{') !== false) {
        geo_out(500, array('ok' => false, 'msg' => '插件未配置通信密钥,请从 GEO 系统「自定义站点」重新下载'));
    }

    $len = isset($_SERVER['CONTENT_LENGTH']) ? (int)$_SERVER['CONTENT_LENGTH'] : 0;
    if ($len > GEO_MAX_BODY) {
        geo_out(413, array('ok' => false, 'msg' => '请求体过大'));
    }
    $body = file_get_contents('php://input');
    if ($body === false || $body === '') {
        geo_out(400, array('ok' => false, 'msg' => '请求体为空(若文章带图较大,请调大 PHP post_max_size)'));
    }

    // 签名:hex(HMAC-SHA256(secret, timestamp + "." + rawBody)),时间窗 ±300s 防重放。
    $ts  = geo_header('X-Geo-Timestamp');
    $sig = strtolower(geo_header('X-Geo-Signature'));
    if (!preg_match('/^\d{1,20}$/', $ts) || abs(time() - (int)$ts) > GEO_TS_TOLERANCE) {
        geo_out(401, array('ok' => false, 'msg' => '时间戳无效或超出窗口(请检查服务器时间是否准确)'));
    }
    $want = hash_hmac('sha256', $ts . '.' . $body, $secret);
    if (!hash_equals($want, $sig)) {
        geo_out(401, array('ok' => false, 'msg' => '签名校验失败(请确认 GEO 系统里的通信密钥与本插件一致)'));
    }

    $req = json_decode($body, true);
    if (!is_array($req) || !isset($req['type'])) {
        geo_out(400, array('ok' => false, 'msg' => '请求体不是合法 JSON'));
    }

    if ($req['type'] === 'ping') {
        geo_ping();
    } elseif ($req['type'] === 'article.publish') {
        $art = isset($req['article']) && is_array($req['article']) ? $req['article'] : null;
        if (!$art) {
            geo_out(400, array('ok' => false, 'msg' => '缺少 article 载荷'));
        }
        geo_publish($art);
    } else {
        geo_out(400, array('ok' => false, 'msg' => '未知请求类型'));
    }
}

/** 测试连接:验证数据库可连,带回 CMS 版本、可发文栏目列表、PHP 上传限制。 */
function geo_ping()
{
    $db = geo_db();
    $cats = geo_list_categories($db);
    geo_out(200, array(
        'ok'         => true,
        'cms'        => GEO_CMS_KIND,
        'version'    => geo_cms_version($db),
        'plugin'     => GEO_PLUGIN_VERSION,
        'categories' => $cats,
        'limits'     => array(
            'post_max_size'       => (string)ini_get('post_max_size'),
            'upload_max_filesize' => (string)ini_get('upload_max_filesize'),
        ),
    ));
}

/** 发布一篇文章:幂等(source_id)→ 图片落盘替换 → 入库 → 回 {id, url}。 */
function geo_publish($art)
{
    $title = isset($art['title']) ? trim($art['title']) : '';
    $html  = isset($art['content_html']) ? $art['content_html'] : '';
    $scode = isset($art['category']) ? trim((string)$art['category']) : '';
    if ($title === '' || trim($html) === '') {
        geo_out(400, array('ok' => false, 'msg' => '标题或正文为空'));
    }
    if ($scode === '') {
        geo_out(400, array('ok' => false, 'msg' => '未指定栏目:请回 GEO 系统「自定义站点」测试连接后选择默认栏目'));
    }

    $db = geo_db();

    // 幂等:同一 source_id(GEO 侧文章标识,重试恒同值)只入库一次。
    // 先在 geo_pushlog(自带 InnoDB+唯一键)上【原子认领占位行】再建正文:旧实现"SELECT 查重→
    // 建正文→写 pushlog"不原子,并发/重发的两个同 source_id 请求都能通过查重、各建一篇正文
    // (重复建文),后到者才在 pushlog 撞唯一键报 500。认领失败即幂等返回/请稍后重试,绝不再建第二篇。
    $sourceID = isset($art['source_id']) ? substr(trim((string)$art['source_id']), 0, 64) : '';
    geo_ensure_pushlog($db);
    if ($sourceID !== '') {
        $claim = geo_claim_source($db, $sourceID);
        if (is_array($claim)) {
            geo_out(200, array('ok' => true, 'id' => (string)$claim['content_id'], 'url' => $claim['url'], 'msg' => '已存在,幂等跳过'));
        }
        if ($claim === 'in_flight') {
            // 503 → GEO 侧归"暂时不可用"按退避重试;届时占位已回填,自然幂等返回。
            geo_out(503, array('ok' => false, 'msg' => '同一文章正在入库中,请稍后重试'));
        }
    }

    $sort = geo_find_category($db, $scode);
    if (!$sort) {
        geo_out(400, array('ok' => false, 'msg' => '栏目不存在(编码 ' . $scode . '),请回 GEO 系统重新「测试连接」选择栏目'));
    }
    geo_assert_listable($db, $sort);

    // 图片:base64 落盘到本站上传目录并替换正文引用;url 模式替换为绝对外链。
    $html = geo_apply_images($html, isset($art['images']) && is_array($art['images']) ? $art['images'] : array());
    $ico  = geo_save_cover(isset($art['cover']) && is_array($art['cover']) ? $art['cover'] : array());

    $now      = date('Y-m-d H:i:s');
    $summary  = isset($art['summary']) ? trim($art['summary']) : '';
    if ($summary === '') {
        $summary = geo_excerpt($html, 150);
    }
    $keywords = '';
    if (isset($art['keywords']) && is_array($art['keywords'])) {
        $keywords = implode(',', array_slice(array_map('trim', $art['keywords']), 0, 10));
    }
    $status = (isset($art['publish_status']) && $art['publish_status'] === 'draft') ? 0 : 1;

    // 动态列白名单:只写目标表真实存在的列,兼容 PbootCMS 各小版本差异。
    // subscode…enclosure 七列在官方建表里 NOT NULL 且无 DEFAULT,不给值则 SQLite /
    // MySQL 严格模式下 INSERT 必失败——全部显式给空串(filename 留空 = CMS 按 id 生成 URL)。
    $row = array(
        'acode'       => isset($sort['acode']) && $sort['acode'] !== '' ? $sort['acode'] : 'cn',
        'scode'       => $sort['scode'],
        'subscode'    => '',
        'title'       => $title,
        'titlecolor'  => '',
        'subtitle'    => '',
        'filename'    => '',
        'outlink'     => '',
        'pics'        => '',
        'enclosure'   => '',
        'content'     => $html,
        'author'      => '',
        'source'      => '',
        'ico'         => $ico,
        'tags'        => $keywords,
        'keywords'    => $keywords,
        'description' => $summary,
        'date'        => $now,
        'sorting'     => 255,
        'status'      => $status,
        'istop'       => 0,
        'isrecommend' => 0,
        'isheadline'  => 0,
        'visits'      => 0,
        'likes'       => 0,
        'oppose'      => 0,
        'create_user' => 'geo',
        'update_user' => 'geo',
        'create_time' => $now,
        'update_time' => $now,
    );
    $table = geo_t($db, 'content');
    $cols  = geo_columns($db, $table);
    $data  = array();
    foreach ($row as $k => $v) {
        if (in_array($k, $cols, true)) {
            $data[$k] = $v;
        }
    }
    foreach (array('title', 'content', 'scode') as $must) {
        if (!isset($data[$must])) {
            geo_out(500, array('ok' => false, 'msg' => '内容表缺少必需字段 ' . $must . ',请联系服务方适配'));
        }
    }

    // MySQL 版 ay_content 默认 title varchar(50) / content varchar(10000):超长在严格模式必失败、
    // 非严格模式静默截断丢内容——按列真实长度前置校验给确切错误(SQLite 版是 TEXT 不受限;
    // 站点自行改过 mediumtext 等则自动不拦)。
    if ($db['dialect'] === 'mysql' && function_exists('mb_strlen')) {
        foreach (array('title' => $title, 'content' => $html) as $col => $val) {
            $limit = geo_mysql_varchar_limit($db, $table, $col);
            if ($limit > 0 && mb_strlen($val, 'UTF-8') > $limit) {
                geo_out(400, array('ok' => false, 'msg' => $col === 'title'
                    ? '标题超过对方站点字段上限(' . $limit . ' 字符),请缩短标题后重发'
                    : '正文超过对方站点字段上限(' . $limit . ' 字符):PbootCMS MySQL 版默认 content 为 varchar(10000),请站点管理员将 ' . $table . '.content 改为 MEDIUMTEXT 后重发'));
            }
        }
    }

    $id  = geo_insert($db, $table, $data);
    $url = geo_article_url($sort, $id);

    if ($sourceID !== '') {
        // 回填认领占位行(认领在前,这里恒为 UPDATE;绝不再 INSERT 撞唯一键)。
        geo_exec($db, 'UPDATE ' . geo_t($db, 'geo_pushlog') . ' SET content_id = ?, url = ? WHERE source_id = ?',
            array($id, $url, $sourceID));
    }

    geo_out(200, array('ok' => true, 'id' => (string)$id, 'url' => $url));
}

/**
 * 原子认领 source_id:凭 geo_pushlog 唯一键 INSERT 占位行(content_id=0)。
 * 返回:
 *   'claimed'                → 本请求抢到,继续建正文;
 *   array(content_id,url)    → 已有成品,调用方幂等返回;
 *   'in_flight'              → 他人正在处理(占位 <10 分钟),调用方回「稍后重试」。
 * 占位超过 10 分钟未回填视为遗孤(进程中途崩溃),由本请求接管重试。
 */
function geo_claim_source($db, $sourceID)
{
    $now = date('Y-m-d H:i:s');
    try {
        geo_exec($db, 'INSERT INTO ' . geo_t($db, 'geo_pushlog') . " (source_id, content_id, url, created_at) VALUES (?, 0, '', ?)",
            array($sourceID, $now));
        return 'claimed';
    } catch (Exception $e) {
        $dup = geo_q($db, 'SELECT content_id, url, created_at FROM ' . geo_t($db, 'geo_pushlog') . ' WHERE source_id = ?', array($sourceID));
        if (!$dup) {
            throw $e; // 非唯一键冲突(表坏/权限等):原样抛给顶层按 500 输出
        }
        if ((int)$dup[0]['content_id'] > 0) {
            return $dup[0];
        }
        $ts = strtotime($dup[0]['created_at']);
        if ($ts !== false && (time() - $ts) < 600) {
            return 'in_flight';
        }
        geo_exec($db, 'UPDATE ' . geo_t($db, 'geo_pushlog') . ' SET created_at = ? WHERE source_id = ? AND content_id = 0',
            array($now, $sourceID));
        return 'claimed';
    }
}

/* ───────────────────────────── PbootCMS 适配 ───────────────────────────── */

/**
 * 可发文栏目列表。单页/列表之分不在栏目表,而在模型表(ay_model.type:1=单页,2=列表,
 * 官方文档 [sort:type] 语义),栏目经 mcode 关联;外链栏目(outlink 非空)也不能承载文章。
 * 缺表/缺列时对应过滤自动退化跳过,兼容各小版本。
 */
function geo_list_categories($db)
{
    $sortT = geo_t($db, 'content_sort');
    $cols  = geo_columns($db, $sortT);
    $sql   = 'SELECT s.scode, s.name FROM ' . $sortT . ' s';
    $where = array();
    if (in_array('mcode', $cols, true) && geo_table_exists($db, geo_t($db, 'model'))) {
        $sql    .= ' LEFT JOIN ' . geo_t($db, 'model') . ' m ON s.mcode = m.mcode';
        $where[] = '(m.type = 2 OR m.type IS NULL)'; // 2=列表(可挂文章),1=单页
    }
    if (in_array('status', $cols, true)) {
        $where[] = 's.status = 1';
    }
    if (in_array('outlink', $cols, true)) {
        $where[] = "(s.outlink = '' OR s.outlink IS NULL)";
    }
    if ($where) {
        $sql .= ' WHERE ' . implode(' AND ', $where);
    }
    $sql .= in_array('sorting', $cols, true) ? ' ORDER BY s.sorting, s.scode' : ' ORDER BY s.scode';
    $rows = geo_q($db, $sql, array());
    $out  = array();
    foreach ($rows as $r) {
        $out[] = array('id' => (string)$r['scode'], 'name' => (string)$r['name']);
    }
    return $out;
}

/** 发文前复核目标栏目可承载文章(外链/单页栏目拒收,给确切指引;校验自身异常不阻塞)。 */
function geo_assert_listable($db, $sort)
{
    if (isset($sort['outlink']) && trim((string)$sort['outlink']) !== '') {
        geo_out(400, array('ok' => false, 'msg' => '所选栏目是外链栏目,无法承载文章,请回 GEO 系统重新「测试连接」选择列表栏目'));
    }
    if (isset($sort['mcode']) && (string)$sort['mcode'] !== '') {
        try {
            $m = geo_q($db, 'SELECT type FROM ' . geo_t($db, 'model') . ' WHERE mcode = ?', array($sort['mcode']));
            if ($m && isset($m[0]['type']) && (int)$m[0]['type'] === 1) {
                geo_out(400, array('ok' => false, 'msg' => '所选栏目是单页栏目,无法承载文章,请回 GEO 系统重新「测试连接」选择列表栏目'));
            }
        } catch (Exception $e) {
            // model 表读不到时跳过该增强校验,不阻塞发布
        }
    }
}

/** 按 scode 取栏目行(含 acode/filename,入库与拼 URL 用)。 */
function geo_find_category($db, $scode)
{
    $rows = geo_q($db, 'SELECT * FROM ' . geo_t($db, 'content_sort') . ' WHERE scode = ?', array($scode));
    return $rows ? $rows[0] : null;
}

/**
 * 内容详情 URL。用官方「兼容模式」形态 index.php?p=/{栏目}/{id}.html:不依赖伪静态
 * 也不依赖服务器 PATH_INFO 解析,任何环境都可访问(开了伪静态该形式同样被正确路由)。
 */
function geo_article_url($sort, $id)
{
    $seg = isset($sort['filename']) && trim((string)$sort['filename']) !== '' ? trim((string)$sort['filename']) : (string)$sort['scode'];
    return geo_site_base() . geo_script_dir() . '/index.php?p=/' . rawurlencode($seg) . '/' . (int)$id . '.html';
}

/** 站点部署子目录('' 或 '/sub'):插件与 index.php 同级,取脚本所在目录即可。 */
function geo_script_dir()
{
    $dir = isset($_SERVER['SCRIPT_NAME']) ? str_replace('\\', '/', dirname($_SERVER['SCRIPT_NAME'])) : '';
    return ($dir === '/' || $dir === '.') ? '' : rtrim($dir, '/');
}

/** CMS 版本:PbootCMS 配置表里的版本记录;取不到不阻塞。 */
function geo_cms_version($db)
{
    try {
        $rows = geo_q($db, 'SELECT value FROM ' . geo_t($db, 'config') . " WHERE name = 'version'", array());
        if ($rows && isset($rows[0]['value'])) {
            return (string)$rows[0]['value'];
        }
    } catch (Exception $e) {
    }
    return '';
}

/** 图片落盘目录(PbootCMS 上传惯例 static/upload/image/日期/)。返回 array(绝对目录, 站内相对前缀)。 */
function geo_upload_dir()
{
    $rel = '/static/upload/image/' . date('Ymd');
    $abs = __DIR__ . $rel;
    if (!is_dir($abs) && !@mkdir($abs, 0755, true)) {
        throw new Exception('无法创建图片目录 ' . $rel . '(请检查目录写权限)');
    }
    return array($abs, $rel);
}

/* ───────────────────────────── 图片处理(两 CMS 通用逻辑)───────────────────────────── */

/** 按 images[] 把正文里的占位 URL 替换为本站图或绝对外链。 */
function geo_apply_images($html, $images)
{
    foreach ($images as $img) {
        if (!is_array($img) || !isset($img['placeholder_url']) || $img['placeholder_url'] === '') {
            continue;
        }
        $ph = $img['placeholder_url'];
        $mode = isset($img['mode']) ? $img['mode'] : '';
        if ($mode === 'base64' && !empty($img['data'])) {
            $local = geo_save_image_b64($img['data'], isset($img['mime']) ? $img['mime'] : '');
            if ($local !== '') {
                $html = str_replace($ph, $local, $html);
            }
        } elseif ($mode === 'url' && !empty($img['url'])) {
            $html = str_replace($ph, $img['url'], $html);
        }
    }
    return $html;
}

/** 封面:base64 落盘返回站内路径;url 直接用;none 返回空。 */
function geo_save_cover($cover)
{
    $mode = isset($cover['mode']) ? $cover['mode'] : 'none';
    if ($mode === 'base64' && !empty($cover['data'])) {
        return geo_save_image_b64($cover['data'], isset($cover['mime']) ? $cover['mime'] : '');
    }
    if ($mode === 'url' && !empty($cover['url'])) {
        return $cover['url'];
    }
    return '';
}

/**
 * base64 图片落盘:扩展名只认白名单、文件名服务端随机生成、写入前校验图片魔数——
 * 即使密钥泄露,本插件也传不上可执行文件。返回站内相对 URL,失败返回 ''(该图保留原引用)。
 */
function geo_save_image_b64($b64, $mime)
{
    $data = base64_decode($b64, true);
    if ($data === false || $data === '' || strlen($data) > GEO_MAX_IMAGE) {
        return '';
    }
    $ext = geo_image_ext($data, $mime);
    if ($ext === '') {
        return '';
    }
    list($absDir, $relDir) = geo_upload_dir();
    $name = 'geo_' . date('His') . '_' . substr(md5($data . uniqid('', true)), 0, 10) . '.' . $ext;
    if (@file_put_contents($absDir . '/' . $name, $data) === false) {
        return '';
    }
    return $relDir . '/' . $name;
}

/** 魔数 + MIME 白名单 → 扩展名;不认识一律拒。 */
function geo_image_ext($data, $mime)
{
    $head = substr($data, 0, 12);
    if (strncmp($head, "\xFF\xD8\xFF", 3) === 0) {
        return 'jpg';
    }
    if (strncmp($head, "\x89PNG", 4) === 0) {
        return 'png';
    }
    if (strncmp($head, 'GIF8', 4) === 0) {
        return 'gif';
    }
    if (strncmp($head, 'RIFF', 4) === 0 && substr($head, 8, 4) === 'WEBP') {
        return 'webp';
    }
    // 魔数不识别时不回退 MIME:宁可少一张图,不冒执行文件风险。
    return '';
}

/** 纯文本摘要(strip 标签后截断)。 */
function geo_excerpt($html, $n)
{
    $text = trim(preg_replace('/\s+/u', ' ', strip_tags($html)));
    if (function_exists('mb_substr')) {
        return mb_substr($text, 0, $n, 'UTF-8');
    }
    return substr($text, 0, $n * 3);
}

/** 当前站点根(scheme://host),拼回链用。 */
function geo_site_base()
{
    $https = (!empty($_SERVER['HTTPS']) && $_SERVER['HTTPS'] !== 'off')
        || (isset($_SERVER['HTTP_X_FORWARDED_PROTO']) && $_SERVER['HTTP_X_FORWARDED_PROTO'] === 'https');
    $host = isset($_SERVER['HTTP_HOST']) ? $_SERVER['HTTP_HOST'] : 'localhost';
    return ($https ? 'https://' : 'http://') . $host;
}

function geo_header($name)
{
    $key = 'HTTP_' . strtoupper(str_replace('-', '_', $name));
    return isset($_SERVER[$key]) ? trim($_SERVER[$key]) : '';
}

function geo_out($status, $arr)
{
    header('HTTP/1.1 ' . $status . ' ' . ($status === 200 ? 'OK' : 'Error'));
    header('Content-Type: application/json; charset=utf-8');
    echo json_encode($arr, 256); // 256 = JSON_UNESCAPED_UNICODE(PHP 5.4+)
    exit;
}

/* ───────────────────────────── 数据库(PbootCMS:mysql / sqlite 双方言)───────────────────────────── */

/**
 * 连接 PbootCMS 数据库:读 config/database.php,支持 mysqli / pdo_mysql / sqlite / pdo_sqlite。
 * 返回 array(driver, conn, prefix, dialect):driver ∈ pdo|mysqli,dialect ∈ mysql|sqlite。
 */
function geo_db()
{
    static $db = null;
    if ($db !== null) {
        return $db;
    }
    $cfgFile = __DIR__ . '/config/database.php';
    if (!is_file($cfgFile)) {
        throw new Exception('未找到 config/database.php:请确认本插件位于 PbootCMS 网站根目录(与 index.php 同级)');
    }
    $cfg = require $cfgFile;
    if (isset($cfg['database']) && is_array($cfg['database'])) {
        $cfg = $cfg['database'];
    }
    $type = strtolower(isset($cfg['type']) ? (string)$cfg['type'] : 'mysqli');

    if (strpos($type, 'sqlite') !== false) {
        $path = isset($cfg['dbname']) ? (string)$cfg['dbname'] : '';
        $cand = array($path, __DIR__ . '/' . ltrim($path, '/'), __DIR__ . $path);
        $real = '';
        foreach ($cand as $p) {
            if ($p !== '' && is_file($p)) {
                $real = $p;
                break;
            }
        }
        if ($real === '') {
            throw new Exception('SQLite 数据库文件不存在:' . $path);
        }
        if (!extension_loaded('pdo_sqlite')) {
            throw new Exception('服务器缺少 pdo_sqlite 扩展,无法连接 SQLite 数据库');
        }
        $pdo = new PDO('sqlite:' . $real);
        $pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
        $db = array('driver' => 'pdo', 'conn' => $pdo, 'prefix' => '', 'dialect' => 'sqlite');
    } else {
        $host = isset($cfg['host']) ? (string)$cfg['host'] : '127.0.0.1';
        $user = isset($cfg['user']) ? (string)$cfg['user'] : 'root';
        $pass = isset($cfg['passwd']) ? (string)$cfg['passwd'] : '';
        $port = isset($cfg['port']) ? (int)$cfg['port'] : 3306;
        $name = isset($cfg['dbname']) ? (string)$cfg['dbname'] : '';
        if (extension_loaded('pdo_mysql')) {
            $pdo = new PDO('mysql:host=' . $host . ';port=' . $port . ';dbname=' . $name . ';charset=utf8mb4', $user, $pass);
            $pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
            $db = array('driver' => 'pdo', 'conn' => $pdo, 'prefix' => '', 'dialect' => 'mysql');
        } elseif (extension_loaded('mysqli')) {
            $my = @mysqli_connect($host, $user, $pass, $name, $port);
            if (!$my) {
                throw new Exception('MySQL 连接失败:' . mysqli_connect_error());
            }
            mysqli_set_charset($my, 'utf8mb4');
            $db = array('driver' => 'mysqli', 'conn' => $my, 'prefix' => '', 'dialect' => 'mysql');
        } else {
            throw new Exception('服务器缺少 pdo_mysql / mysqli 扩展,无法连接数据库');
        }
    }
    $db['prefix'] = geo_detect_prefix($db);
    return $db;
}

/** 探测表前缀:默认 ay_;不存在则按 %content_sort 尾缀扫描。 */
function geo_detect_prefix($db)
{
    if (geo_table_exists($db, 'ay_content_sort')) {
        return 'ay_';
    }
    if ($db['dialect'] === 'sqlite') {
        $rows = geo_raw_q($db, "SELECT name FROM sqlite_master WHERE type='table' AND name LIKE '%content_sort'");
    } else {
        $rows = geo_raw_q($db, "SHOW TABLES LIKE '%content_sort'");
    }
    foreach ($rows as $r) {
        $t = (string)reset($r);
        if ($t !== '' && substr($t, -12) === 'content_sort') {
            return substr($t, 0, strlen($t) - 12);
        }
    }
    throw new Exception('未找到 PbootCMS 内容栏目表,请确认数据库配置正确');
}

function geo_table_exists($db, $table)
{
    if ($db['dialect'] === 'sqlite') {
        $rows = geo_raw_q($db, "SELECT name FROM sqlite_master WHERE type='table' AND name = " . geo_quote($db, $table));
    } else {
        $rows = geo_raw_q($db, "SHOW TABLES LIKE " . geo_quote($db, $table));
    }
    return !empty($rows);
}

/** 带前缀表名(仅用于拼 SQL;前缀来自探测,表基名全部是本文件内的字面量)。 */
function geo_t($db, $base)
{
    return $db['prefix'] . $base;
}

/** 列名集合(动态列白名单)。 */
function geo_columns($db, $table)
{
    static $cache = array();
    if (isset($cache[$table])) {
        return $cache[$table];
    }
    $cols = array();
    if ($db['dialect'] === 'sqlite') {
        foreach (geo_raw_q($db, 'PRAGMA table_info(' . $table . ')') as $r) {
            $cols[] = (string)$r['name'];
        }
    } else {
        foreach (geo_raw_q($db, 'SHOW COLUMNS FROM `' . $table . '`') as $r) {
            $cols[] = (string)$r['Field'];
        }
    }
    if (!$cols) {
        throw new Exception('表不存在或不可读:' . $table);
    }
    $cache[$table] = $cols;
    return $cols;
}

/** MySQL 列的 varchar 字符上限;text 类/取不到返回 0(= 不设限)。仅 mysql 方言调用。 */
function geo_mysql_varchar_limit($db, $table, $col)
{
    foreach (geo_raw_q($db, 'SHOW COLUMNS FROM `' . $table . '`') as $r) {
        if (isset($r['Field']) && $r['Field'] === $col) {
            if (isset($r['Type']) && preg_match('/^varchar\((\d+)\)/i', (string)$r['Type'], $m)) {
                return (int)$m[1];
            }
            return 0;
        }
    }
    return 0;
}

/** 参数化查询(SELECT)。 */
function geo_q($db, $sql, $params)
{
    if ($db['driver'] === 'pdo') {
        $st = $db['conn']->prepare($sql);
        $st->execute($params);
        return $st->fetchAll(PDO::FETCH_ASSOC);
    }
    return geo_mysqli_exec($db, $sql, $params, true);
}

/** 参数化执行(INSERT/UPDATE/DDL)。 */
function geo_exec($db, $sql, $params)
{
    if ($db['driver'] === 'pdo') {
        $st = $db['conn']->prepare($sql);
        $st->execute($params);
        return $st->rowCount();
    }
    geo_mysqli_exec($db, $sql, $params, false);
    return mysqli_affected_rows($db['conn']);
}

/** 无参直查(SHOW/PRAGMA 等元查询;SQL 全部为本文件内字面量)。 */
function geo_raw_q($db, $sql)
{
    if ($db['driver'] === 'pdo') {
        $st = $db['conn']->query($sql);
        return $st ? $st->fetchAll(PDO::FETCH_ASSOC) : array();
    }
    $res = mysqli_query($db['conn'], $sql);
    if ($res === false) {
        return array();
    }
    $rows = array();
    while ($r = mysqli_fetch_assoc($res)) {
        $rows[] = $r;
    }
    return $rows;
}

/** INSERT 一行(列名来自 SHOW COLUMNS 白名单交集,值全参数化),返回自增 id。 */
function geo_insert($db, $table, $assoc)
{
    $cols = array_keys($assoc);
    $ph   = implode(', ', array_fill(0, count($cols), '?'));
    $sql  = 'INSERT INTO ' . ($db['dialect'] === 'sqlite' ? $table : '`' . $table . '`')
          . ' (' . implode(', ', $cols) . ') VALUES (' . $ph . ')';
    if ($db['driver'] === 'pdo') {
        $st = $db['conn']->prepare($sql);
        $st->execute(array_values($assoc));
        return (int)$db['conn']->lastInsertId();
    }
    geo_mysqli_exec($db, $sql, array_values($assoc), false);
    return (int)mysqli_insert_id($db['conn']);
}

/** mysqli prepare/bind 执行。 */
function geo_mysqli_exec($db, $sql, $params, $wantRows)
{
    $st = mysqli_prepare($db['conn'], $sql);
    if (!$st) {
        throw new Exception('SQL 预编译失败:' . mysqli_error($db['conn']));
    }
    if ($params) {
        $types = str_repeat('s', count($params));
        $refs  = array($types);
        foreach ($params as $i => $v) {
            $params[$i] = (string)$v;
            $refs[]     = &$params[$i];
        }
        call_user_func_array(array($st, 'bind_param'), $refs);
    }
    if (!mysqli_stmt_execute($st)) {
        $err = mysqli_stmt_error($st);
        mysqli_stmt_close($st);
        throw new Exception('SQL 执行失败:' . $err);
    }
    $rows = array();
    if ($wantRows) {
        $res = mysqli_stmt_get_result($st);
        if ($res) {
            while ($r = mysqli_fetch_assoc($res)) {
                $rows[] = $r;
            }
        }
    }
    mysqli_stmt_close($st);
    return $rows;
}

function geo_quote($db, $s)
{
    if ($db['driver'] === 'pdo') {
        return $db['conn']->quote($s);
    }
    return "'" . mysqli_real_escape_string($db['conn'], $s) . "'";
}

/** 幂等表:首次使用时创建(只记录本插件自己发过的文章,不触碰 CMS 任何表)。 */
function geo_ensure_pushlog($db)
{
    $t = geo_t($db, 'geo_pushlog');
    if (geo_table_exists($db, $t)) {
        return;
    }
    if ($db['dialect'] === 'sqlite') {
        geo_exec($db, 'CREATE TABLE IF NOT EXISTS ' . $t . ' ('
            . 'id INTEGER PRIMARY KEY AUTOINCREMENT, '
            . 'source_id VARCHAR(64) NOT NULL UNIQUE, '
            . 'content_id INTEGER NOT NULL, '
            . "url VARCHAR(500) NOT NULL DEFAULT '', "
            . 'created_at VARCHAR(19) NOT NULL)', array());
    } else {
        geo_exec($db, 'CREATE TABLE IF NOT EXISTS `' . $t . '` ('
            . 'id BIGINT NOT NULL AUTO_INCREMENT, '
            . 'source_id VARCHAR(64) NOT NULL, '
            . 'content_id BIGINT NOT NULL, '
            . "url VARCHAR(500) NOT NULL DEFAULT '', "
            . 'created_at VARCHAR(19) NOT NULL, '
            . 'PRIMARY KEY (id), UNIQUE KEY uk_source (source_id)'
            . ') ENGINE=InnoDB DEFAULT CHARSET=utf8mb4', array());
    }
}
