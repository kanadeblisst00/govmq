package govmq

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/gen2brain/gav1d/avif"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	encoder "github.com/skip2/go-qrcode"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const maxImageBytes = 5242880

func qrPNG(content string) ([]byte, error) {
	if content == "" {
		return nil, userError("url参数不能为空")
	}
	if len(content) > 2048 {
		return nil, userError("二维码内容不能超过 2048 字节")
	}
	if !cleanText(content) {
		return nil, userError("二维码内容必须为不含控制字符的有效 UTF-8 文本")
	}
	level := encoder.Highest
	if len(content) > 1024 {
		level = encoder.Medium
	}
	qr, err := encoder.New(content, level)
	if err != nil {
		return nil, err
	}
	return qr.PNG(max(200, len(qr.Bitmap())*3))
}
func decodeBase64(s string) (string, error) {
	if len(s) > 4*((maxImageBytes+2)/3) {
		return "", userError("图片体积过大，请压缩后重试")
	}
	text := strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(s)
	encoding := base64.StdEncoding
	if !strings.Contains(text, "=") {
		encoding = base64.RawStdEncoding
	}
	b, err := encoding.DecodeString(text)
	if err != nil {
		return "", userError("图片编码无效")
	}
	return decodeQR(b)
}
func decodeQR(blob []byte) (string, error) {
	if len(blob) == 0 {
		return "", userError("图片数据不能为空")
	}
	if len(blob) > maxImageBytes {
		return "", userError("图片体积过大，请压缩后重试")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(blob))
	// Extended WBMP headers do not have a fixed two-byte signature.
	if err != nil && blob[0] == 0 {
		cfg, err = configWBMP(bytes.NewReader(blob))
		format = "wbmp"
	}
	if err != nil {
		return "", userError("仅支持图片文件")
	}
	w, h := cfg.Width, cfg.Height
	if !rasterDimensions(w, h) {
		return "", userError("图片尺寸过大，请缩小后重试")
	}
	// Keep the former per-image memory guard. Go's process memory limit can be
	// lowered with GOMEMLIMIT; never decompress a large source before checking it.
	budget := min(int64(512*1024*1024), debug.SetMemoryLimit(-1))
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	scale := math.Min(1, 1400/float64(max(w, h)))
	estimate := int64(33554432) + int64(w)*int64(h)*8 + int64(float64(w*h)*scale*scale*160)
	if estimate > budget-int64(memory.HeapAlloc) {
		return "", userError("可用内存不足，请缩小图片后重试")
	}
	var source image.Image
	if format == "avif" {
		// Bound the actual AV1 frames as well as the container's dimensions.
		source, err = avif.Decode(bytes.NewReader(blob), avif.Options{FrameSizeLimit: w * h})
	} else if format == "wbmp" {
		source, err = decodeWBMP(bytes.NewReader(blob))
	} else {
		source, _, err = image.Decode(bytes.NewReader(blob))
	}
	if err != nil {
		return "", userError("图片无法解析，请确认上传的是有效二维码图片")
	}
	reader := qrcode.NewQRCodeReader()
	hints := map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true}
	attempt := func(img image.Image) (string, error) {
		bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
		if err != nil {
			return "", err
		}
		result, err := reader.Decode(bitmap, hints)
		if err != nil {
			return "", err
		}
		text := trimASCII(result.GetText())
		if text == "" {
			return "", errors.New("empty_qr")
		}
		return text, nil
	}
	if max(w, h) <= 1400 {
		if text, err := attempt(source); err == nil {
			return text, nil
		}
	}
	// Process one candidate at a time instead of retaining several large luminance buffers.
	for _, side := range []int{1200, 1000, 800, 640} {
		candidate := resizeImage(source, source.Bounds(), side)
		if text, err := attempt(candidate); err == nil {
			return text, nil
		}
	}
	size := min(w, h, max(64, int(math.Round(float64(min(w, h))*.72))))
	x := (w - size) / 2
	y := max(0, min(h-size, int(math.Floor(float64(h-size)/2-float64(h)*.08))))
	rect := image.Rect(x, y, x+size, y+size).Add(source.Bounds().Min)
	for _, side := range []int{1000, 800, 640} {
		candidate := resizeImage(source, rect, side)
		if text, err := attempt(candidate); err == nil {
			return text, nil
		}
	}
	return "", userError("未识别到二维码")
}
func resizeImage(source image.Image, rect image.Rectangle, side int) image.Image {
	w, h := rect.Dx(), rect.Dy()
	scale := math.Min(1, float64(side)/float64(max(w, h)))
	tw, th := max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(out, out.Bounds(), source, rect, draw.Over, nil)
	return out
}
