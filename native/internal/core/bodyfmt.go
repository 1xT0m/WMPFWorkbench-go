package core

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// bodyKind classifies a payload as text, binary or empty. A payload is text
// when it decodes as UTF-8 without NUL bytes and has few control characters.
func bodyKind(data []byte, mime string) string {
	if len(data) == 0 {
		return "empty"
	}
	lower := strings.ToLower(mime)
	for _, key := range []string{"json", "text/", "xml", "javascript", "x-www-form-urlencoded"} {
		if strings.Contains(lower, key) {
			return "text"
		}
	}
	sample := data
	if len(sample) > 1024 {
		sample = sample[:1024]
	}
	if !utf8.Valid(sample) {
		return "binary"
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return "binary"
	}
	control := 0
	for _, b := range sample {
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			control++
		}
	}
	if len(sample) > 0 && control*100/len(sample) > 5 {
		return "binary"
	}
	return "text"
}

// magicOf names common binary formats from their leading bytes.
func magicOf(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	prefix := func(n int) []byte {
		if len(data) < n {
			return data
		}
		return data[:n]
	}
	switch {
	case bytes.HasPrefix(prefix(8), []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "png"
	case bytes.HasPrefix(prefix(3), []byte{0xff, 0xd8, 0xff}):
		return "jpeg"
	case bytes.HasPrefix(prefix(6), []byte("GIF87a")), bytes.HasPrefix(prefix(6), []byte("GIF89a")):
		return "gif"
	case bytes.HasPrefix(prefix(4), []byte("RIFF")) && len(data) >= 12 && string(data[8:12]) == "WEBP":
		return "webp"
	case bytes.HasPrefix(prefix(2), []byte{0x1f, 0x8b}):
		return "gzip"
	case bytes.HasPrefix(prefix(4), []byte("PK\x03\x04")):
		return "zip"
	case bytes.HasPrefix(prefix(5), []byte("%PDF-")):
		return "pdf"
	case bytes.HasPrefix(prefix(4), []byte("RIFF")) && len(data) >= 12 && string(data[8:12]) == "WAVE":
		return "wav"
	case len(data) >= 8 && string(data[4:8]) == "ftyp":
		return "mp4"
	case bytes.HasPrefix(prefix(4), []byte{0x7f, 'E', 'L', 'F'}):
		return "elf"
	// Protobuf has no fixed magic; a leading field tag with length-delimited
	// type is a weak but useful hint.
	case len(data) > 2 && data[0] == 0x0a && int(data[1]) > 0:
		return "protobuf?"
	}
	return ""
}

// hexLines renders data as "offset  16-byte hex  |ascii|" rows.
func hexLines(data []byte, base int) []string {
	out := make([]string, 0, (len(data)+15)/16)
	for i := 0; i < len(data); i += 16 {
		end := i + 16
		if end > len(data) {
			end = len(data)
		}
		chunk := data[i:end]
		var ascii strings.Builder
		for _, b := range chunk {
			if b >= 0x20 && b < 0x7f {
				ascii.WriteByte(b)
			} else {
				ascii.WriteByte('.')
			}
		}
		out = append(out, fmt.Sprintf("%08x  %-47s  |%s|", base+i, hex.EncodeToString(chunk), ascii.String()))
	}
	return out
}

// previewBody returns head/tail hex rows for binary and a text snippet for text.
func previewBody(data []byte, mime string, kind string, head, tail int) map[string]any {
	out := map[string]any{}
	if len(data) == 0 {
		out["kind"] = "empty"
		out["size"] = 0
		return out
	}
	out["kind"] = kind
	out["size"] = len(data)
	if magic := magicOf(data); magic != "" {
		out["magic"] = magic
	}
	if kind == "text" {
		limit := 2000
		if len(data) < limit {
			limit = len(data)
		}
		out["text"] = string(data[:limit])
		if limit < len(data) {
			out["has_more"] = true
		}
		return out
	}
	if len(data) <= head+tail {
		out["hex"] = hexLines(data, 0)
		return out
	}
	out["head_hex"] = hexLines(data[:head], 0)
	out["tail_hex"] = hexLines(data[len(data)-tail:], len(data)-tail)
	out["has_more"] = true
	return out
}

// sliceByBytes returns a byte window plus whether more data exists.
func sliceByBytes(data []byte, offset, length int) ([]byte, bool) {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(data) {
		return nil, false
	}
	end := offset + length
	if end > len(data) {
		end = len(data)
	}
	return data[offset:end], end < len(data)
}

// sliceByLines returns a 1-based inclusive line range. pretty reformats JSON
// first so an agent can page through indented output.
func sliceByLines(data []byte, start, end int, pretty bool) (string, bool, error) {
	text := string(data)
	if pretty {
		var buf bytes.Buffer
		if err := json.Indent(&buf, data, "", "  "); err == nil {
			text = buf.String()
		}
	}
	lines := strings.Split(text, "\n")
	if start < 1 {
		start = 1
	}
	if end < start {
		end = start
	}
	if start > len(lines) {
		return "", false, nil
	}
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[start-1:end], "\n"), end < len(lines), nil
}
