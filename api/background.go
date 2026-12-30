package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/HugoSmits86/nativewebp"
	"github.com/gen2brain/webp"
	_ "golang.org/x/image/webp"
)

const (
	maxBGParams        = 20
	maxPercent         = 10_000
	maxPixels          = 50_000_000 // source and result; about 200 MB as RGBA
	maxSide            = 65_535     // JPEG limit
	maxWebPSide        = 1 << 14    // lossless WebP stores each dimension minus one in 14 bits
	maxSourceBytes     = 50 << 20
	defaultJPEGQuality = 90
)

var (
	errTooLarge    = errors.New("image is too large to transform")
	errUnsupported = errors.New("only JPEG, PNG, GIF and WebP images can be transformed")
)

var defaultBackground = color.RGBA{128, 128, 128, 255}

var backgrounds = map[string]color.RGBA{
	"white": {255, 255, 255, 255},
	"black": {0, 0, 0, 255},
}

// bgOp resizes the canvas, but not the picture on it, to percent of its size.
type bgOp struct {
	param   string // BG, BGw, BGh, BGl, BGr, BGt or BGb
	percent float64
	color   color.RGBA // fills any area the canvas gains
}

type imageTransform struct {
	ops     []bgOp
	webp    bool
	quality float64 // retained quality percentage, or zero if omitted
	sizeCap int     // target maximum response size in bytes, or zero if omitted
}

func (t imageTransform) lossy() bool {
	return t.quality > 0 && t.quality < 100
}

func (t imageTransform) needsTransform() bool {
	return len(t.ops) > 0 || t.webp || t.lossy() || t.sizeCap > 0
}

func (t imageTransform) encoderQuality() int {
	if t.quality == 0 {
		return defaultJPEGQuality
	}
	// Both encoders take whole numbers; zero would select WebP's default.
	return max(1, int(math.Round(t.quality)))
}

// parseTransform reads BG* parameters in URL order. Format and quality apply
// after all canvas operations, regardless of their position in the query.
func parseTransform(rawQuery string) (imageTransform, error) {
	var transform imageTransform
	background := defaultBackground
	for _, pair := range strings.Split(rawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		switch name {
		case "quality":
			value, err := url.QueryUnescape(value)
			if err != nil {
				return imageTransform{}, errors.New("invalid quality encoding")
			}
			quality, err := strconv.ParseFloat(value, 64)
			if err != nil || !(quality > 0 && quality <= 100) {
				return imageTransform{}, errors.New("quality must be a percentage above 0 and at most 100")
			}
			transform.quality = quality
		case "sizecap":
			kilobytes, err := strconv.Atoi(value)
			if err != nil || kilobytes < 1 {
				return imageTransform{}, errors.New("sizecap must be a whole number of kilobytes, at least 1")
			}
			transform.sizeCap = kilobytes * 1000
		case "file":
			value, err := url.QueryUnescape(value)
			if err != nil || value != "webp" {
				return imageTransform{}, errors.New("file must be webp")
			}
			transform.webp = true
		case "BGc":
			c, ok := backgrounds[value]
			if !ok {
				c = defaultBackground
			}
			background = c
		case "BG", "BGw", "BGh", "BGl", "BGr", "BGt", "BGb":
			value, err := url.QueryUnescape(value)
			if err != nil {
				return imageTransform{}, fmt.Errorf("%s is not a valid percentage", name)
			}
			percent, err := strconv.ParseFloat(value, 64)
			if err != nil || !(percent > 0 && percent <= maxPercent) {
				return imageTransform{}, fmt.Errorf("%s must be a percentage above 0 and at most %d, e.g. %s=115", name, maxPercent, name)
			}
			if len(transform.ops) == maxBGParams {
				return imageTransform{}, fmt.Errorf("at most %d BG parameters are allowed", maxBGParams)
			}
			transform.ops = append(transform.ops, bgOp{name, percent, background})
		}
	}
	return transform, nil
}

