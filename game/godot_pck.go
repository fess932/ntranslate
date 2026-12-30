package game

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// errEncrypted means the list of files in a Godot game is encrypted.
var errEncrypted = errors.New("the files of this Godot game are encrypted")

type pckEntry struct {
	at, size int64
	secret   bool
}

// pck is the archive of a Godot 4 game, in a file of its own or at the end of
// the program.
type pck struct {
	file  *os.File
	files map[string]pckEntry
	names []string
	major uint32
}

// openPck returns nil when the file holds no archive.
func openPck(name string) (*pck, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	p, err := readPck(f)
	if p == nil || err != nil {
		_ = f.Close()
		return nil, err
	}
	return p, nil
}

func readPck(f *os.File) (*pck, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	base := int64(0)
	head := make([]byte, 4)
	if _, err := f.ReadAt(head, 0); err != nil {
		return nil, nil
	}
	if string(head) != "GDPC" {
		tail := make([]byte, 12)
		if _, err := f.ReadAt(tail, st.Size()-12); err != nil || string(tail[8:]) != "GDPC" {
			return nil, nil
		}
		base = st.Size() - 12 - int64(binary.LittleEndian.Uint64(tail))
		if base < 0 {
			return nil, nil
		}
		if _, err := f.ReadAt(head, base); err != nil || string(head) != "GDPC" {
			return nil, nil
		}
	}
	r := io.NewSectionReader(f, base+4, st.Size()-base-4)
	var h struct{ Format, Major, Minor, Patch uint32 }
	if err := binary.Read(r, binary.LittleEndian, &h); err != nil {
		return nil, err
	}
	p := &pck{file: f, files: map[string]pckEntry{}, major: h.Major}
	if h.Format < 2 || h.Format > 4 {
		return nil, fmt.Errorf("godot: archive of version %d (Godot %d) is not supported", h.Format, h.Major)
	}
	var more struct {
		Flags uint32
		Files int64
	}
	if err := binary.Read(r, binary.LittleEndian, &more); err != nil {
		return nil, err
	}
	files := more.Files
	if more.Flags&2 != 0 || h.Format >= 3 {
		files += base
	}
	if h.Format >= 3 {
		var dir int64
		if err := binary.Read(r, binary.LittleEndian, &dir); err != nil {
			return nil, err
		}
		if _, err := r.Seek(dir-4, io.SeekStart); err != nil {
			return nil, err
		}
	} else if _, err := r.Seek(64, io.SeekCurrent); err != nil {
		return nil, err
	}
	if more.Flags&1 != 0 {
		return nil, errEncrypted
	}
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return nil, err
	}
	for range n {
		var l uint32
		if err := binary.Read(r, binary.LittleEndian, &l); err != nil {
			return nil, err
		}
		if l > 4096 {
			return nil, errors.New("godot: the list of files is damaged")
		}
		name := make([]byte, l)
		if _, err := io.ReadFull(r, name); err != nil {
			return nil, err
		}
		var e struct {
			At, Size int64
			MD5      [16]byte
			Flags    uint32
		}
		if err := binary.Read(r, binary.LittleEndian, &e); err != nil {
			return nil, err
		}
		s := strings.TrimPrefix(strings.TrimRight(string(name), "\x00"), "res://")
		if e.Flags&2 != 0 {
			continue // removed by a patch
		}
		p.names = append(p.names, s)
		p.files[s] = pckEntry{files + e.At, e.Size, e.Flags&1 != 0}
	}
	return p, nil
}

func (p *pck) read(name string) ([]byte, error) {
	e, ok := p.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	if e.secret {
		return nil, errEncrypted
	}
	b := make([]byte, e.size)
	_, err := p.file.ReadAt(b, e.at)
	return b, err
}

// writePck makes an archive the game loads over its own files.
func writePck(files map[string][]byte, names []string) []byte {
	var list, body bytes.Buffer
	put := func(b *bytes.Buffer, v any) { _ = binary.Write(b, binary.LittleEndian, v) }
	for _, n := range names {
		full := "res://" + path.Clean(n)
		padded := (len(full) + 4) / 4 * 4
		put(&list, uint32(padded))
		list.WriteString(full + strings.Repeat("\x00", padded-len(full)))
		put(&list, uint64(body.Len()))
		put(&list, uint64(len(files[n])))
		list.Write(make([]byte, 16+4))
		body.Write(files[n])
		body.Write(make([]byte, (16-body.Len()%16)%16))
	}
	const head = 4 + 4*4 + 4 + 8 + 64 + 4
	base := (head + list.Len() + 15) / 16 * 16
	var out bytes.Buffer
	out.WriteString("GDPC")
	put(&out, []uint32{2, 4, 0, 0, 0})
	put(&out, uint64(base))
	out.Write(make([]byte, 64))
	put(&out, uint32(len(names)))
	out.Write(list.Bytes())
	out.Write(make([]byte, base-out.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}
