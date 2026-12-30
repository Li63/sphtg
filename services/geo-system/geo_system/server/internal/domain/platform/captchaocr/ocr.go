//go:build cgo

// Package captchaocr 在 Go 内本地识别"字符图片验证码"(无 Python 依赖)。
//
// 模型 = ddddocr 的 common_old.onnx(CRNN + CTC,默认模型)。本包**逐字节复刻** ddddocr 的识别管线:
//
//	预处理:resize 到 (W,64) keep-aspect → 灰度(ITU-R 601) → /255.0,张量 (1,1,64,W);
//	推理  :onnxruntime 输入 "input1" → 输出 "387" 形状 (seqlen,1,numClasses) 的 logits;
//	解码  :每时间步 argmax → CTC 贪心(去连续重复 + 去 blank=0)→ 映射 charset。
//
// charset(8210 项,idx0=blank)从 Python 端 ddddocr.get_charset() 导出,go:embed 进二进制,保证与上游一致。
//
// onnxruntime 共享库(.dll/.so)复用项目已有的 embedder 基建(installer 自动下载的那个),
// 不额外引入依赖。**必须 CGO_ENABLED=1 编译**(onnxruntime_go 用 cgo 包 C API,运行时 dlopen 库);
// 非 cgo 构建走 ocr_stub.go,返回 ErrNotCompiled,调用方据此回落人工。
package captchaocr

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // 注册 jpeg 解码(验证码图是 jpeg)
	_ "image/png"  // 注册 png 解码
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
	"golang.org/x/image/draw"
)

//go:embed charset.json
var charsetJSON []byte

// common_old.onnx = ddddocr 默认 OCR 模型(13MB,CRNN+CTC)。go:embed 进二进制随发布分发,
// 运行时用 NewDynamicAdvancedSessionWithONNXData 从字节加载,节点无需额外拷模型文件。
// (注:ddddocr 默认用 common_old.onnx;common.onnx 是 beta 且输出元数据有 bug,勿用。)
//
//go:embed common_old.onnx
var modelData []byte

const (
	inputName  = "input1" // ddddocr common.onnx 输入名
	outputName = "387"    // ddddocr common.onnx 输出名(运行时形状 (seqlen,1,numClasses))
	imgHeight  = 64       // 模型固定高度
	blankIndex = 0        // CTC blank = charset 索引 0(空串)
)

var (
	ortInitOnce sync.Once
	ortInitErr  error
)

// Engine 一个加载好的字符验证码 OCR 引擎。Run 内部串行化(onnxruntime session 非并发安全)。
type Engine struct {
	session *ort.DynamicAdvancedSession
	charset []string
	mu      sync.Mutex
}

// New 加载内置模型。ortLibPath=onnxruntime 共享库(.dll/.so)绝对路径
// (复用 embedder Installer 装好的那个 runtime)。
// onnxruntime 环境进程级初始化一次(InitializeEnvironment 重复调用会报错)。
func New(ortLibPath string) (*Engine, error) {
	var charset []string
	if err := json.Unmarshal(charsetJSON, &charset); err != nil {
		return nil, fmt.Errorf("captchaocr: 解析内置 charset: %w", err)
	}
	if len(charset) == 0 {
		return nil, fmt.Errorf("captchaocr: charset 为空")
	}
	ortInitOnce.Do(func() {
		// onnxruntime 进程级环境全局唯一,本进程的内置 embedding 后端(fastembed)也会初始化它。
		// fastembed 自带 `if !ort.IsInitialized()` 守卫,故谁先初始化都行;但 InitializeEnvironment
		// 重复调用会返回 "already initialized" 错误。这里必须同样先判 IsInitialized:embedder 先就绪
		// (启动期后台 Resolve 已下载 runtime 并初始化环境)时直接复用,否则会把 captcha 永久卡在
		// 初始化失败上。两边共用同一份 onnxruntime 共享库(都取自 embedder Installer 的 runtime 路径)。
		if ort.IsInitialized() {
			return
		}
		if ortLibPath != "" {
			ort.SetSharedLibraryPath(ortLibPath)
		}
		ortInitErr = ort.InitializeEnvironment()
	})
	if ortInitErr != nil {
		return nil, fmt.Errorf("captchaocr: 初始化 onnxruntime: %w", ortInitErr)
	}
	sess, err := ort.NewDynamicAdvancedSessionWithONNXData(modelData, []string{inputName}, []string{outputName}, nil)
	if err != nil {
		return nil, fmt.Errorf("captchaocr: 加载内置模型: %w", err)
	}
	return &Engine{session: sess, charset: charset}, nil
}

