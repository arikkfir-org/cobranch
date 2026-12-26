package code

import (
	"path"
	"strings"
)

// The media types of bytes that are no image.
const (
	MediaText   = "text/plain"
	MediaBinary = "application/octet-stream"
)

// imageTypes are the media types of the images bytes are served as, by their file's extension.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".bmp": "image/bmp", ".ico": "image/x-icon", ".svg": "image/svg+xml",
}

// MediaTypeOf is the media type a file is served as, whether a repository's or an artifact's: an image's by its name's
// extension, and otherwise MediaText when its first bytes, content, are text as Binary judges them, or MediaBinary.
// truncated is whether the file goes on past content.
func MediaTypeOf(name string, content []byte, truncated bool) string {
	if mediaType, ok := imageTypes[strings.ToLower(path.Ext(name))]; ok {
		return mediaType
	}
	if Binary(content, truncated) {
		return MediaBinary
	}
	return MediaText
}

// MediaProbe is how many of a file's first bytes MediaTypeOf judges it by.
const MediaProbe = binaryProbe
