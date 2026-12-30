<?php
/**
 * GEO 系统 · EyouCMS(易优CMS)免登录发布接入插件
 *
 * 用途:接收 GEO 系统推送的文章并写入本站(EyouCMS/ThinkPHP5),无需后台账号、不改动网站任何代码。
 * 部署:把本文件上传到网站根目录(与 index.php、application 目录同级),保持文件名 geo-connector.php;
 *       回到 GEO 系统「自定义站点」点「测试连接」验证。
 * 安全:通信密钥已在下载时自动内置;所有请求须携带 HMAC-SHA256 签名且时间戳在 5 分钟窗口内,
 *       签名不符一律拒绝。本文件只会「新增文章 / 保存图片」,不会读取或修改站点其它数据。
 *
 * 若从 GEO 系统重新生成了密钥,请重新下载本文件覆盖上传。
 */

define('GEO_SECRET', '{{GEO_SECRET}}');
define('GEO_PLUGIN_VERSION', '1.0.0');
define('GEO_CMS_KIND', 'eyoucms');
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
} catch (Exception $e) {   // PHP 5.x 兜底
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

/** 测试连接:验证数据库可连,带回 CMS 版本、文章栏目列表、PHP 上传限制。 */
function geo_ping()
{
    $db = geo_db();
    $cats = geo_list_categories($db);
    geo_out(200, array(
        'ok'         => true,
        'cms'        => GEO_CMS_KIND,
        'version'    => geo_cms_version(),
        'plugin'     => GEO_PLUGIN_VERSION,
        'categories' => $cats,
        'limits'     => array(
            'post_max_size'       => (string)ini_get('post_max_size'),
            'upload_max_filesize' => (string)ini_get('upload_max_filesize'),
        ),
    ));
}

/** 发布一篇文章:幂等(source_id)→ 图片落盘替换 → 主表+内容表入库 → 回 {id, url}。 */
function geo_publish($art)
{
    $title  = isset($art['title']) ? trim($art['title']) : '';
    $html   = isset($art['content_html']) ? $art['content_html'] : '';
    $typeid = isset($art['category']) ? trim((string)$art['category']) : '';
    if ($title === '' || trim($html) === '') {
        geo_out(400, array('ok' => false, 'msg' => '标题或正文为空'));
    }
    if ($typeid === '' || !preg_match('/^\d+$/', $typeid)) {
        geo_out(400, array('ok' => false, 'msg' => '未指定栏目:请回 GEO 系统「自定义站点」测试连接后选择默认栏目'));
    }

    $db = geo_db();

    // 幂等:同一 source_id(GEO 侧文章标识,重试恒同值)只入库一次。
    // 先在 geo_pushlog(InnoDB+唯一键)上【原子认领占位行】再建正文:旧实现"SELECT 查重→建正文→
    // 写 pushlog"不原子,并发/重发的同 source_id 请求会各建一篇正文(重复建文)。与 PBoot 插件同款。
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

    $cat = geo_find_category($db, (int)$typeid);
    if (!$cat) {
        geo_out(400, array('ok' => false, 'msg' => '栏目不存在(typeid ' . $typeid . '),请回 GEO 系统重新「测试连接」选择栏目'));
    }

    // 图片:base64 落盘到本站上传目录并替换正文引用;url 模式替换为绝对外链。
    $html   = geo_apply_images($html, isset($art['images']) && is_array($art['images']) ? $art['images'] : array());
    $litpic = geo_save_cover(isset($art['cover']) && is_array($art['cover']) ? $art['cover'] : array());

    // EyouCMS 建表 charset=utf8(3 字节),emoji 等 4 字节字符直接入库会整条失败——预过滤。
    $title = geo_strip_4byte($title);
    $html  = geo_strip_4byte($html);

    $now     = time(); // ey_* 时间字段是 int UNIX 秒,且 auto_timestamp=false,须应用层写入
    $summary = isset($art['summary']) ? trim($art['summary']) : '';
    if ($summary === '') {
        $summary = geo_excerpt($html, 150);
    }
    $keywords = '';
    if (isset($art['keywords']) && is_array($art['keywords'])) {
        $keywords = implode(',', array_slice(array_map('trim', $art['keywords']), 0, 10));
    }
    // arcrank:0=开放浏览,-1=待审核稿件(草稿语义,前台不可见)。
    $arcrank = (isset($art['publish_status']) && $art['publish_status'] === 'draft') ? -1 : 0;

    // 动态列白名单:只写 ey_archives 真实存在的列,兼容各小版本差异。
    // 字段依据官方 install/eyoucms.sql:来源列叫 origin(非 source);无 sys_add_time。
    $row = array(
        'typeid'          => (int)$typeid,
        'channel'         => 1, // 文章模型
        'title'           => geo_cut($title, 190),
        'litpic'          => geo_cut(geo_strip_4byte($litpic), 240),
        'is_litpic'       => $litpic !== '' ? 1 : 0,
        'seo_keywords'    => geo_cut(geo_strip_4byte($keywords), 190),
        'seo_description' => geo_cut(geo_strip_4byte($summary), 250),
        'admin_id'        => 1,
        'users_id'        => 0,
        'author'          => '',
        'origin'          => '',
        'click'           => 0,
        'arcrank'         => $arcrank,
        'status'          => 1,
        'is_del'          => 0,
        'lang'            => isset($cat['lang']) && $cat['lang'] !== '' ? $cat['lang'] : 'cn',
        'add_time'        => $now,
        'update_time'     => $now,
    );
    $archTable = geo_t($db, 'archives');
    $cols      = geo_columns($db, $archTable);
    $data      = array();
    foreach ($row as $k => $v) {
        if (in_array($k, $cols, true)) {
            $data[$k] = $v;
        }
    }
    foreach (array('typeid', 'channel', 'title') as $must) {
        if (!isset($data[$must])) {
            geo_out(500, array('ok' => false, 'msg' => '文档主表缺少必需字段 ' . $must . ',请联系服务方适配'));
        }
    }
    $aid = geo_insert($db, $archTable, $data);

    // 内容附加表 ey_article_content:主键是自增 id,aid 为关联列;content_ey_m(手机端正文)存在则同写。
    // MyISAM 无事务:内容表失败要手工回滚主表,绝不留下"有标题无正文"的半截文章。
    $ctTable = geo_t($db, 'article_content');
    try {
        $ctCols = geo_columns($db, $ctTable);
        $ct     = array('aid' => $aid, 'content' => $html);
        if (in_array('content_ey_m', $ctCols, true)) {
            $ct['content_ey_m'] = $html;
        }
        if (in_array('add_time', $ctCols, true)) {
            $ct['add_time'] = $now;
        }
        if (in_array('update_time', $ctCols, true)) {
            $ct['update_time'] = $now;
        }
        geo_insert($db, $ctTable, $ct);
    } catch (Exception $e) {
        geo_exec($db, 'DELETE FROM `' . $archTable . '` WHERE aid = ?', array($aid));
        geo_out(500, array('ok' => false, 'msg' => '写入正文失败:' . $e->getMessage()));
    }

    // 栏目文档计数(官方靠聚合重算刷新,这里顺手 +1 让计数不滞后;失败不阻塞)。
    $atTable = geo_t($db, 'arctype');
    if (in_array('total_arc', geo_columns($db, $atTable), true)) {
        try {
            geo_exec($db, 'UPDATE `' . $atTable . '` SET total_arc = total_arc + 1 WHERE id = ?', array((int)$typeid));
        } catch (Exception $e) {
        }
    }

    $url = geo_article_url($db, $aid);

    if ($sourceID !== '') {
        // 回填认领占位行(认领在前,这里恒为 UPDATE;绝不再 INSERT 撞唯一键)。
        geo_exec($db, 'UPDATE `' . geo_t($db, 'geo_pushlog') . '` SET content_id = ?, url = ? WHERE source_id = ?',
            array($aid, $url, $sourceID));
    }

    geo_out(200, array('ok' => true, 'id' => (string)$aid, 'url' => $url));
}

/**
 * 原子认领 source_id:凭 geo_pushlog 唯一键 INSERT 占位行(content_id=0)。
 * 返回 'claimed'(本请求抢到)/ array(content_id,url)(已有成品,幂等返回)/ 'in_flight'
 * (他人处理中,<10 分钟)。占位超 10 分钟未回填视为遗孤,由本请求接管。与 PBoot 插件同款实现。
 */
function geo_claim_source($db, $sourceID)
{
    $now = date('Y-m-d H:i:s');
    try {
        geo_exec($db, 'INSERT INTO `' . geo_t($db, 'geo_pushlog') . "` (source_id, content_id, url, created_at) VALUES (?, 0, '', ?)",
            array($sourceID, $now));
        return 'claimed';
    } catch (Exception $e) {
        $dup = geo_q($db, 'SELECT content_id, url, created_at FROM `' . geo_t($db, 'geo_pushlog') . '` WHERE source_id = ?', array($sourceID));
        if (!$dup) {
            throw $e; // 非唯一键冲突:原样抛给顶层按 500 输出
        }
        if ((int)$dup[0]['content_id'] > 0) {
            return $dup[0];
        }
        $ts = strtotime($dup[0]['created_at']);
        if ($ts !== false && (time() - $ts) < 600) {
            return 'in_flight';
        }
        geo_exec($db, 'UPDATE `' . geo_t($db, 'geo_pushlog') . '` SET created_at = ? WHERE source_id = ? AND content_id = 0',
            array($now, $sourceID));
        return 'claimed';
    }
}

/* ───────────────────────────── EyouCMS 适配 ───────────────────────────── */

/** 文章栏目列表(channeltype=1;排除外链栏目/屏蔽/已删)。 */
function geo_list_categories($db)
{
    $table = geo_t($db, 'arctype');
    $cols  = geo_columns($db, $table);
    $sql   = 'SELECT id, typename FROM `' . $table . '`';
    $where = array();
    if (in_array('channeltype', $cols, true)) {
        $where[] = 'channeltype = 1'; // 文章模型
    }
    if (in_array('status', $cols, true)) {
        $where[] = 'status = 1';
    }
    if (in_array('is_del', $cols, true)) {
        $where[] = 'is_del = 0';
    }
    if (in_array('is_part', $cols, true)) {
        $where[] = 'is_part = 0'; // 排除外链栏目
    }
    if ($where) {
        $sql .= ' WHERE ' . implode(' AND ', $where);
    }
    $sql .= in_array('sort_order', $cols, true) ? ' ORDER BY sort_order ASC, id ASC' : ' ORDER BY id ASC';
    $rows = geo_q($db, $sql, array());
    $out  = array();
    foreach ($rows as $r) {
        $out[] = array('id' => (string)$r['id'], 'name' => (string)$r['typename']);
    }
    return $out;
}

/** 按 typeid 取栏目行(lang 等入库用)。 */
function geo_find_category($db, $typeid)
{
    $rows = geo_q($db, 'SELECT * FROM `' . geo_t($db, 'arctype') . '` WHERE id = ?', array($typeid));
    return $rows ? $rows[0] : null;
}

/**
 * 文章详情 URL。默认动态模式(seo_pseudo=1)下 /index.php?m=home&c=View&a=index&aid=N 可用;
 * 站点开了纯静态(seo_pseudo=3)或伪动态格式时该形态会被 CMS 主动 404,此时返回空串
 * (文章已成功入库,宁缺毋假链接)。
 */
function geo_article_url($db, $aid)
{
    try {
        $cfgTable = geo_t($db, 'config');
        $pseudo   = geo_config_value($db, $cfgTable, 'seo_pseudo');
        if ($pseudo === '3') {
            return '';
        }
        if ($pseudo === '1' && geo_config_value($db, $cfgTable, 'seo_dynamic_format') === '2') {
            return '';
        }
    } catch (Exception $e) {
    }
    return geo_site_base() . geo_script_dir() . '/index.php?m=home&c=View&a=index&aid=' . (int)$aid;
}

function geo_config_value($db, $table, $name)
{
    $rows = geo_q($db, 'SELECT value FROM `' . $table . '` WHERE name = ? LIMIT 1', array($name));
    return $rows && isset($rows[0]['value']) ? (string)$rows[0]['value'] : '';
}

/** CMS 版本:data/conf/version.txt(官方版本文件);取不到不阻塞。 */
function geo_cms_version()
{
    foreach (array('/data/conf/version.txt', '/data/conf/version.php') as $rel) {
        $f = __DIR__ . $rel;
        if (is_file($f)) {
            $v = trim((string)@file_get_contents($f));
            $v = trim(str_replace(array('<?php', '?>', 'return', ';', "'", '"'), '', $v));
            if ($v !== '' && strlen($v) < 32) {
                return $v;
            }
        }
    }
    return '';
}

/** 图片落盘目录(EyouCMS 上传惯例 public/upload/allimg/日期/)。返回 array(绝对目录, 站内相对前缀)。 */
function geo_upload_dir()
{
    $rel = '/public/upload/allimg/' . date('Ymd');
    $abs = __DIR__ . $rel;
    if (!is_dir($abs) && !@mkdir($abs, 0755, true)) {
        throw new Exception('无法创建图片目录 ' . $rel . '(请检查目录写权限)');
    }
    return array($abs, geo_script_dir() . $rel);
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
    return geo_cut($text, $n);
}

/** 多字节安全截断。 */
function geo_cut($s, $n)
{
    if (function_exists('mb_substr')) {
        return mb_substr($s, 0, $n, 'UTF-8');
    }
    return substr($s, 0, $n * 3);
}

/** 剔除 4 字节 UTF-8 字符(emoji 等):EyouCMS 表是 utf8(3 字节),不滤会整条写入失败。 */
function geo_strip_4byte($s)
{
    $out = preg_replace('/[\x{10000}-\x{10FFFF}]/u', '', $s);
    return $out === null ? $s : $out;
}

/** 当前站点根(scheme://host),拼回链用。 */
function geo_site_base()
{
    $https = (!empty($_SERVER['HTTPS']) && $_SERVER['HTTPS'] !== 'off')
        || (isset($_SERVER['HTTP_X_FORWARDED_PROTO']) && $_SERVER['HTTP_X_FORWARDED_PROTO'] === 'https');
    $host = isset($_SERVER['HTTP_HOST']) ? $_SERVER['HTTP_HOST'] : 'localhost';
    return ($https ? 'https://' : 'http://') . $host;
}

/** 站点部署子目录('' 或 '/sub'):插件与 index.php 同级,取脚本所在目录即可。 */
function geo_script_dir()
{
    $dir = isset($_SERVER['SCRIPT_NAME']) ? str_replace('\\', '/', dirname($_SERVER['SCRIPT_NAME'])) : '';
    return ($dir === '/' || $dir === '.') ? '' : rtrim($dir, '/');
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

/* ───────────────────────────── 数据库(EyouCMS:仅 MySQL)───────────────────────────── */

/**
 * 连接 EyouCMS 数据库:读 application/database.php(标准 TP5 配置;prefix 必须取真实配置值,
 * 不能硬编码 ey_)。优先 pdo_mysql,回退 mysqli。
 * 返回 array(driver, conn, prefix)。
 */
function geo_db()
{
    static $db = null;
    if ($db !== null) {
        return $db;
    }
    $cfgFile = __DIR__ . '/application/database.php';
    if (!is_file($cfgFile)) {
        throw new Exception('未找到 application/database.php:请确认本插件位于 EyouCMS 网站根目录(与 index.php 同级)');
    }
    $cfg = require $cfgFile;
    if (!is_array($cfg)) {
        throw new Exception('数据库配置文件格式异常');
    }
    $host   = isset($cfg['hostname']) ? (string)$cfg['hostname'] : '127.0.0.1';
    $name   = isset($cfg['database']) ? (string)$cfg['database'] : '';
    $user   = isset($cfg['username']) ? (string)$cfg['username'] : 'root';
    $pass   = isset($cfg['password']) ? (string)$cfg['password'] : '';
    $port   = isset($cfg['hostport']) && (string)$cfg['hostport'] !== '' ? (int)$cfg['hostport'] : 3306;
    $prefix = isset($cfg['prefix']) ? (string)$cfg['prefix'] : 'ey_';
    // 连接字符集与建表一致(utf8,3 字节);4 字节字符已在入库前过滤。
    if (extension_loaded('pdo_mysql')) {
        $pdo = new PDO('mysql:host=' . $host . ';port=' . $port . ';dbname=' . $name . ';charset=utf8', $user, $pass);
        $pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
        $db = array('driver' => 'pdo', 'conn' => $pdo, 'prefix' => $prefix);
    } elseif (extension_loaded('mysqli')) {
        $my = @mysqli_connect($host, $user, $pass, $name, $port);
        if (!$my) {
            throw new Exception('MySQL 连接失败:' . mysqli_connect_error());
        }
        mysqli_set_charset($my, 'utf8');
        $db = array('driver' => 'mysqli', 'conn' => $my, 'prefix' => $prefix);
    } else {
        throw new Exception('服务器缺少 pdo_mysql / mysqli 扩展,无法连接数据库');
    }
    if (!geo_table_exists($db, geo_t($db, 'arctype'))) {
        throw new Exception('未找到栏目表 ' . geo_t($db, 'arctype') . ',请确认数据库配置正确');
    }
    return $db;
}

/** 带前缀表名(前缀来自站点自己的配置文件;表基名全部是本文件内的字面量)。 */
function geo_t($db, $base)
{
    return $db['prefix'] . $base;
}

function geo_table_exists($db, $table)
{
    $rows = geo_raw_q($db, 'SHOW TABLES LIKE ' . geo_quote($db, $table));
    return !empty($rows);
}

/** 列名集合(动态列白名单)。 */
function geo_columns($db, $table)
{
    static $cache = array();
    if (isset($cache[$table])) {
        return $cache[$table];
    }
    $cols = array();
    foreach (geo_raw_q($db, 'SHOW COLUMNS FROM `' . $table . '`') as $r) {
        $cols[] = (string)$r['Field'];
    }
    if (!$cols) {
        throw new Exception('表不存在或不可读:' . $table);
    }
    $cache[$table] = $cols;
    return $cols;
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

/** 无参直查(SHOW 等元查询;SQL 全部为本文件内字面量)。 */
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
    $sql  = 'INSERT INTO `' . $table . '` (`' . implode('`, `', $cols) . '`) VALUES (' . $ph . ')';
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
    geo_exec($db, 'CREATE TABLE IF NOT EXISTS `' . $t . '` ('
        . 'id BIGINT NOT NULL AUTO_INCREMENT, '
        . 'source_id VARCHAR(64) NOT NULL, '
        . 'content_id BIGINT NOT NULL, '
        . "url VARCHAR(500) NOT NULL DEFAULT '', "
        . 'created_at VARCHAR(19) NOT NULL, '
        . 'PRIMARY KEY (id), UNIQUE KEY uk_source (source_id)'
        . ') ENGINE=MyISAM DEFAULT CHARSET=utf8', array());
}
