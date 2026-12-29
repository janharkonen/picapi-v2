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
order. Without `quality`, `transform_file_type=webp` selects lossless WebP
(`nativewebp`). Otherwise canvas changes alone produce JPEG for JPEG sources
and PNG for everything else.

`quality` is an integer from 1 to 100 specifying **quality reduction**.
Higher values mean more compression, not better quality. The encoder uses
`max(1, 100 - quality)`. This does not resize the image or guarantee a
particular percentage of bytes saved. When quality is the only transform,
the API returns the original bytes and format if re-encoding saves no space.

With `quality`, JPEG stays JPEG unless `transform_file_type=webp` is set.
All other inputs use lossy WebP (`image/webp`) to preserve transparency.
The container uses `gen2brain/webp` with the `nodynamic` build tag for
WebAssembly encoding without CGO or system libraries.

- `/photo.jpg?quality=90` uses JPEG quality 10/100 for strong compression.
- `/photo.jpg?transform_file_type=webp&quality=10` uses WebP quality 90/100.
- `/photo.jpg?transform_file_type=webp` converts the image without resizing.
- `/photo.png?BGc=white&BG=115&transform_file_type=webp` adds white padding
  to reach 115% of the original width and height, then converts to WebP.

Invalid quality values and empty or unsupported output formats return HTTP 400.
Unsupported image data returns 415. Transform limits (50 MiB input, 50 million
pixels per canvas, 16,384 pixels per side for lossless WebP or 16,383 for
lossy WebP) return 422 when exceeded.
