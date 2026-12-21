package wecomnotify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"

	"github.com/EziosWJ/weighbridge/server/internal/agentbridge"
	"github.com/EziosWJ/weighbridge/server/internal/camera"
)

const (
	// MaxMediaBytes is the conservative per-image limit accepted by WeCom.
	MaxMediaBytes = 2 << 20
	// maxInputSide and maxInputPixels bound the decoded source image.
	maxInputSide   = 10000
	maxInputPixels = 40000000
	// photoMaxSide and photoMaxPixels bound normalized camera photos.
	photoMaxSide   = 2560
	photoMaxPixels = 4000000
)

// ImageResolver loads the raw bytes of a captured camera photo by its stored
// reference.
type ImageResolver interface {
	Read(ctx context.Context, source, imageID string) ([]byte, error)
}

// LocalImages resolves both Server-acquired camera images and historical
// Agent-uploaded images from local disk.
type LocalImages struct {
	camera *camera.Service
	agents *agentbridge.Hub
}

func NewLocalImages(cameraService *camera.Service, agents *agentbridge.Hub) LocalImages {
	return LocalImages{camera: cameraService, agents: agents}
}

func (l LocalImages) Read(ctx context.Context, source, imageID string) ([]byte, error) {
	if imageID == "" {
		return nil, errors.New("图片引用为空")
	}
	switch source {
	case "server":
		if l.camera == nil {
			return nil, errors.New("摄像头模块未配置")
		}
		path, err := l.camera.ImagePath(ctx, imageID)
		if err != nil {
			return nil, fmt.Errorf("抓拍图片不可用: %w", err)
		}
		return os.ReadFile(path)
	case "agent", "":
		if l.agents == nil {
			return nil, errors.New("Agent 图片目录未配置")
		}
		return l.agents.ReadLocalImage(imageID)
	default:
		return nil, fmt.Errorf("不支持的图片来源: %s", source)
	}
}

type normalizedImage struct {
	data        []byte
	contentType string
	ext         string
	width       int
	height      int
	sha256      string
}

type normalizeOptions struct {
	requirePNG bool
	maxSide    int
	maxPixels  int
}

// normalizeImageData validates and, when necessary, resizes/re-encodes an
// image so it fits WeCom's format and 2 MiB limits.
func normalizeImageData(data []byte, opts normalizeOptions) (normalizedImage, error) {
	if len(data) == 0 {
		return normalizedImage{}, errors.New("图片内容为空")
	}
	if opts.maxSide <= 0 {
		opts.maxSide = photoMaxSide
	}
	if opts.maxPixels <= 0 {
		opts.maxPixels = photoMaxPixels
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return normalizedImage{}, errors.New("仅支持有效 PNG/JPEG 图片")
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > maxInputSide || config.Height > maxInputSide ||
		int64(config.Width) > maxInputPixels/int64(config.Height) {
		return normalizedImage{}, errors.New("图片尺寸超出支持范围")
	}
	formatAllowed := format == "jpeg" || format == "png"
	if opts.requirePNG && format != "png" {
		formatAllowed = false
	}
	fits := len(data) <= MaxMediaBytes && config.Width <= opts.maxSide && config.Height <= opts.maxSide &&
		int64(config.Width)*int64(config.Height) <= int64(opts.maxPixels) && formatAllowed
	if fits {
		if _, _, decodeErr := image.Decode(bytes.NewReader(data)); decodeErr != nil {
			return normalizedImage{}, errors.New("图片内容无法完整解码")
		}
		return buildNormalizedImage(data, format, config.Width, config.Height), nil
	}

	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return normalizedImage{}, errors.New("图片内容无法完整解码")
	}
	bounds := decoded.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return normalizedImage{}, errors.New("图片尺寸无效")
	}
	factor := 1.0
	if srcW > opts.maxSide {
		factor = math.Min(factor, float64(opts.maxSide)/float64(srcW))
	}
	if srcH > opts.maxSide {
		factor = math.Min(factor, float64(opts.maxSide)/float64(srcH))
	}
	if pixels := int64(srcW) * int64(srcH); pixels > int64(opts.maxPixels) {
		factor = math.Min(factor, math.Sqrt(float64(opts.maxPixels)/float64(pixels)))
	}
	width := max(1, int(math.Round(float64(srcW)*factor)))
	height := max(1, int(math.Round(float64(srcH)*factor)))

	if opts.requirePNG {
		for attempt := 0; attempt < 8; attempt++ {
			target := resizeBilinear(decoded, width, height)
			var buf bytes.Buffer
			if err := png.Encode(&buf, target); err != nil {
				return normalizedImage{}, err
			}
			if buf.Len() <= MaxMediaBytes {
				return buildNormalizedImage(buf.Bytes(), "png", width, height), nil
			}
			width = max(1, int(float64(width)*0.85))
			height = max(1, int(float64(height)*0.85))
		}
		return normalizedImage{}, errors.New("图片压缩后仍超过大小限制")
	}

	qualities := []int{85, 78, 70, 62}
	for attempt := 0; attempt < 8; attempt++ {
		target := resizeBilinear(decoded, width, height)
		for _, quality := range qualities {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, target, &jpeg.Options{Quality: quality}); err != nil {
				return normalizedImage{}, err
			}
			if buf.Len() <= MaxMediaBytes {
				return buildNormalizedImage(buf.Bytes(), "jpeg", width, height), nil
			}
		}
		width = max(1, int(float64(width)*0.8))
		height = max(1, int(float64(height)*0.8))
	}
	return normalizedImage{}, errors.New("图片压缩后仍超过大小限制")
}