// Recognize 识别一张验证码图(jpeg/png 字节),返回识别出的字符串。
func (e *Engine) Recognize(img []byte) (string, error) {
	data, w, err := preprocess(img)
	if err != nil {
		return "", err
	}
	inputTensor, err := ort.NewTensor(ort.NewShape(1, 1, int64(imgHeight), int64(w)), data)
	if err != nil {
		return "", fmt.Errorf("captchaocr: 建输入张量: %w", err)
	}
	defer inputTensor.Destroy()

	outputs := []ort.ArbitraryTensor{nil} // nil → onnxruntime_go 按运行时形状自动分配
	e.mu.Lock()
	err = e.session.Run([]ort.ArbitraryTensor{inputTensor}, outputs)
	e.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("captchaocr: 推理: %w", err)
	}
	out, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return "", fmt.Errorf("captchaocr: 输出张量类型异常 %T", outputs[0])
	}
	defer out.Destroy()
	return e.decode(out.GetData(), out.GetShape()), nil
}

// Close 释放 session(进程级 onnxruntime 环境不在此销毁)。
func (e *Engine) Close() error {
	if e.session != nil {
		return e.session.Destroy()
	}
	return nil
}

// preprocess 复刻 ddddocr 默认模型预处理。返回 float32 数据(行优先 len=64*W)与宽度 W。
func preprocess(imgBytes []byte) ([]float32, int, error) {
	src, _, err := image.Decode(bytes.NewReader(imgBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("captchaocr: 解码图片: %w", err)
	}
	b := src.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		return nil, 0, fmt.Errorf("captchaocr: 空图片")
	}
	// target_width = origW * (64 / origH),与 ddddocr 一致(int 截断)。
	w := int(float64(b.Dx()) * (float64(imgHeight) / float64(b.Dy())))
	if w < 1 {
		w = 1
	}
	// 先 resize(彩色)再灰度,顺序与 ddddocr 一致。CatmullRom(双三次)近似 PIL 的 LANCZOS。
	dst := image.NewRGBA(image.Rect(0, 0, w, imgHeight))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)

	// 灰度(color.GrayModel 用 ITU-R 601 定点系数,与 PIL convert('L') 一致)+ 归一化 /255。
	data := make([]float32, imgHeight*w)
	for y := 0; y < imgHeight; y++ {
		for x := 0; x < w; x++ {
			g := color.GrayModel.Convert(dst.At(x, y)).(color.Gray).Y
			data[y*w+x] = float32(g) / 255.0
		}
	}
	return data, w, nil
}

// decode CTC 贪心解码。out 形状 (seqlen, 1, numClasses) 行优先。
func (e *Engine) decode(out []float32, shape ort.Shape) string {
	if len(shape) != 3 {
		return ""
	}
	seqLen := int(shape[0])
	numClasses := int(shape[2]) // shape[1] == batch == 1
	if seqLen <= 0 || numClasses <= 0 || len(out) < seqLen*numClasses {
		return ""
	}
	var sb strings.Builder
	prev := -1
	for t := 0; t < seqLen; t++ {
		base := t * numClasses
		best := 0
		bestVal := out[base]
		for c := 1; c < numClasses; c++ {
			if v := out[base+c]; v > bestVal {
				bestVal, best = v, c
			}
		}
		// CTC:仅当与上一时间步不同才考虑;blank(0)丢弃。
		if best != prev && best != blankIndex && best < len(e.charset) {
			sb.WriteString(e.charset[best])
		}
		prev = best
	}
	return sb.String()
}
