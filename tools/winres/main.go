// winres writes rsrc_windows_amd64.syso: the floppy icon (icon.ico) and the
// file details Windows shows in the .exe's Properties (CGSC Indexer, the
// version, Chris Kewl). Go links any .syso in the package into the Windows
// build. Run from the repository's top folder:
//
//	go run ./tools/winres
//
// The release workflow runs it before building, so the version is never stale.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"unicode/utf16"
)

func main() {
	src, err := os.ReadFile("main.go")
	check(err)
	m := regexp.MustCompile(`(?m)^const Version = "([^"]+)"`).FindSubmatch(src)
	if m == nil {
		check(fmt.Errorf("no Version in main.go"))
	}
	version := string(m[1])
	ico, err := os.ReadFile("icon.ico")
	check(err)
	syso := build(version, ico)
	check(os.WriteFile("rsrc_windows_amd64.syso", syso, 0644))
	fmt.Printf("rsrc_windows_amd64.syso: version %s, %d bytes\n", version, len(syso))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

// numbers turns "1.0R1" into 1.0.0.1 and "1.2.3" into 1.2.3.0: the four
// numbers Windows keeps beside the version text.
func numbers(v string) [4]uint16 {
	var n [4]uint16
	parts := regexp.MustCompile(`\d+`).FindAllString(v, -1)
	r := regexp.MustCompile(`(?i)(r|rc)(\d+)$`).FindStringSubmatch(v)
	i := 0
	for _, p := range parts {
		if i >= 3 {
			break
		}
		x, _ := strconv.Atoi(p)
		n[i] = uint16(x)
		i++
	}
	if r != nil { // a release candidate's number goes last
		x, _ := strconv.Atoi(r[2])
		if i > 0 && n[i-1] == uint16(x) {
			n[i-1] = 0
		}
		n[3] = uint16(x)
	}
	return n
}

// ---------------------------------------------------------------- resources

type res struct {
	typ, id uint32
	data    []byte
}

func build(version string, ico []byte) []byte {
	var rs []res
	// RT_ICON (3) for each picture, RT_GROUP_ICON (14) listing them
	count := int(binary.LittleEndian.Uint16(ico[4:]))
	var grp bytes.Buffer
	binary.Write(&grp, binary.LittleEndian, []uint16{0, 1, uint16(count)})
	for i := 0; i < count; i++ {
		e := ico[6+16*i : 22+16*i]
		size := binary.LittleEndian.Uint32(e[8:])
		off := binary.LittleEndian.Uint32(e[12:])
		bits := binary.LittleEndian.Uint16(e[6:])
		rs = append(rs, res{3, uint32(i + 1), ico[off : off+size]})
		grp.Write(e[:4])                                   // width, height, colors, reserved
		binary.Write(&grp, binary.LittleEndian, uint16(1)) // planes
		binary.Write(&grp, binary.LittleEndian, bits)
		binary.Write(&grp, binary.LittleEndian, size)
		binary.Write(&grp, binary.LittleEndian, uint16(i+1))
	}
	rs = append(rs, res{14, 1, grp.Bytes()})
	rs = append(rs, res{16, 1, versionInfo(version)})
	return coff(rs)
}

// coff lays the resources out as a .rsrc section in a COFF object: the
// type / name / language directories, the data entries (whose addresses the
// linker fixes up), then the data.
func coff(rs []res) []byte {
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].typ != rs[j].typ {
			return rs[i].typ < rs[j].typ
		}
		return rs[i].id < rs[j].id
	})
	var types []uint32
	byType := map[uint32][]res{}
	for _, r := range rs {
		if len(byType[r.typ]) == 0 {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], r)
	}
	// sizes: a directory is 16 bytes plus 8 per entry
	dirSize := func(n int) int { return 16 + 8*n }
	off := dirSize(len(types))
	typeDirOff := map[uint32]int{}
	for _, t := range types {
		typeDirOff[t] = off
		off += dirSize(len(byType[t]))
	}
	langDirOff := make([]int, len(rs))
	for i := range rs {
		langDirOff[i] = off
		off += dirSize(1)
	}
	entryOff := make([]int, len(rs))
	for i := range rs {
		entryOff[i] = off
		off += 16
	}
	dataOff := make([]int, len(rs))
	for i, r := range rs {
		off = (off + 7) &^ 7
		dataOff[i] = off
		off += len(r.data)
	}
	sec := make([]byte, (off+3)&^3)
	le := binary.LittleEndian
	putDir := func(at, n int) { le.PutUint16(sec[at+14:], uint16(n)) } // all ID entries
	putEntry := func(at int, id uint32, target int, dir bool) {
		le.PutUint32(sec[at:], id)
		t := uint32(target)
		if dir {
			t |= 0x80000000
		}
		le.PutUint32(sec[at+4:], t)
	}
	putDir(0, len(types))
	idx := 0
	for ti, t := range types {
		putEntry(16+8*ti, t, typeDirOff[t], true)
		putDir(typeDirOff[t], len(byType[t]))
		for ni, r := range byType[t] {
			putEntry(typeDirOff[t]+16+8*ni, r.id, langDirOff[idx], true)
			idx++
		}
	}
	var relocs []uint32
	for i, r := range rs {
		putDir(langDirOff[i], 1)
		putEntry(langDirOff[i]+16, 0x0409, entryOff[i], false) // English (US)
		le.PutUint32(sec[entryOff[i]:], uint32(dataOff[i]))    // + the section's address, by the linker
		le.PutUint32(sec[entryOff[i]+4:], uint32(len(r.data)))
		relocs = append(relocs, uint32(entryOff[i]))
		copy(sec[dataOff[i]:], r.data)
	}

	var b bytes.Buffer
	const hdr, shdr = 20, 40
	rawPtr := hdr + shdr
	relPtr := rawPtr + len(sec)
	symPtr := relPtr + 10*len(relocs)
	w := func(v any) { binary.Write(&b, le, v) }
	// file header
	w(uint16(0x8664)) // AMD64
	w(uint16(1))      // sections
	w(uint32(0))      // time stamp
	w(uint32(symPtr))
	w(uint32(1)) // symbols
	w(uint16(0)) // optional header
	w(uint16(0)) // characteristics
	// section header
	b.WriteString(".rsrc\x00\x00\x00")
	w(uint32(0)) // virtual size
	w(uint32(0)) // virtual address
	w(uint32(len(sec)))
	w(uint32(rawPtr))
	w(uint32(relPtr))
	w(uint32(0)) // line numbers
	w(uint16(len(relocs)))
	w(uint16(0))
	w(uint32(0x40000040)) // initialized data, readable
	b.Write(sec)
	for _, r := range relocs {
		w(r)         // where
		w(uint32(0)) // symbol 0: the section
		w(uint16(3)) // IMAGE_REL_AMD64_ADDR32NB: an address relative to the image
	}
	// symbol table: the section's own symbol
	b.WriteString(".rsrc\x00\x00\x00")
	w(uint32(0)) // value
	w(uint16(1)) // section number
	w(uint16(0)) // type
	w(uint8(3))  // static
	w(uint8(0))  // aux symbols
	w(uint32(4)) // empty string table
	return b.Bytes()
}

