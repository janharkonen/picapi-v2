package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
)

var (
	red   = color.RGBA{255, 0, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
	white = backgrounds["white"]
	black = backgrounds["black"]
	grey  = defaultBackground
)

// testImage is 200x100: red on the left half and blue on the right half.
func testImage() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	draw.Draw(img, img.Bounds(), image.NewUniform(blue), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, 100, 100), image.NewUniform(red), image.Point{}, draw.Src)
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBackground(t *testing.T) {
	type pixels map[image.Point]color.RGBA
	source := encodePNG(t, testImage())
	for _, tt := range []struct {
		query         string
		width, height int
		pixels        pixels
	}{
		{"BG=115", 230, 115, pixels{{14, 50}: grey, {15, 50}: red, {214, 50}: blue, {215, 50}: grey, {100, 6}: grey, {100, 7}: red}},
		{"BGw=200&BGh=125", 400, 125, pixels{{99, 60}: grey, {100, 60}: red, {299, 60}: blue, {300, 60}: grey, {200, 11}: grey, {200, 12}: blue}},
		{"BGc=white&BGw=200&BGh=125", 400, 125, pixels{{0, 0}: white, {399, 124}: white, {150, 60}: red}},
		{"BGc=black&BG=200", 400, 200, pixels{{0, 0}: black}},
		{"BGc=pink&BG=200", 400, 200, pixels{{0, 0}: grey}},
		{"BGw=90&BGh=20", 180, 20, pixels{{0, 0}: red, {89, 0}: red, {90, 0}: blue, {179, 19}: blue}},
		{"BGl=150", 300, 100, pixels{{99, 0}: grey, {100, 0}: red, {299, 0}: blue}},
		{"BGr=150", 300, 100, pixels{{0, 0}: red, {199, 0}: blue, {200, 0}: grey}},
		{"BGt=150", 200, 150, pixels{{0, 49}: grey, {0, 50}: red, {0, 149}: red}},
		{"BGb=150", 200, 150, pixels{{0, 0}: red, {0, 99}: red, {0, 100}: grey}},
		{"BGl=50", 100, 100, pixels{{0, 0}: blue}},
		{"BGr=50", 100, 100, pixels{{99, 0}: red}},
		// Parameters apply in URL order, and a color only to what follows it.
		{"BGl=150&BGc=white&BGr=200", 600, 100, pixels{{0, 0}: grey, {100, 0}: red, {299, 0}: blue, {300, 0}: white}},
		{"BG=110&BGc=white", 220, 110, pixels{{0, 0}: grey}},
		// What was cropped away does not come back.
		{"BGl=50&BGl=200", 200, 100, pixels{{99, 0}: grey, {100, 0}: blue}},
		{"BG=0.0001", 1, 1, nil},
	} {
		t.Run(tt.query, func(t *testing.T) {
			transform, err := parseTransform(tt.query)
			if err != nil {
				t.Fatal(err)
			}
			data, contentType, err := transformImage(bytes.NewReader(source), transform)
			if err != nil {
				t.Fatal(err)
			}
			if contentType != "image/png" {
				t.Errorf("content type %q", contentType)
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if b := img.Bounds(); b.Dx() != tt.width || b.Dy() != tt.height {
				t.Fatalf("size %dx%d, want %dx%d", b.Dx(), b.Dy(), tt.width, tt.height)
			}
			for p, want := range tt.pixels {
				if got := color.RGBAModel.Convert(img.At(p.X, p.Y)); got != want {
					t.Errorf("pixel %v is %v, want %v", p, got, want)
				}
			}
		})
	}
}

func TestTransparencyIsKept(t *testing.T) {
	data, _, err := transformImage(bytes.NewReader(encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 10, 10)))),
		imageTransform{ops: []bgOp{{"BGl", 200, white}}})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(9, 0).RGBA(); a != 0xFFFF {
		t.Error("padding is not opaque")
	}
	if _, _, _, a := img.At(10, 0).RGBA(); a != 0 {
		t.Error("transparent pixels were filled")
	}
}

func TestJPEGOrientation(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, testImage(), &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	// Orientation 6: turn 90° clockwise, so the red left half ends up on top.
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	segment := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(exif)+2))
	source := append([]byte{0xFF, 0xD8}, segment...)
	source = append(source, exif...)
	source = append(source, buf.Bytes()[2:]...)

	data, contentType, err := transformImage(bytes.NewReader(source), imageTransform{ops: []bgOp{{"BGt", 150, white}}})
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "image/jpeg" {
		t.Errorf("content type %q", contentType)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 100 || b.Dy() != 300 {
		t.Fatalf("size %v, want 100x300", b.Size())
	}
	for y, want := range map[int]color.RGBA{50: white, 150: red, 250: blue} {
		r, g, b, _ := img.At(50, y).RGBA()
		near := func(got uint32, want uint8) bool { return max(int(got>>8), int(want))-min(int(got>>8), int(want)) < 8 }
		if !near(r, want.R) || !near(g, want.G) || !near(b, want.B) {
			t.Errorf("pixel at y=%d is %v, want about %v", y, img.At(50, y), want)
		}
	}
}