// apply returns the canvas r after the operation.
func (op bgOp) apply(r image.Rectangle) image.Rectangle {
	dx := growth(r.Dx(), op.percent)
	dy := growth(r.Dy(), op.percent)
	switch op.param {
	case "BG", "BGw", "BGh":
		if op.param != "BGh" {
			r.Min.X -= dx / 2
			r.Max.X += dx - dx/2
		}
		if op.param != "BGw" {
			r.Min.Y -= dy / 2
			r.Max.Y += dy - dy/2
		}
	case "BGl":
		r.Min.X -= dx
	case "BGr":
		r.Max.X += dx
	case "BGt":
		r.Min.Y -= dy
	case "BGb":
		r.Max.Y += dy
	}
	return r
}

// growth is how many pixels a side gains (or loses, if negative) when it is
// resized to percent of its size. At least one pixel always remains.
func growth(side int, percent float64) int {
	return max(1, int(math.Round(float64(side)*percent/100))) - side
}

func checkSize(width, height int) error {
	if width > maxSide || height > maxSide || width*height > maxPixels {
		return errTooLarge
	}
	return nil
}

// drawBackground applies ops to src. All canvases are computed first, so that
// only the final one is allocated.
func drawBackground(src image.Image, ops []bgOp) (image.Image, error) {
	canvases := make([]image.Rectangle, len(ops))
	canvas := src.Bounds()
	for i, op := range ops {
		canvas = op.apply(canvas)
		if err := checkSize(canvas.Dx(), canvas.Dy()); err != nil {
			return nil, err
		}
		canvases[i] = canvas
	}

	dst := image.NewRGBA(canvas)
	// Paint from the last canvas back to the picture. Whatever a later canvas
	// cropped away stays hidden, even if the canvas grew again after that.
	visible := canvas
	for i := len(ops) - 1; i >= 0; i-- {
		visible = visible.Intersect(canvases[i])
		draw.Draw(dst, visible, image.NewUniform(ops[i].color), image.Point{}, draw.Src)
	}
	visible = visible.Intersect(src.Bounds())
	draw.Draw(dst, visible, src, visible.Min, draw.Src)
	return dst, nil
}

// transformImage decodes an image, applies canvas operations and encodes the result.
func transformImage(r io.Reader, transform imageTransform) ([]byte, string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxSourceBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read image: %w", err)
	}
	if len(data) > maxSourceBytes {
		return nil, "", errTooLarge
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", errUnsupported
	}
	onlySizeCap := len(transform.ops) == 0 && !transform.webp && !transform.lossy()
	if onlySizeCap && (transform.sizeCap == 0 || len(data) <= transform.sizeCap) {
		return data, "image/" + format, nil
	}
	if err := checkSize(config.Width, config.Height); err != nil {
		return nil, "", err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", errUnsupported
	}
	if format == "jpeg" {
		// Encoding drops the EXIF data, so the rotation in it is applied here.
		src = orient(src, jpegOrientation(data))
	}
	dst := src
	if len(transform.ops) > 0 {
		dst, err = drawBackground(src, transform.ops)
		if err != nil {
			return nil, "", err
		}
	}

	encoded, contentType, err := encodeImage(dst, format, transform)
	if err != nil {
		return nil, "", err
	}
	// Scale the quality down by how far the result is over the cap until it fits.
	for transform.sizeCap > 0 && len(encoded) > transform.sizeCap && transform.encoderQuality() > 1 {
		if contentType != "image/jpeg" && !transform.lossy() {
			transform.quality = defaultJPEGQuality // switch from lossless to lossy WebP
		} else {
			transform.quality = float64(max(1, transform.encoderQuality()*transform.sizeCap/len(encoded)))
		}
		encoded, contentType, err = encodeImage(dst, format, transform)
		if err != nil {
			return nil, "", err
		}
	}
	// Don't increase transfer size when compression is the only change.
	if len(transform.ops) == 0 && !transform.webp && len(encoded) >= len(data) {
		return data, "image/" + format, nil
	}
	return encoded, contentType, nil
}

// lossyPixels supplies packed pixels with straight alpha for WebP and pixelation.
func lossyPixels(src image.Image, quality float64) *image.NRGBA {
	pixels, ok := src.(*image.NRGBA)
	if !ok {
		b := src.Bounds()
		pixels = image.NewNRGBA(b)
		draw.Draw(pixels, b, src, b.Min, draw.Src)
	}
	if quality < 1 {
		// Below the encoder minimum, reduce detail instead. Cap before
		// converting to int since even tiny positive percentages are valid.
		side := int(min(float64(maxSide), math.Round(1/quality)))
		if side > 1 {
			pixelate(pixels, side)
		}
	}
	return pixels
}