func buildNormalizedImage(data []byte, format string, width, height int) normalizedImage {
	sum := sha256.Sum256(data)
	contentType, ext := "image/jpeg", "jpg"
	if format == "png" {
		contentType, ext = "image/png", "png"
	}
	return normalizedImage{
		data: append([]byte(nil), data...), contentType: contentType, ext: ext,
		width: width, height: height, sha256: hex.EncodeToString(sum[:]),
	}
}

func resizeBilinear(src image.Image, width, height int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	converted := image.NewNRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(converted, converted.Bounds(), src, b.Min, draw.Src)
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	if sw == 0 || sh == 0 || width == 0 || height == 0 {
		return dst
	}
	xRatio := float64(sw) / float64(width)
	yRatio := float64(sh) / float64(height)
	sample := func(x, y int) (r, g, b, a float64) {
		offset := (y*sw + x) * 4
		return float64(converted.Pix[offset]), float64(converted.Pix[offset+1]), float64(converted.Pix[offset+2]), float64(converted.Pix[offset+3])
	}
	for y := 0; y < height; y++ {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		if sy > float64(sh-1) {
			sy = float64(sh - 1)
		}
		y0 := int(math.Floor(sy))
		wy := sy - float64(y0)
		y1 := min(y0+1, sh-1)
		for x := 0; x < width; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			if sx > float64(sw-1) {
				sx = float64(sw - 1)
			}
			x0 := int(math.Floor(sx))
			wx := sx - float64(x0)
			x1 := min(x0+1, sw-1)
			r00, g00, b00, a00 := sample(x0, y0)
			r10, g10, b10, a10 := sample(x1, y0)
			r01, g01, b01, a01 := sample(x0, y1)
			r11, g11, b11, a11 := sample(x1, y1)
			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy
			offset := (y*width + x) * 4
			dst.Pix[offset] = clampByte(r00*w00 + r10*w10 + r01*w01 + r11*w11)
			dst.Pix[offset+1] = clampByte(g00*w00 + g10*w10 + g01*w01 + g11*w11)
			dst.Pix[offset+2] = clampByte(b00*w00 + b10*w10 + b01*w01 + b11*w11)
			dst.Pix[offset+3] = clampByte(a00*w00 + a10*w10 + a01*w01 + a11*w11)
		}
	}
	return dst
}

func clampByte(value float64) uint8 {
	if value <= 0 {
		return 0
	}
	if value >= 255 {
		return 255
	}
	return uint8(value + 0.5)
}
