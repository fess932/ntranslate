package game

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/adler32"
	"io"
	"os"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var xp3Magic = []byte("XP3\r\n \n\x1a\x8bg\x01")

type xp3Segment struct {
	at, size, packed int64
	zip              bool
}

type xp3Entry struct {
	name string
	size int64
	sum  uint32
	segs []xp3Segment
}

var errXp3 = errors.New("damaged or unusual .xp3 archive")

// listXp3 lists the files of a KiriKiri archive.
func listXp3(f io.ReaderAt) ([]xp3Entry, error) {
	head := make([]byte, 19)
	if _, err := f.ReadAt(head, 0); err != nil || !bytes.HasPrefix(head, xp3Magic) {
		return nil, errXp3
	}
	var out []xp3Entry
	at := int64(binary.LittleEndian.Uint64(head[11:]))
	for hops := 0; hops < 8; hops++ {
		b := make([]byte, 17)
		if n, err := f.ReadAt(b, at); err != nil && n < 9 {
			return nil, errXp3
		}
		flag, size := b[0], int64(binary.LittleEndian.Uint64(b[1:]))
		if size < 0 || size > 1<<28 {
			return nil, errXp3
		}
		start := at + 9
		if flag&7 == 1 {
			start = at + 17
		}
		raw := make([]byte, size)
		if _, err := f.ReadAt(raw, start); err != nil && !(size == 0 || err == io.EOF) {
			return nil, errXp3
		}
		if flag&7 == 1 {
			var err error
			if raw, err = unzlib(raw); err != nil {
				return nil, errXp3
			}
		}
		if err := xp3Chunks(raw, func(kind string, body []byte) error {
			if kind != "File" {
				return nil
			}
			e, err := readXp3Entry(body)
			out = append(out, e)
			return err
		}); err != nil {
			return nil, err
		}
		if flag&0x80 == 0 {
			return out, nil
		}
		next := make([]byte, 8)
		if _, err := f.ReadAt(next, start+size); err != nil {
			return nil, errXp3
		}
		at = int64(binary.LittleEndian.Uint64(next))
	}
	return nil, errXp3
}

func xp3Chunks(b []byte, f func(kind string, body []byte) error) error {
	for len(b) >= 12 {
		n := binary.LittleEndian.Uint64(b[4:])
		// The last size may be too large: a tool in use counts one letter twice.
		n = min(n, uint64(len(b)-12))
		if err := f(string(b[:4]), b[12:12+n]); err != nil {
			return err
		}
		b = b[12+n:]
	}
	return nil
}

func readXp3Entry(b []byte) (xp3Entry, error) {
	var e xp3Entry
	le := binary.LittleEndian
	err := xp3Chunks(b, func(kind string, v []byte) error {
		switch kind {
		case "info":
			if len(v) < 22 {
				return errXp3
			}
			e.size = int64(le.Uint64(v[4:]))
			// Some tools count bytes instead of letters.
			e.name, _, _ = strings.Cut(fromUTF16(v[22:min(len(v), 22+2*int(le.Uint16(v[20:])))]), "\x00")
		case "segm":
			for ; len(v) >= 28; v = v[28:] {
				e.segs = append(e.segs, xp3Segment{zip: le.Uint32(v)&7 == 1, at: int64(le.Uint64(v[4:])), size: int64(le.Uint64(v[12:])), packed: int64(le.Uint64(v[20:]))})
			}
		case "adlr":
			if len(v) >= 4 {
				e.sum = le.Uint32(v)
			}
		}
		return nil
	})
	return e, err
}