// Average each block's visible color while keeping every pixel's original alpha.
func pixelate(img *image.NRGBA, side int) {
	bounds := img.Bounds()
	for top := bounds.Min.Y; top < bounds.Max.Y; top += side {
		for left := bounds.Min.X; left < bounds.Max.X; left += side {
			right, bottom := min(left+side, bounds.Max.X), min(top+side, bounds.Max.Y)
			var r, g, b, weight uint64
			for y := top; y < bottom; y++ {
				for x := left; x < right; x++ {
					c := img.NRGBAAt(x, y)
					a := uint64(c.A)
					r += uint64(c.R) * a
					g += uint64(c.G) * a
					b += uint64(c.B) * a
					weight += a
				}
			}
			if weight == 0 {
				continue
			}
			c := color.NRGBA{R: uint8(r / weight), G: uint8(g / weight), B: uint8(b / weight)}
			for y := top; y < bottom; y++ {
				for x := left; x < right; x++ {
					c.A = img.NRGBAAt(x, y).A
					img.SetNRGBA(x, y, c)
				}
			}
		}
	}
}

func encodeImage(dst image.Image, format string, transform imageTransform) ([]byte, string, error) {
	var out bytes.Buffer
	switch {
	case format == "jpeg" && !transform.webp:
		if transform.quality > 0 && transform.quality < 1 {
			dst = lossyPixels(dst, transform.quality)
		}
		err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: transform.encoderQuality()})
		return out.Bytes(), "image/jpeg", err
	case transform.lossy():
		// Lossy WebP stores each dimension directly, not minus one.
		if b := dst.Bounds(); b.Dx() >= maxWebPSide || b.Dy() >= maxWebPSide {
			return nil, "", errTooLarge
		}
		pixels := lossyPixels(dst, transform.quality)
		err := webp.Encode(&out, pixels, webp.Options{Quality: transform.encoderQuality()})
		return out.Bytes(), "image/webp", err
	case transform.webp:
		if b := dst.Bounds(); b.Dx() > maxWebPSide || b.Dy() > maxWebPSide {
			return nil, "", errTooLarge
		}
		err := nativewebp.Encode(&out, dst, &nativewebp.Options{CompressionLevel: nativewebp.BestSpeed})
		return out.Bytes(), "image/webp", err
	default:
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		err := encoder.Encode(&out, dst)
		return out.Bytes(), "image/png", err
	}
}

// orient turns src upright according to an EXIF orientation value.
func orient(src image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	size := image.Rect(0, 0, w, h)
	if orientation >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	dst := image.NewRGBA(size)
	for y := range h {
		for x := range w {
			var dx, dy int
			switch orientation {
			case 2: // mirrored
				dx, dy = w-1-x, y
			case 3: // rotated 180°
				dx, dy = w-1-x, h-1-y
			case 4: // flipped
				dx, dy = x, h-1-y
			case 5: // transposed
				dx, dy = y, x
			case 6: // needs 90° clockwise
				dx, dy = h-1-y, x
			case 7: // transversed
				dx, dy = h-1-y, w-1-x
			case 8: // needs 90° counterclockwise
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// jpegOrientation returns the EXIF orientation (1-8) of a JPEG, or 1 if it has none.
func jpegOrientation(data []byte) int {
	// Walk the segments between the start-of-image marker and the pixel data.
	for i := 2; i+4 <= len(data) && data[i] == 0xFF && data[i+1] != 0xDA; {
		end := i + 2 + int(binary.BigEndian.Uint16(data[i+2:]))
		if end < i+4 || end > len(data) {
			return 1
		}
		if tiff, ok := bytes.CutPrefix(data[i+4:end], []byte("Exif\x00\x00")); ok && data[i+1] == 0xE1 {
			return tiffOrientation(tiff)
		}
		i = end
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
	ifd := int64(order.Uint32(tiff[4:]))
	if ifd+2 > int64(len(tiff)) {
		return 1
	}
	count := int(order.Uint16(tiff[ifd:]))
	entries := tiff[ifd+2:]
	for ; count > 0 && len(entries) >= 12; count-- {
		if order.Uint16(entries) == 0x0112 {
			return int(order.Uint16(entries[8:]))
		}
		entries = entries[12:]
	}
	return 1
}
