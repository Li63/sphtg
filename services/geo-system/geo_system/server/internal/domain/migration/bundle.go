package migration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// 行值的具体类型在 map[string]any 里以 interface 形式存在,gob 必须先 Register 才能编解码。
// 这些是 go-sql-driver 在 rows.Scan(*any) 时可能产出的全部具体类型:
//   - int64    整型列
//   - float64  浮点/部分 DECIMAL
//   - []byte   文本/JSON/VARCHAR/DECIMAL(driver 默认按 []byte 返回字符串类型)+ 解密后的密文明文
//   - string   少数场景
//   - bool     tinyint(1) 某些驱动配置
//   - time.Time  DATETIME(DSN parseTime=true 时)
//
// NULL → nil interface,gob 原生支持 map 内 nil 值,无需注册。
func init() {
	gob.Register(int64(0))
	gob.Register(float64(0))
	gob.Register([]byte(nil))
	gob.Register("")
	gob.Register(false)
	gob.Register(time.Time{})
}

// encodeRows 把一批行(map[col]value)gob 编码成字节流。
func encodeRows(rows []map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(rows); err != nil {
		return nil, fmt.Errorf("gob encode rows: %w", err)
	}
	return buf.Bytes(), nil
}

// decodeRows 反向解码。
func decodeRows(b []byte) ([]map[string]any, error) {
	var rows []map[string]any
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&rows); err != nil {
		return nil, fmt.Errorf("gob decode rows: %w", err)
	}
	return rows, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ── 写包 ────────────────────────────────────────────────────────────────────
//
// 迁移包 = gzip(tar)。条目:
//   manifest.json            包元数据(最先写,便于流式读时先拿到)
//   tables/<table>.gob       每表行的 gob 流(密文列已是中心解密后的明文)
//   storage/<kind>/<relpath> 随包 storage 文件原始字节
//
// v1 在内存中整体组装后落字节流(大企业可能占内存;后续可改真流式)。

// BundleWriter 顺序写 tar.gz 迁移包。
type BundleWriter struct {
	gz *gzip.Writer
	tw *tar.Writer
}

func NewBundleWriter(w io.Writer) *BundleWriter {
	gz := gzip.NewWriter(w)
	return &BundleWriter{gz: gz, tw: tar.NewWriter(gz)}
}

func (b *BundleWriter) writeEntry(name string, data []byte) error {
	hdr := &tar.Header{
		Name: name,
		Mode: 0o644,
		Size: int64(len(data)),
		// 固定 ModTime:脚本/复现环境禁用了时钟,这里用零值保证包内容确定可校验。
		ModTime: time.Unix(0, 0),
	}
	if err := b.tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := b.tw.Write(data)
	return err
}

// WriteManifest 写 manifest.json(应最先调用)。
func (b *BundleWriter) WriteManifest(m *Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	return b.writeEntry(entryManifest, data)
}

// WriteTable 写一张表的 gob 字节。
func (b *BundleWriter) WriteTable(table string, gobBytes []byte) error {
	return b.writeEntry(dirTables+table+".gob", gobBytes)
}

// WriteStorageFile 写一个 storage 文件(kind=uploads/metric_shot,relPath 用 / 分隔)。
func (b *BundleWriter) WriteStorageFile(kind, relPath string, data []byte) error {
	return b.writeEntry(dirStorage+kind+"/"+toSlash(relPath), data)
}

// Close 收尾 tar + gzip。
func (b *BundleWriter) Close() error {
	if err := b.tw.Close(); err != nil {
		_ = b.gz.Close()
		return err
	}
	return b.gz.Close()
}

// ── 读包 ────────────────────────────────────────────────────────────────────

// Bundle 读出的完整迁移包(v1 全量读进内存)。
type Bundle struct {
	Manifest *Manifest
	Tables   map[string][]byte // table → gob 字节
	Files    map[string][]byte // "<kind>/<relpath>" → 原始字节
}

// ReadBundle 读 tar.gz 全量进内存,并按 manifest 校验各表 gob 的 sha256。
func ReadBundle(r io.Reader) (*Bundle, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("gzip reader: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	out := &Bundle{Tables: map[string][]byte{}, Files: map[string][]byte{}}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tar next: %w", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("read entry %s: %w", hdr.Name, err)
		}
		switch {
		case hdr.Name == entryManifest:
			var m Manifest
			if err := json.Unmarshal(data, &m); err != nil {
				return nil, fmt.Errorf("unmarshal manifest: %w", err)
			}
			out.Manifest = &m
		case strings.HasPrefix(hdr.Name, dirTables):
			name := strings.TrimSuffix(strings.TrimPrefix(hdr.Name, dirTables), ".gob")
			out.Tables[name] = data
		case strings.HasPrefix(hdr.Name, dirStorage):
			out.Files[strings.TrimPrefix(hdr.Name, dirStorage)] = data
		}
	}
	if out.Manifest == nil {
		return nil, fmt.Errorf("bundle missing manifest.json")
	}
	if out.Manifest.Version != BundleVersion {
		return nil, fmt.Errorf("bundle version %d 不兼容(本节点支持 %d)", out.Manifest.Version, BundleVersion)
	}
	// 校验每表 gob 哈希,防传输损坏。
	for _, tm := range out.Manifest.Tables {
		raw, ok := out.Tables[tm.Name]
		if !ok {
			return nil, fmt.Errorf("bundle 缺表数据: %s", tm.Name)
		}
		if got := sha256Hex(raw); got != tm.SHA256 {
			return nil, fmt.Errorf("表 %s 校验失败(包损坏)", tm.Name)
		}
	}
	return out, nil
}

// toSlash 统一成 / 分隔(tar 内路径规范)。
func toSlash(p string) string { return strings.ReplaceAll(p, "\\", "/") }