// readXp3 is a file of an archive. A wrong checksum means that the game hides
// its files with a cipher of its own.
func readXp3(f io.ReaderAt, e xp3Entry) ([]byte, error) {
	var out []byte
	for _, s := range e.segs {
		if s.packed < 0 || s.packed > 1<<28 {
			return nil, errXp3
		}
		b := make([]byte, s.packed)
		if n, err := f.ReadAt(b, s.at); err != nil && n < len(b) {
			return nil, errXp3
		}
		if s.zip {
			var err error
			if b, err = unzlib(b); err != nil {
				return nil, errEncryptedXp3
			}
		}
		out = append(out, b...)
	}
	if e.sum != 0 && adler32.Checksum(out) != e.sum {
		return nil, errEncryptedXp3
	}
	return out, nil
}

var errEncryptedXp3 = errors.New("the files of this KiriKiri game are encrypted")

func unzlib(b []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func dozlib(b []byte) []byte {
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write(b)
	_ = w.Close()
	return z.Bytes()
}

// writeXp3 makes an archive of files, in the order of names.
func writeXp3(files map[string][]byte, names []string) []byte {
	var out, index bytes.Buffer
	le := binary.LittleEndian
	out.Write(xp3Magic)
	out.Write(make([]byte, 8))
	chunk := func(w *bytes.Buffer, kind string, body []byte) {
		w.WriteString(kind)
		_ = binary.Write(w, le, uint64(len(body)))
		w.Write(body)
	}
	for _, name := range names {
		raw := files[name]
		z := dozlib(raw)
		at := out.Len()
		out.Write(z)
		u := utf16.Encode([]rune(name))
		var info, segm, all bytes.Buffer
		_ = binary.Write(&info, le, struct {
			Flags      uint32
			Size, Pack uint64
			Name       uint16
		}{0, uint64(len(raw)), uint64(len(z)), uint16(len(u))})
		_ = binary.Write(&info, le, append(u, 0))
		_ = binary.Write(&segm, le, struct {
			Flags          uint32
			At, Size, Pack uint64
		}{1, uint64(at), uint64(len(raw)), uint64(len(z))})
		chunk(&all, "info", info.Bytes())
		chunk(&all, "segm", segm.Bytes())
		chunk(&all, "adlr", le.AppendUint32(nil, adler32.Checksum(raw)))
		chunk(&index, "File", all.Bytes())
	}
	at := out.Len()
	z := dozlib(index.Bytes())
	out.WriteByte(1)
	_ = binary.Write(&out, le, uint64(len(z)))
	_ = binary.Write(&out, le, uint64(index.Len()))
	out.Write(z)
	b := out.Bytes()
	le.PutUint64(b[len(xp3Magic):], uint64(at))
	return b
}

func fromUTF16(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func toUTF16(s string) []byte {
	b := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return b
}

// kiriText decodes a script: UTF-16, KiriKiri's own two ways to scramble it,
// UTF-8 or Shift-JIS.
func kiriText(b []byte) (string, error) {
	if len(b) >= 5 && b[0] == 0xFE && b[1] == 0xFE {
		mode, body := b[2], append([]byte(nil), b[5:]...)
		if mode == 2 {
			if len(body) < 16 {
				return "", errXp3
			}
			raw, err := unzlib(body[16:])
			return fromUTF16(raw), err
		}
		if mode > 2 {
			return "", fmt.Errorf("unknown way to scramble a script: %d", mode)
		}
		for i := 0; i+1 < len(body); i += 2 {
			c := binary.LittleEndian.Uint16(body[i:])
			if mode == 1 {
				c = c&0xAAAA>>1 | c&0x5555<<1
			} else if c >= 0x20 {
				c ^= (c&0xFE)<<8 ^ 1
			}
			binary.LittleEndian.PutUint16(body[i:], c)
		}
		return fromUTF16(body), nil
	}
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		return fromUTF16(b[2:]), nil
	}
	if s := bytes.TrimPrefix(b, []byte("\xEF\xBB\xBF")); utf8.Valid(s) {
		return string(s), nil
	}
	s, err := shiftJIS.NewDecoder().Bytes(b)
	return string(s), err
}

func readXp3File(name string) ([]xp3Entry, *os.File, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, nil, err
	}
	es, err := listXp3(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	return es, f, nil
}