// ---------------------------------------------------------------- version

// versionInfo builds VS_VERSIONINFO: the numbers, and the strings Explorer
// shows under Properties > Details.
func versionInfo(version string) []byte {
	n := numbers(version)
	ms := uint32(n[0])<<16 | uint32(n[1])
	ls := uint32(n[2])<<16 | uint32(n[3])
	var fixed bytes.Buffer
	flags := uint32(0)
	if regexp.MustCompile(`(?i)r\d+$|rc\d*$`).MatchString(version) {
		flags = 0x2 // VS_FF_PRERELEASE
	}
	binary.Write(&fixed, binary.LittleEndian, []uint32{
		0xFEEF04BD, 0x00010000, ms, ls, ms, ls, 0x3F, flags,
		0x00040004, // VOS_NT_WINDOWS32
		0x1,        // VFT_APP
		0, 0, 0,
	})
	strs := [][2]string{
		{"CompanyName", "Chris Kewl"},
		{"FileDescription", "CGSC Indexer"},
		{"FileVersion", version},
		{"InternalName", "cgsc-indexer"},
		{"LegalCopyright", "Copyright (C) 2026 Chris Kewl. GNU GPL v3."},
		{"OriginalFilename", "cgsc-indexer.exe"},
		{"ProductName", "CGSC Indexer"},
		{"ProductVersion", version},
		{"Comments", "Catalogs the Compute!'s Gazette SID Collection. https://chriskewl.com"},
	}
	var strings [][]byte
	for _, s := range strs {
		v := wstr(s[1])
		strings = append(strings, block(s[0], 1, v, uint16(len(v)/2), nil))
	}
	table := block("040904B0", 1, nil, 0, strings)
	sfi := block("StringFileInfo", 1, nil, 0, [][]byte{table})
	tr := make([]byte, 4)
	binary.LittleEndian.PutUint32(tr, 0x04B00409) // English (US), Unicode
	vfi := block("VarFileInfo", 1, nil, 0, [][]byte{block("Translation", 0, tr, 4, nil)})
	return block("VS_VERSION_INFO", 0, fixed.Bytes(), uint16(fixed.Len()), [][]byte{sfi, vfi})
}

// wstr is a string as UTF-16 with its closing zero.
func wstr(s string) []byte {
	u := append(utf16.Encode([]rune(s)), 0)
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return b
}

// block is one version-info node: length, value length, type (1 = text),
// key, padding to 4 bytes, value, padding, children.
func block(key string, typ uint16, value []byte, valueLen uint16, children [][]byte) []byte {
	var b bytes.Buffer
	b.Write([]byte{0, 0})
	binary.Write(&b, binary.LittleEndian, valueLen)
	binary.Write(&b, binary.LittleEndian, typ)
	b.Write(wstr(key))
	pad4(&b)
	b.Write(value)
	for _, c := range children {
		pad4(&b)
		b.Write(c)
	}
	out := b.Bytes()
	binary.LittleEndian.PutUint16(out, uint16(len(out)))
	return out
}

func pad4(b *bytes.Buffer) {
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
}