func TestJPEGQuality(t *testing.T) {
	// Fine detail makes the difference between quality settings measurable.
	img := image.NewGray(image.Rect(0, 0, 320, 180))
	for i := range img.Pix {
		img.Pix[i] = byte(i * (i/320 + 1))
	}
	var source bytes.Buffer
	if err := jpeg.Encode(&source, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	previous := source.Len()
	for _, tt := range []struct {
		query   string
		quality float64
		encoder int
	}{
		{"quality=100", 100, 100},
		{"quality=%39%30", 90, 90},
		{"quality=49.5", 49.5, 50},
		{"quality=10", 10, 10},
		{"quality=1", 1, 1},
		{"quality=0%2E1", 0.1, 1},
	} {
		transform, err := parseTransform(tt.query)
		if err != nil || transform.quality != tt.quality || transform.encoderQuality() != tt.encoder {
			t.Fatalf("%s: got quality %g, encoder %d, error %v", tt.query, transform.quality, transform.encoderQuality(), err)
		}
		data, contentType, err := transformImage(bytes.NewReader(source.Bytes()), transform)
		if err != nil {
			t.Fatal(err)
		}
		if tt.quality == 100 {
			if contentType != "image/jpeg" || !bytes.Equal(data, source.Bytes()) {
				t.Fatal("quality=100 changed the original JPEG")
			}
			continue
		}
		if contentType != "image/jpeg" || len(data) >= previous {
			t.Fatalf("%s: got %s, %d bytes, want JPEG smaller than %d", tt.query, contentType, len(data), previous)
		}
		decoded, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil || decoded.Bounds() != img.Bounds() {
			t.Fatalf("%s: invalid JPEG or dimensions: %v", tt.query, err)
		}
		previous = len(data)
	}
}

func TestPixelatePreservesAlpha(t *testing.T) {
	// A padded canvas may start at a negative coordinate and end mid-block.
	img := image.NewNRGBA(image.Rect(-2, 0, 2, 1))
	img.SetNRGBA(-2, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(-1, 0, color.NRGBA{B: 255, A: 85})
	img.SetNRGBA(0, 0, color.NRGBA{G: 255})
	img.SetNRGBA(1, 0, color.NRGBA{G: 255, A: 255})
	pixelate(img, 3)
	for i, want := range []color.NRGBA{
		{R: 191, B: 63, A: 255},
		{R: 191, B: 63, A: 85},
		{R: 191, B: 63, A: 0},
		{G: 255, A: 255},
	} {
		if got := img.NRGBAAt(i-2, 0); got != want {
			t.Errorf("pixel %d: got %v, want %v", i-2, got, want)
		}
	}
}

func TestQualityKeepsSmallerOriginal(t *testing.T) {
	source := encodePNG(t, image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	data, contentType, err := transformImage(bytes.NewReader(source), imageTransform{quality: 90})
	if err != nil || contentType != "image/png" || !bytes.Equal(data, source) {
		t.Fatalf("expected original PNG (%d bytes), got %s (%d bytes), error %v", len(source), contentType, len(data), err)
	}
}

func TestSizeCap(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	random := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(i/1200/2 + random.IntN(60))
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	jpegSource, pngSource := buf.Bytes(), encodePNG(t, img)
	for _, tt := range []struct {
		source      []byte
		query       string
		contentType string
		limit       int // bytes; zero if the cap cannot be met
	}{
		{jpegSource, "sizecap=20", "image/jpeg", 20_000},
		{jpegSource, "sizecap=20&BG=110", "image/jpeg", 20_000},
		{jpegSource, "sizecap=20&file=webp", "image/webp", 20_000},
		{pngSource, "sizecap=20", "image/webp", 20_000},
		{jpegSource, "sizecap=1", "image/jpeg", 0},
	} {
		transform, err := parseTransform(tt.query)
		if err != nil {
			t.Fatal(err)
		}
		data, contentType, err := transformImage(bytes.NewReader(tt.source), transform)
		if err != nil || contentType != tt.contentType {
			t.Fatalf("%s: content type %q, error %v", tt.query, contentType, err)
		}
		if tt.limit > 0 && (len(data) > tt.limit || len(data) < tt.limit/3) {
			t.Errorf("%s: got %d bytes, want at most %d and not far below", tt.query, len(data), tt.limit)
		}
		if tt.limit == 0 {
			lowest, _, err := transformImage(bytes.NewReader(tt.source), imageTransform{quality: 1})
			if err != nil || !bytes.Equal(data, lowest) {
				t.Errorf("%s: want the lowest quality, got %d bytes, error %v", tt.query, len(data), err)
			}
		}
	}
}

func TestServeObject(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pic := testImage()
	pic.Set(0, 0, color.Transparent)
	// Add enough detail for lossy compression to beat the two-color PNG.
	for y := 50; y < 100; y++ {
		for x := range 200 {
			pic.SetRGBA(x, y, color.RGBA{uint8(x * y), uint8(x + y), uint8(y), 255})
		}
	}
	source := encodePNG(t, pic)
	bucket := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bucket/pic.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(source)
		case "/bucket/notes.txt":
			w.Write([]byte("hello"))
		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
		}
	}))
	defer bucket.Close()
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(bucket.URL),
		Region:       "auto",
		Credentials:  credentials.NewStaticCredentialsProvider("id", "secret", ""),
		UsePathStyle: true,
	})
	r := gin.New()
	r.GET("/*key", func(c *gin.Context) { serveObject(c, client, "bucket") })

	for _, tt := range []struct {
		url       string
		status    int
		unchanged bool
	}{
		{"/pic.png", 200, true},
		{"/pic.png?utm_source=x", 200, true},
		{"/pic.png?BGc=white", 200, true},
		{"/pic.png?BG=115", 200, false},
		{"/pic.png?BG=", 400, false},
		{"/pic.png?BG=0", 400, false},
		{"/pic.png?BG=-10", 400, false},
		{"/pic.png?BG=NaN", 400, false},
		{"/pic.png?BGw=Inf", 400, false},
		{"/pic.png?BG=abc", 400, false},
		{"/pic.png?BG=10000", 422, false},
		{"/missing.png?quality=", 400, false},
		{"/pic.png?quality=0", 400, false},
		{"/pic.png?quality=-1", 400, false},
		{"/pic.png?quality=101", 400, false},
		{"/pic.png?quality=100.1", 400, false},
		{"/pic.png?quality=NaN", 400, false},
		{"/pic.png?quality=Inf", 400, false},
		{"/pic.png?quality=100.0", 200, true},
		{"/pic.png?quality=bad", 400, false},
		{"/pic.png?quality=90&BGw=8192", 422, false},
		{"/notes.txt?quality=90", 415, false},
		{"/pic.png?sizecap=1200", 200, true},
		{"/pic.png?sizecap=0", 400, false},
		{"/pic.png?sizecap=-1", 400, false},
		{"/pic.png?sizecap=bad", 400, false},
		{"/pic.png?file=", 400, false},
		{"/pic.png?file=png", 400, false},
		{"/pic.png?BGw=8200&file=webp", 422, false},
		{"/notes.txt?file=webp", 415, false},
		{"/notes.txt?BG=115", 415, false},
		{"/missing.png?BG=115", 404, false},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", tt.url, nil))
		if w.Code != tt.status {
			t.Errorf("%s: status %d, want %d (%s)", tt.url, w.Code, tt.status, w.Body)
		}
		if w.Code == 200 && bytes.Equal(w.Body.Bytes(), source) != tt.unchanged {
			t.Errorf("%s: unchanged = %v, want %v", tt.url, !tt.unchanged, tt.unchanged)
		}
	}

	for _, tt := range []struct {
		query string
		left  int
		lossy bool
	}{
		{"file=webp", 0, false},
		{"file=webp&quality=100", 0, false},
		{"file=webp&BGc=white&BGl=150", 100, false},
		{"BGc=white&BGl=150&file=webp", 100, false},
		{"quality=90", 0, true},
		{"quality=9.5", 0, true},
		{"quality=0.1", 0, true},
		{"quality=90&BGc=white&BGl=150&file=webp", 100, true},
		{"file=webp&BGc=white&BGl=150&quality=90", 100, true},
	} {
		t.Run(tt.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/pic.png?"+tt.query, nil))
			if w.Code != 200 || w.Header().Get("Content-Type") != "image/webp" {
				t.Fatalf("status %d, content type %q", w.Code, w.Header().Get("Content-Type"))
			}
			if tt.lossy && tt.left == 0 && w.Body.Len() >= len(source) {
				t.Errorf("got %d bytes, want fewer than %d", w.Body.Len(), len(source))
			}
			img, format, err := image.Decode(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			if format != "webp" || img.Bounds().Size() != image.Pt(200+tt.left, 100) {
				t.Fatalf("got %s %v, want WebP %dx100", format, img.Bounds().Size(), 200+tt.left)
			}
			if _, _, _, a := img.At(tt.left, 0).RGBA(); a != 0 {
				t.Error("transparency lost")
			}
			if tt.lossy {
				if _, ok := img.(*image.NYCbCrA); !ok {
					t.Errorf("expected lossy WebP with alpha, got %T", img)
				}
				return
			}
			if tt.left > 0 && color.RGBAModel.Convert(img.At(0, 0)) != white {
				t.Error("missing white padding")
			}
			if color.RGBAModel.Convert(img.At(tt.left+1, 0)) != red {
				t.Error("source pixel changed")
			}
		})
	}
}
