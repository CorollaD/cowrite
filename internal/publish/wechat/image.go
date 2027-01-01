package wechat

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"

	_ "image/gif"
	_ "image/png"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// What WeChat documents for images in the text (JPEG or PNG, under 1 MB)
// and for covers (up to 10 MB). Kept a little below, as it does not say
// which megabyte it means.
const (
	maxBodyImage  = 1_000_000
	maxCoverImage = 10_000_000
	// maxPixels bounds the memory taken by unpacking an image.
	maxPixels = 120_000_000
)

var errImageFormat = errors.New("公众号不支持这种图片格式，请换成 JPG 或 PNG")

// fitImage returns an image as WeChat takes it: as it is if possible,
// otherwise as a JPEG small enough. A GIF of acceptable size is left alone,
// since converting it would stop its animation.
func fitImage(data []byte, limit int) ([]byte, string, error) {
	ct := http.DetectContentType(data)
	switch ct {
	case "image/jpeg", "image/png", "image/gif":
		if len(data) < limit {
			return data, ct, nil
		}
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", errImageFormat
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPixels/cfg.Height {
		return nil, "", errors.New("图片尺寸太大，请先缩小")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("图片已损坏，无法读取: %w", err)
	}
	turn := orientation(data)

	// Articles are shown about 1080 pixels wide at most, so size goes
	// before quality does.
	for _, width := range []int{2160, 1440, 1080, 720} {
		img := turned(flatten(src, width), turn)
		for _, quality := range []int{88, 75} {
			var out bytes.Buffer
			if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
				return nil, "", fmt.Errorf("转换图片失败: %w", err)
			}
			if out.Len() < limit {
				return out.Bytes(), "image/jpeg", nil
			}
		}
	}
	return nil, "", errors.New("图片压缩后仍然超过公众号的大小上限，请先缩小")
}

// Shrink returns an image as a JPEG no wider or higher than size, the right
// way up, for showing it to a model.
func Shrink(data []byte, size int) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPixels/cfg.Height {
		return nil, errors.New("image too large")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	width := size
	if cfg.Height > cfg.Width {
		width = max(1, size*cfg.Width/cfg.Height)
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, turned(flatten(src, width), orientation(data)), &jpeg.Options{Quality: 80})
	return out.Bytes(), err
}

// flatten draws an image on white, no wider than width: JPEG has no
// transparency, and leaving it out would turn it black.
func flatten(src image.Image, width int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > width {
		w, h = width, max(1, h*width/w)
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	if w == b.Dx() {
		draw.Draw(out, out.Bounds(), src, b.Min, draw.Over)
	} else {
		draw.CatmullRom.Scale(out, out.Bounds(), src, b, draw.Over, nil)
	}
	return out
}

// turned applies an EXIF orientation. Photos from phones are often stored
// sideways with a note on how to turn them, which converting loses.
func turned(src *image.RGBA, orientation int) *image.RGBA {
	if orientation < 2 || orientation > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	size := image.Rect(0, 0, w, h)
	if orientation >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	out := image.NewRGBA(size)
	for y := range h {
		for x := range w {
			var tx, ty int
			switch orientation {
			case 2:
				tx, ty = w-1-x, y
			case 3:
				tx, ty = w-1-x, h-1-y
			case 4:
				tx, ty = x, h-1-y
			case 5:
				tx, ty = y, x
			case 6:
				tx, ty = h-1-y, x
			case 7:
				tx, ty = h-1-y, w-1-x
			case 8:
				tx, ty = y, w-1-x
			}
			out.SetRGBA(tx, ty, src.RGBAAt(x, y))
		}
	}
	return out
}

// orientation reads the EXIF orientation of a JPEG, 1 if it has none.
func orientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(data) && data[i] == 0xFF; {
		marker, size := data[i+1], int(binary.BigEndian.Uint16(data[i+2:]))
		if marker == 0xDA || size < 2 || i+2+size > len(data) {
			return 1
		}
		if part := data[i+4 : i+2+size]; marker == 0xE1 && bytes.HasPrefix(part, []byte("Exif\x00\x00")) {
			return tiffOrientation(part[6:])
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.LittleEndian
	if string(tiff[:2]) == "MM" {
		order = binary.BigEndian
	}
	at := uint64(order.Uint32(tiff[4:]))
	if at+2 > uint64(len(tiff)) {
		return 1
	}
	n := uint64(order.Uint16(tiff[at:]))
	for k := range n {
		entry := at + 2 + 12*k
		if entry+12 > uint64(len(tiff)) {
			break
		}
		if order.Uint16(tiff[entry:]) == 0x0112 {
			if v := int(order.Uint16(tiff[entry+8:])); v >= 1 && v <= 8 {
				return v
			}
			break
		}
	}
	return 1
}
