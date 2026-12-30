// downloader.go HTTP 下载 + 解压 + 提取目标文件。
//
// 资产下载通用流程:
//  1. 按 Asset.Sources 顺序探测可达性(HEAD 请求,2s 超时)
//  2. 选第一个可达的 source 走 GET 下载
//  3. 写到 <storage>/<asset>/<filename>.partial (避免半下文件被误用)
//  4. 写完原子 rename 到正式文件
//  5. IsArchive=true 时解压到同目录(model)或抽取 so/dll 到 runtime 目录
//
// 不持久化下载进度(没必要——单文件 100MB,不算大)。中途失败下次直接重下。
//
// 进度回调:每写入 256KB 通知一次 progress.OnBytes,UI 用来更新进度条。
package embedder

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	// path: 用于解析 tar/zip 内部条目路径(POSIX 风格 forward slash,跨平台一致)
	// filepath: 用于本地文件系统路径(平台相关分隔符)
	// 两者必须区分:filepath.Base("lib/onnxruntime.dll") 在 Windows 上等于
	// "lib/onnxruntime.dll" 而不是 "onnxruntime.dll" — 会导致 Windows 抽不到文件。
	"path"
	"path/filepath"
	"strings"
	"time"
)

// downloadProgress 单次下载进度通知。
type downloadProgress struct {
	// OnBytes 累计已下载字节数;total 为 0 表示 content-length 未知
	OnBytes func(received, total int64)
}

// fetchToFile 流式下载 url → path,定期回调 progress。
//
// HTTP 200 才认为成功;Content-Length 缺失时 total 传 -1。
// 60s 单次 IO 无活动会被 http client 超时(由调用方 ctx 控制)。
// headers 为该源附带的请求头(可空),如节点从中心拉模型需带 X-Node-License。
func fetchToFile(ctx context.Context, url, path string, headers map[string]string, prog downloadProgress) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "geo-server/embedder-installer")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	// 不强求 keep-alive,单文件下载用完即关。
	cli := &http.Client{
		Timeout: 0, // 由 ctx 控制总时长
		Transport: &http.Transport{
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       60 * time.Second,
		},
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	total := resp.ContentLength

	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()

	buf := make([]byte, 64*1024)
	var received int64
	var lastNotify int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			received += int64(n)
			// 每 256KB 通知一次,避免过于频繁
			if prog.OnBytes != nil && received-lastNotify >= 256*1024 {
				prog.OnBytes(received, total)
				lastNotify = received
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if prog.OnBytes != nil {
		prog.OnBytes(received, total)
	}
	return nil
}

// extractAsset 根据 asset 类型解压并产出"主路径"。
//
//   - model:  整个 tar.gz 解压到 destDir,产出 destDir/<ModelName>/
//   - runtime: 从 archive 内只提取共享库文件到 destDir/<lib>(其余忽略)
func extractAsset(a Asset, archivePath, destDir string) (string, error) {
	if !a.IsArchive {
		// 当前没用到这条路径(model 和 runtime 都是归档),保留以备未来 .onnx 单文件场景
		return archivePath, nil
	}
	switch a.ID {
	case "model":
		if err := extractTarGz(archivePath, destDir); err != nil {
			return "", err
		}
		modelDir := filepath.Join(destDir, ModelName)
		if _, err := os.Stat(modelDir); err != nil {
			return "", fmt.Errorf("model dir missing after extract: %s", modelDir)
		}
		return modelDir, nil
	case "runtime":
		// 候选优先匹配带版本号的"真文件"(libonnxruntime.so.1.20.0),
		// 因为归档里无后缀名 "libonnxruntime.so" 通常是软链(tar 里是 link 类型,
		// 我们的 extractTarGzFile 只匹配 tar.TypeReg 普通文件,拿不到软链)。
		// 取真文件后写到 destDir/<outName>,fastembed 调 SetSharedLibraryPath
		// 接受任意文件名,改名/原名都行。
		candidates := runtimeBinaryCandidates()
		outName := runtimeBinaryOutputName()
		outPath := filepath.Join(destDir, outName)
		isZip := strings.HasSuffix(strings.ToLower(archivePath), ".zip")
		var lastErr error
		for _, name := range candidates {
			var err error
			if isZip {
				err = extractZipFile(archivePath, name, outPath)
			} else {
				err = extractTarGzFile(archivePath, name, outPath)
			}
			if err == nil {
				return outPath, nil
			}
			lastErr = err
		}
		if lastErr != nil {
			return "", fmt.Errorf("none of %v found: %w", candidates, lastErr)
		}
		return "", fmt.Errorf("none of %v found in archive", candidates)
	}
	return "", fmt.Errorf("unknown asset %q", a.ID)
}

// writeDirTarGz 把 srcDir 整个目录打成 tar.gz 写入 w,归档内顶层目录名用 topName
// (使解压后得到 <dest>/<topName>/...,与 model 资产的解压预期一致:extractAsset 期望出现
// destDir/<ModelName>/)。仅写普通文件(中间目录由解压侧 MkdirAll 兜底),跳过软链等。
//
// 用于中心在 node 模式下把已就绪的模型目录流式下发给节点。
func writeDirTarGz(srcDir, topName string, w io.Writer) error {
	gw := gzip.NewWriter(w)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()
	return filepath.Walk(srcDir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil // 跳过目录/软链/设备等,只打普通文件
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		// tar 内部路径统一 POSIX forward slash;顶层目录用 topName。
		hdr.Name = topName + "/" + filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}

// extractTarGz 把整个 .tar.gz / .tgz 解压到 destDir。
//
// 防御性处理:
//   - 拒绝绝对路径或 ../ 越界(zip-slip)
//   - 跳过符号链接(安全;onnxruntime 归档里有 libonnxruntime.so → libonnxruntime.so.<ver> 的软链,
//     但 model 归档全是普通文件,此函数仅给 model 用,不会丢东西)
//   - 创建中间目录
func extractTarGz(src, destDir string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// 安全:拒 .. 和绝对路径
		clean := filepath.Clean(h.Name)
		if strings.Contains(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		target := filepath.Join(destDir, clean)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		default:
			// 跳过软链/硬链/字符设备等
		}
	}
}

// extractTarGzFile 从 .tar.gz 里只抽取 basename=name 的第一个匹配文件 → outPath。
//
// 用于从 onnxruntime release 里只挑共享库文件,不展开整个 include/ + 文档。
func extractTarGzFile(src, name, outPath string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return fmt.Errorf("not found in archive: %s", name)
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		// tar 内部路径一律是 POSIX forward slash,要用 path.Base,
		// 不能用 filepath.Base(后者在 Windows 上不识别 /)。
		if path.Base(h.Name) != name {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		out.Close()
		return nil
	}
}

// extractZipFile 从 .zip 里抽取 basename=name 的第一个匹配文件 → outPath。
//
// Windows release 是 zip 格式,内部路径形如:
//
//	onnxruntime-win-x64-1.20.0/lib/onnxruntime.dll
func extractZipFile(src, name, outPath string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		// 同 tar:zip 条目内部路径也是 forward slash,用 path.Base。
		if path.Base(f.Name) != name {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		if _, err := io.Copy(out, rc); err != nil {
			rc.Close()
			out.Close()
			return err
		}
		rc.Close()
		out.Close()
		return nil
	}
	return fmt.Errorf("not found in zip: %s", name)
}
