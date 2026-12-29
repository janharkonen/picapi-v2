# picapi-v2

`api/main.go` maps each GET path to a key in an S3-compatible bucket. It
validates transform parameters before fetching the object. With no canvas or
format change, it streams the original bytes and storage headers. The API
does not cache results or write changes back to the bucket.

## Image transforms

`api/background.go` decodes JPEG, PNG, GIF (first frame), or WebP in memory,
applies JPEG EXIF orientation, then crops or pads the canvas in `BG*` query
order. `BGc` sets the fill color for subsequent operations.

`transform_file_type=webp` selects lossless WebP output (`image/webp`) after
all canvas operations, regardless of parameter order. The pure Go `nativewebp`
encoder works with the container's CGO-disabled build. Without this parameter,
canvas changes produce JPEG for JPEG sources and PNG for everything else.

- `/photo.jpg?transform_file_type=webp` converts the image without resizing.
- `/photo.png?BGc=white&BG=115&transform_file_type=webp` adds white padding
  to reach 115% of the original width and height, then converts to WebP.

Empty or unsupported output formats return HTTP 400. Unsupported image data
returns 415. Transform limits (50 MiB input, 50 million pixels per canvas,
16,384 pixels per side for WebP output) return 422 when exceeded.
