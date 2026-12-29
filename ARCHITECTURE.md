# picapi-v2

`api/main.go` maps each GET path to a key in an S3-compatible bucket. It
validates transform parameters before fetching the object. With no canvas,
format or quality change, it streams the original bytes and storage headers. The API
does not cache results or write changes back to the bucket.

## Image transforms

`api/background.go` decodes JPEG, PNG, GIF (first frame), or WebP in memory,
applies JPEG EXIF orientation, then crops or pads the canvas in `BG*` query
order. `BGc` sets the fill color for subsequent operations.

Format and quality apply after all canvas operations, regardless of parameter
order. `quality` specifies **quality retained** on a scale above 0 through 100.
Decimals are accepted. Higher values keep more detail. The setting does not
change dimensions or guarantee an exact percentage of visual detail or bytes.

- `quality=100` alone streams the original bytes and storage headers.
- With `quality=100` or no quality setting, `file=webp` selects lossless WebP
  (`nativewebp`). Canvas changes without format conversion produce JPEG for
  JPEG sources (quality 100 if requested, otherwise 90) and PNG for other inputs.
- Below 100, JPEG stays JPEG unless `file=webp` is set. Other inputs use
  lossy WebP (`image/webp`) to preserve transparency. If quality is the only
  change and encoding saves no space, the original bytes and format are returned.

Both lossy encoders use the nearest integer quality, with a minimum of 1.
Below 1, the API also averages colors in blocks `round(1 / quality)` pixels
per side, weighting by alpha and preserving each pixel's transparency.
The container uses `gen2brain/webp` with the `nodynamic` build tag for
WebAssembly encoding without CGO or system libraries.

- `/photo.jpg?quality=90` uses JPEG quality 90/100.
- `/photo.jpg?file=webp&quality=10` uses WebP quality 10/100 for strong compression.
- `/photo.jpg?quality=0.1` averages 10×10 blocks and uses JPEG quality 1/100.
- `/photo.jpg?file=webp` converts the image without resizing.
- `/photo.png?BGc=white&BG=115&file=webp` adds white padding
  to reach 115% of the original width and height, then converts to WebP.

Invalid quality values and empty or unsupported output formats return HTTP 400.
Unsupported image data returns 415. Transform limits (50 MiB input, 50 million
pixels per canvas, 16,384 pixels per side for lossless WebP or 16,383 for
lossy WebP) return 422 when exceeded.
