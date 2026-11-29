package gittrack

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git's own index checksum, not a security use
	"crypto/sha256"
	"encoding/binary"
)

// The index file format is git's Documentation/gitformat-index.txt: a
// 12-byte header ("DIRC", a version, an entry count), the entries sorted by
// path, optional extensions, and a trailing checksum of everything before it
// in the repository's hash (SHA-1, 20 bytes, or SHA-256, 32 bytes). The
// index does not say which hash it uses, so the checksum decides: a trailer
// that is SHA-1 or SHA-256 of the rest gives the hash size. A trailer of
// zeros is what index.skipHash writes; then the entries are read with each
// size, and only an index that parses with exactly one of them is read.

const (
	sha1Size   = 20
	sha256Size = 32
	headerSize = 12
	// entryStatSize is the ten 32-bit fields before an entry's object name.
	entryStatSize = 40
)

// scan is what reading the index found: whether a path matched, or the
// reason it cannot tell.
type scan struct {
	tracked bool
	reason  Reason
}

// readIndex reads an index's bytes and reports whether any entry's path is
// want, ignoring ASCII case.
func readIndex(data []byte, want string) scan {
	if len(data) < headerSize || !bytes.Equal(data[:4], []byte("DIRC")) {
		return scan{reason: ReasonCorrupt}
	}
	version := binary.BigEndian.Uint32(data[4:8])
	if version < 2 || version > 4 {
		return scan{reason: ReasonUnsupportedVersion}
	}
	if size, ok := checksumSize(data); ok {
		result, parsed := parseEntries(data, version, size, want)
		if !parsed {
			return scan{reason: ReasonCorrupt}
		}
		return result
	}
	if !zeroTrailer(data, sha1Size) {
		return scan{reason: ReasonChecksumMismatch}
	}
	// index.skipHash: no checksum, so the hash size is whichever one the
	// entries and extensions fit exactly.
	short, shortParsed := parseEntries(data, version, sha1Size, want)
	long, longParsed := scan{}, false
	if zeroTrailer(data, sha256Size) {
		long, longParsed = parseEntries(data, version, sha256Size, want)
	}
	switch {
	case shortParsed && !longParsed:
		return short
	case longParsed && !shortParsed:
		return long
	case shortParsed && longParsed && short == long:
		return short
	}
	return scan{reason: ReasonCorrupt}
}

// checksumSize is the hash size whose checksum of the rest of data is its
// trailer.
func checksumSize(data []byte) (int, bool) {
	if len(data) >= headerSize+sha1Size {
		body, trailer := data[:len(data)-sha1Size], data[len(data)-sha1Size:]
		sum := sha1.Sum(body) //nolint:gosec // git's index checksum
		if bytes.Equal(sum[:], trailer) {
			return sha1Size, true
		}
	}
	if len(data) >= headerSize+sha256Size {
		body, trailer := data[:len(data)-sha256Size], data[len(data)-sha256Size:]
		sum := sha256.Sum256(body)
		if bytes.Equal(sum[:], trailer) {
			return sha256Size, true
		}
	}
	return 0, false
}

func zeroTrailer(data []byte, size int) bool {
	if len(data) < headerSize+size {
		return false
	}
	for _, b := range data[len(data)-size:] {
		if b != 0 {
			return false
		}
	}
	return true
}

// parseEntries walks every entry and extension of an index whose object
// names and trailer are hashSize bytes. It answers false for anything that
// does not fit the format exactly; a split or sparse index, or a required
// extension it does not know, parses but answers that reason.
func parseEntries(data []byte, version uint32, hashSize int, want string) (scan, bool) {
	end := len(data) - hashSize
	count := uint64(binary.BigEndian.Uint32(data[8:12]))
	// Every entry is at least its fixed part and a one-byte name with its
	// terminator, so a count the file cannot hold is refused before the walk.
	if count > uint64(end-headerSize)/uint64(entryStatSize+hashSize+4) {
		return scan{}, false
	}
	pos := headerSize
	var name []byte
	tracked, unnamed := false, false
	for i := uint64(0); i < count; i++ {
		fixed := entryStatSize + hashSize + 2
		if pos+fixed > end {
			return scan{}, false
		}
		flags := binary.BigEndian.Uint16(data[pos+entryStatSize+hashSize:])
		length := int(flags & 0x0fff)
		header := fixed
		if flags&0x4000 != 0 {
			if version < 3 {
				return scan{}, false
			}
			header += 2
			if pos+header > end {
				return scan{}, false
			}
		}
		if version == 4 {
			strip, next, ok := varint(data, pos+header, end)
			if !ok || strip > uint64(len(name)) {
				return scan{}, false
			}
			terminator := bytes.IndexByte(data[next:end], 0)
			if terminator < 0 {
				return scan{}, false
			}
			name = append(name[:len(name)-int(strip)], data[next:next+terminator]...)
			pos = next + terminator + 1
		} else {
			start := pos + header
			terminator := bytes.IndexByte(data[start:end], 0)
			if terminator < 0 {
				return scan{}, false
			}
			name = append(name[:0], data[start:start+terminator]...)
			size := (header + terminator + 8) &^ 7
			if pos+size > end {
				return scan{}, false
			}
			for _, b := range data[start+terminator : pos+size] {
				if b != 0 {
					return scan{}, false
				}
			}
			pos += size
		}
		if (length < 0x0fff && len(name) != length) || (length == 0x0fff && len(name) < 0x0fff) {
			return scan{}, false
		}
		// Only a split index has entries with no name (one that replaces an
		// entry of the shared index), so one is corrupt unless the link
		// extension follows.
		if len(name) == 0 {
			unnamed = true
		}
		if equalFoldASCII(name, want) {
			tracked = true
		}
	}
	reason := Reason("")
	for pos < end {
		if pos+8 > end {
			return scan{}, false
		}
		signature := data[pos : pos+4]
		size := uint64(binary.BigEndian.Uint32(data[pos+4 : pos+8]))
		if size > uint64(end-pos-8) {
			return scan{}, false
		}
		switch {
		case string(signature) == "link":
			if reason == "" {
				reason = ReasonSplitIndex
			}
		case string(signature) == "sdir":
			if reason == "" {
				reason = ReasonSparseIndex
			}
		case signature[0] >= 'A' && signature[0] <= 'Z':
			// An optional extension (a cache, a resolve-undo record, an
			// offset table): nothing in it changes which paths are entries.
		default:
			if reason == "" {
				reason = ReasonUnknownExtension
			}
		}
		pos += 8 + int(size)
	}
	if reason == ReasonSplitIndex {
		return scan{reason: reason}, true
	}
	if unnamed {
		return scan{}, false
	}
	if reason != "" {
		return scan{reason: reason}, true
	}
	return scan{tracked: tracked}, true
}

// varint decodes git's offset varint (varint.c) at pos: seven bits a byte,
// most significant group first, adding one before each shift.
func varint(data []byte, pos, end int) (uint64, int, bool) {
	if pos >= end {
		return 0, pos, false
	}
	c := data[pos]
	pos++
	value := uint64(c & 0x7f)
	for c&0x80 != 0 {
		if pos >= end || value > 1<<40 {
			return 0, pos, false
		}
		c = data[pos]
		pos++
		value = ((value + 1) << 7) | uint64(c&0x7f)
	}
	return value, pos, true
}

// equalFoldASCII reports whether name and want are the same ignoring the
// case of ASCII letters only.
func equalFoldASCII(name []byte, want string) bool {
	if len(name) != len(want) {
		return false
	}
	for i := range name {
		a, b := name[i], want[i]
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}
