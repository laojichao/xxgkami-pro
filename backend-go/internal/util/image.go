package util

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif" // register GIF decoder for DecodeConfig
	_ "image/jpeg"
	_ "image/png"
)

// ImageInfo describes a validated uploaded image.
type ImageInfo struct {
	MIME   string
	Ext    string
	Width  int
	Height int
}

const (
	maxImageDimension = 8192
	maxImagePixels    = 40 * 1000 * 1000
)

// ValidateImage verifies the magic bytes and decodes only the image header to
// reject files whose extension/content-type claims do not match their actual
// contents. It also caps dimensions/pixels to limit decompression bombs.
func ValidateImage(data []byte) (ImageInfo, error) {
	if len(data) < 12 {
		return ImageInfo{}, fmt.Errorf("图片文件过小或已损坏")
	}
	var info ImageInfo
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		info = ImageInfo{MIME: "image/jpeg", Ext: ".jpg"}
	case bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}):
		info = ImageInfo{MIME: "image/png", Ext: ".png"}
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		info = ImageInfo{MIME: "image/gif", Ext: ".gif"}
	case len(data) >= 16 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		w, h, err := webpDimensions(data)
		if err != nil {
			return ImageInfo{}, err
		}
		info = ImageInfo{MIME: "image/webp", Ext: ".webp", Width: w, Height: h}
	default:
		return ImageInfo{}, fmt.Errorf("文件内容不是受支持的图片格式")
	}
	if info.Width == 0 && info.Height == 0 {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return ImageInfo{}, fmt.Errorf("图片解码失败: %w", err)
		}
		if format == "jpeg" && info.MIME != "image/jpeg" || format == "png" && info.MIME != "image/png" || format == "gif" && info.MIME != "image/gif" {
			return ImageInfo{}, fmt.Errorf("图片格式与内容不一致")
		}
		info.Width, info.Height = cfg.Width, cfg.Height
	}
	if info.Width <= 0 || info.Height <= 0 {
		return ImageInfo{}, fmt.Errorf("图片尺寸无效")
	}
	if info.Width > maxImageDimension || info.Height > maxImageDimension || int64(info.Width)*int64(info.Height) > maxImagePixels {
		return ImageInfo{}, fmt.Errorf("图片尺寸过大")
	}
	return info, nil
}

// webpDimensions parses the VP8/VP8L/VP8X header without a third-party WebP
// dependency. Only dimensions are needed before the file is served as-is.
func webpDimensions(data []byte) (int, int, error) {
	if len(data) < 30 {
		return 0, 0, fmt.Errorf("WebP 文件损坏")
	}
	chunk := string(data[12:16])
	switch chunk {
	case "VP8 ":
		if len(data) < 30 {
			return 0, 0, fmt.Errorf("WebP 文件损坏")
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3FFF)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3FFF)
		return w, h, nil
	case "VP8L":
		if len(data) < 25 || data[20] != 0x2F {
			return 0, 0, fmt.Errorf("WebP 文件损坏")
		}
		b := binary.LittleEndian.Uint32(data[21:25])
		w := int(b&0x3FFF) + 1
		h := int((b>>14)&0x3FFF) + 1
		return w, h, nil
	case "VP8X":
		if len(data) < 30 {
			return 0, 0, fmt.Errorf("WebP 文件损坏")
		}
		w := int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16) + 1
		h := int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16) + 1
		return w, h, nil
	default:
		return 0, 0, fmt.Errorf("不支持的 WebP 编码")
	}
}
