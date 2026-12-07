package main

// Go port of SIDAmp's clean-room Sidplayer engine, from the Android edition
// (sidamp-android: engine/MusDisassembler.kt and engine/SidplayerEngine.kt,
// themselves 1:1 ports of sidamp-cbm's engine/musdis.py and engine/model.py).
// Produces the 25 SID register values per player call for one 3-voice SID.
// by Chris Kewl - GPLv3, like the rest of SIDAmp.

import "math"

// ---------------------------------------------------------------- disassembler

type musEvent struct {
	isNote                  bool
	durCode, acc, oct, note int
	dot, tie, trip          bool
	mnem                    string
	value                   int
	str                     string
}

var (
	cmd01 = map[int]string{0x0: "DCY", 0x2: "CAL", 0x6: "DEF", 0x8: "RLS", 0xA: "RES", 0xE: "VOL"}
	cmd6  = [16]string{"TEM", "UTL", "PNT", "HED", "FLG", "P-S", "F-S", "VDP",
		"VRT", "AUT", "TPS", "AUX", "C6?", "D6?", "E6?", "F6?"}
	flagCmds = map[int]string{0x1: "FLT", 0x2: "RNG", 0x3: "SNC", 0x4: "F-X", 0x5: "3-O"}
	waveNames = [8]string{"NOI", "TRI", "SAW", "T+S", "PUL", "P+T", "P+S", "ALL"}
	fmodeNames = [8]string{"OFF", "LP", "BP", "L+B", "HP", "H+L", "H+B", "ALL"}
)

func signed8(v int) int {
	if v&0x80 != 0 {
		return v - 256
	}
	return v
}

func splitMus(d []byte) [3][]byte {
	hlt := []byte{0x01, 0x4F}
	if len(d) < 8 {
		return [3][]byte{hlt, hlt, hlt}
	}
	var out [3][]byte
	p := 8
	for i := 0; i < 3; i++ {
		ln := int(d[2+i*2]) | int(d[3+i*2])<<8
		end := p + ln
		if end > len(d) {
			end = len(d)
		}
		out[i] = d[p:end]
		p = end
	}
	return out
}

func decodeEvent(a, b int) musEvent {
	if a&3 == 0 {
		return musEvent{isNote: true, durCode: (a >> 2) & 7, dot: a&0x20 != 0, tie: a&0x40 != 0, trip: a&0x80 != 0,
			acc: (b >> 6) & 3, oct: 7 - ((b >> 3) & 7), note: b & 7}
	}
	if a == 1 {
		lo := b & 15
		if lo&7 == 4 {
			m := "ATK"
			if b&0x80 != 0 {
				m = "SUS"
			}
			return musEvent{mnem: m, value: (((b >> 4) & 7) << 1) | ((b >> 3) & 1)}
		}
		if m, ok := cmd01[lo]; ok {
			return musEvent{mnem: m, value: b >> 4}
		}
		if lo == 7 {
			if b&0x10 != 0 {
				return musEvent{mnem: "F-M", str: fmodeNames[(b>>5)&7]}
			}
			return musEvent{mnem: "WAV", str: waveNames[(b>>5)&7]}
		}
		if lo == 3 || lo == 0xB {
			if b>>4 == 0 {
				v := 1
				if lo != 3 {
					v = -1
				}
				return musEvent{mnem: "BMP", value: v}
			}
			v := 0
			if lo == 0xB {
				v = 1
			}
			name, ok := flagCmds[b>>4]
			if !ok {
				name = "FL?"
			}
			return musEvent{mnem: name, value: v}
		}
		switch b {
		case 0x0F:
			return musEvent{mnem: "TAL"}
		case 0x2F:
			return musEvent{mnem: "END"}
		case 0x4F:
			return musEvent{mnem: "HLT"}
		}
		return musEvent{mnem: "?01", value: b}
	}
	if a&3 == 3 {
		return musEvent{mnem: "POR", value: ((a >> 2) << 8) | b}
	}
	lo := a & 15
	switch lo {
	case 2:
		return musEvent{mnem: "P-W", value: ((a >> 4) << 8) | b}
	case 6:
		m := cmd6[(a>>4)&15]
		switch m {
		case "P-S", "F-S", "AUT":
			return musEvent{mnem: m, value: signed8(b)}
		case "TPS":
			semis, octs := b>>4, (b>>1)&7
			if b&1 == 0 {
				return musEvent{mnem: m, value: 12*(7-octs) + semis}
			}
			return musEvent{mnem: m, value: -(12*octs + 11 - semis)}
		}
		return musEvent{mnem: m, value: b}
	case 0xA:
		d := ((a >> 5) << 8) | b
		if a&0x10 != 0 {
			d -= 2048
		}
		return musEvent{mnem: "DTN", value: d}
	case 0xE:
		if a&0x10 == 0 {
			return musEvent{mnem: "F-C", value: ((a >> 5) << 8) | b}
		}
		if a&0x20 == 0 {
			return musEvent{mnem: "MEA", value: ((a >> 6) << 8) | b}
		}
		return musEvent{mnem: "JIF", value: signed8(b)*4 + (a >> 6)}
	}
	return musEvent{mnem: "?", value: b}
}

// ---------------------------------------------------------------- engine

var (
	semiTab = [8]int{0, 0, 2, 4, 5, 7, 9, 11}
	accTab  = [4]int{2, 1, 0, -1}
	b7Tab   = [12]int{34334, 36376, 38539, 40830, 43258, 45830, 48556, 51443, 54502, 57743, 61176, 64814}
	freqTab [96]int
	waveMap = map[string]int{"NOI": 0x80, "TRI": 0x10, "SAW": 0x20, "T+S": 0x30, "PUL": 0x40, "P+T": 0x50, "P+S": 0x60, "ALL": 0x70}
)

func init() {
	var b6 [12]int
	for i := 0; i < 12; i++ {
		b6[i] = int(math.Floor(440.0 * math.Pow(2, float64(72+i-57)/12.0) * float64(1<<24) / 1022727.0))
	}
	for n := 0; n < 96; n++ {
		if n/12 == 7 {
			freqTab[n] = b7Tab[n%12]
		} else {
			freqTab[n] = b6[n%12] >> uint(6-n/12)
		}
	}
}

type callFrame struct {
	isDef bool
	data  []byte
	pc    int
}

type phraseRef struct {
	data []byte
	pc   int
}

type voiceState struct {
	index                                           int
	data, rootData                                  []byte
	pc, lastMusicalRootPc, dur, age, gate           int
	tie, tieIn, rest, halt, gliding, pDown, hold1   bool
	wave, atk, dcy, sus, rls, pw, pwBase, pnt, hld  int
	tps, dtn, vdp, vph, vdir, vlat, vrt, voff, ps   int
	por, freq, target, base, activeSemitone         int
	flt, rng, snc                                   int
	repPc, repCount                                 int
	hasRep                                          bool
	calls                                           []callFrame
	outFreq, outPw, outCtrl, outAd, outSr           int
}

func newVoice(i int, d []byte) *voiceState {
	v := &voiceState{index: i, data: d, rootData: d, wave: 0x40, atk: 2, sus: 15, rls: 5, pw: 2048, pwBase: 2048,
		pnt: 4, vdir: 1, vrt: 1, activeSemitone: -1, outPw: 2048, outCtrl: 0x40, outAd: 0x20, outSr: 0xF5}
	// gscan: the offset just after the last real note or CAL in the voice
	for p := 0; p+1 < len(d); {
		a, b := int(d[p]), int(d[p+1])
		p += 2
		if a&3 == 0 {
			if a&0x1C == 0 || b&7 != 0 {
				v.lastMusicalRootPc = p
			}
		} else if a == 1 {
			if b == 0x4F {
				break
			}
			if b&15 == 2 {
				v.lastMusicalRootPc = p
			}
		}
	}
	return v
}

type sidEngine struct {
	voices                          [3]*voiceState
	tem, utl, vol, fc, res, fmode   int
	fx, v3off, fs, fsOwner, fcv     int
	fsActive                        bool
	aut, autVoice, flagValue        int
	flagCount, jif                  int
	phrases                         map[int]phraseRef
	regs                            [25]int
}

func newEngine(mus []byte) *sidEngine {
	e := &sidEngine{tem: 144, utl: 12, vol: 8, fx: 1, fsOwner: -1, autVoice: -1, phrases: map[int]phraseRef{}}
	sp := splitMus(mus)
	for i := 0; i < 3; i++ {
		e.voices[i] = newVoice(i, sp[i])
	}
	return e
}

func (e *sidEngine) halted() bool {
	for _, v := range e.voices {
		if !v.halt {
			return false
		}
	}
	return true
}

func sameSlice(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// pastLastNote matches SIDAmp's gcheck: every voice halted or resting after its last note.
func (e *sidEngine) pastLastNote() bool {
	for _, v := range e.voices {
		if !(v.halt || (sameSlice(v.data, v.rootData) && !v.hasRep && len(v.calls) == 0 && v.rest && v.pc >= v.lastMusicalRootPc)) {
			return false
		}
	}
	return true
}

func (e *sidEngine) duration(a int) int {
	d := (a >> 2) & 7
	var j int
	if d <= 1 {
		j = e.utl
	} else {
		j = e.tem >> uint(d-2)
	}
	switch {
	case a&0xA0 == 0xA0:
		j = j + j/2 + j/4
	case a&0x20 != 0:
		j = j + j/2
	case a&0x80 != 0:
		j = j * 2 / 3
	}
	if j == 0 {
		return 256
	}
	return j
}

func clampNote(n int) int {
	if n < 0 {
		return 0
	}
	if n > 95 {
		return 95
	}
	return n
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func (e *sidEngine) fetch(v *voiceState) {
	for safety := 0; safety < 512; safety++ {
		if v.pc+1 >= len(v.data) {
			v.halt, v.gate, v.activeSemitone = true, 0, -1
			return
		}
		a, b := int(v.data[v.pc]), int(v.data[v.pc+1])
		v.pc += 2
		ev := decodeEvent(a, b)
		if ev.isNote {
			if ev.durCode == 0 {
				n := clampNote(ev.oct*12 + semiTab[ev.note] + accTab[ev.acc] + v.tps)
				f := (freqTab[n] + v.dtn) & 0xFFFF
				v.base, v.target, v.freq = f, f, f
				v.gate, v.rest, v.activeSemitone = 1, false, n
				continue
			}
			tiePrev := v.tie
			v.tieIn = tiePrev
			v.tie = ev.tie
			v.dur = e.duration(a)
			v.age = 0
			if ev.note == 0 {
				v.rest, v.gate, v.activeSemitone = true, 0, -1
				if v.base != v.target {
					v.base, v.freq = v.target, v.target
				}
			} else {
				v.rest = false
				n := ev.oct*12 + semiTab[ev.note] + accTab[ev.acc] + v.tps
				for n > 95 {
					n -= 12
				}
				for n < 0 {
					n += 12
				}
				v.activeSemitone = n
				f := (freqTab[n] + v.dtn) & 0xFFFF
				if e.aut != 0 && v.index == e.autVoice && !tiePrev {
					e.fc = (e.aut + floorDiv(n*5+1, 3)) & 0x7FF
				}
				if v.por != 0 {
					v.base = v.target
				}
				v.target = f
				if v.por == 0 {
					v.base = v.target
				}
				if !tiePrev {
					v.gate = 1
					if v.ps != 0 {
						v.pw = v.pwBase
					}
				}
			}
			return
		}
		e.command(v, ev)
		if v.halt {
			return
		}
	}
}

func (e *sidEngine) command(v *voiceState, c musEvent) {
	x := c.value
	or256 := func(x int) int {
		if x == 0 {
			return 256
		}
		return x
	}
	switch c.mnem {
	case "TEM":
		e.tem = or256(x)
	case "UTL":
		e.utl = or256(x)
	case "VOL":
		e.vol = x & 15
	case "ATK":
		v.atk = x & 15
	case "DCY":
		v.dcy = x & 15
	case "SUS":
		v.sus = x & 15
	case "RLS":
		v.rls = x & 15
	case "WAV":
		if w, ok := waveMap[c.str]; ok {
			v.wave = w
		} else {
			v.wave = 0x40
		}
	case "P-W":
		v.pw = x & 0xFFFF
		v.pwBase = v.pw
	case "PNT":
		v.pnt = x
	case "HED":
		v.repPc, v.repCount, v.hasRep = v.pc, x, true
	case "TAL":
		if v.hasRep {
			v.repCount--
			if v.repCount > 0 {
				v.pc = v.repPc
			} else {
				v.hasRep = false
			}
		}
	case "DEF":
		e.phrases[x] = phraseRef{v.data, v.pc}
		if len(v.calls) < 8 {
			v.calls = append(v.calls, callFrame{isDef: true})
		}
	case "CAL":
		if t, ok := e.phrases[x]; ok && len(v.calls) < 8 {
			v.calls = append(v.calls, callFrame{data: v.data, pc: v.pc})
			v.data, v.pc = t.data, t.pc
		}
	case "END":
		if n := len(v.calls); n > 0 {
			f := v.calls[n-1]
			v.calls = v.calls[:n-1]
			if !f.isDef && f.data != nil {
				v.data, v.pc = f.data, f.pc
			}
		}
	case "HLT":
		v.halt, v.gate, v.activeSemitone = true, 0, -1
	case "TPS":
		v.tps = x
	case "DTN":
		v.dtn = x
	case "VDP":
		v.vdp = x
	case "VRT":
		v.vrt = or256(x)
	case "P-S":
		v.ps = x
	case "POR":
		v.por = x
	case "FLG":
		e.flagValue = x
		e.flagCount++
	case "BMP":
		e.vol = max(0, min(15, e.vol+x))
	case "FLT":
		v.flt = x
	case "RNG":
		v.rng = x
	case "SNC":
		v.snc = x
	case "F-X":
		e.fx = x
	case "3-O":
		e.v3off = x
	case "F-C":
		e.fc = x & 0x7FF
		e.fcv = (e.fc << 3) & 0xFFFF
		e.fsActive = false
	case "RES":
		e.res = x & 15
	case "F-M":
		for i, n := range fmodeNames {
			if n == c.str {
				e.fmode = i
			}
		}
	case "F-S":
		e.fs = x
		e.fsOwner = v.index
	case "AUT":
		e.aut = x
		e.autVoice = v.index
	case "JIF":
		e.jif = x
	}
}

// step runs one player call and returns the SID registers.
func (e *sidEngine) step() *[25]int {
	for _, v := range e.voices {
		if v.halt {
			continue
		}
		if v.dur == 0 {
			e.fetch(v)
		} else {
			v.age++
		}
		if v.halt {
			continue
		}
		left := v.dur - v.age
		if !v.rest && !v.tie && v.pnt != 0 && left <= v.pnt && v.age >= max(1, v.hld) {
			v.gate = 0
		}
		if v.por != 0 && !v.rest && v.age == 0 {
			v.gliding = true
			if v.target > v.base {
				v.pDown = false
			} else if v.target < v.base {
				v.pDown = true
			}
		}
		if v.por != 0 && v.age > 0 && !v.rest && v.gliding {
			if !v.pDown {
				v.base = (v.base + v.por) & 0xFFFF
				if v.base >= v.target {
					v.base = v.target
				}
			} else {
				v.base = (v.base - v.por) & 0xFFFF
				if v.base <= v.target {
					v.base = v.target
				}
			}
			if v.base == v.target {
				v.gliding = false
				v.hold1 = true
			}
		}
		glide := v.base != v.target || v.hold1
		v.hold1 = false
		on := v.gate != 0 && !v.rest && !glide
		if on {
			if v.age > 0 && v.vdp != 0 {
				if v.vph == 0 {
					v.vlat = v.vdp
				}
				v.vph += v.vdir
				if (v.vdir > 0 && v.vph >= v.vrt) || (v.vdir < 0 && v.vph <= -v.vrt) {
					v.vdir = -v.vdir
				}
			}
			if v.vph == 0 {
				v.vlat = v.vdp
			}
		}
		if on || (glide && !v.rest) {
			if v.vdp != 0 {
				v.voff = v.vph * v.vlat
			} else {
				v.voff = 0
			}
		} else {
			if !v.rest {
				v.vph, v.vdir, v.vlat = 0, 1, v.vdp
			}
			v.voff = 0
		}
		if !v.rest {
			v.freq = (v.base + v.voff) & 0xFFFF
		}
		if v.ps != 0 && v.age > 0 && !v.rest {
			v.pw = (v.pw + v.ps) & 0xFFFF
		}
		if e.fs != 0 && v.index == e.fsOwner && !v.rest {
			if v.age == 0 {
				if !v.tieIn {
					e.fcv = (e.fc << 3) & 0xFFFF
					e.fsActive = true
				}
			} else if e.fsActive {
				e.fcv = (e.fcv + e.fs) & 0xFFFF
			}
		}
		v.outFreq, v.outPw = v.freq, v.pw
		v.outCtrl = v.wave | v.gate | (v.rng << 2) | (v.snc << 1)
		v.outAd = (v.atk << 4) | v.dcy
		v.outSr = (v.sus << 4) | v.rls
		if v.age+1 >= v.dur {
			v.dur = 0
		}
	}
	r := &e.regs
	for i, v := range e.voices {
		o := 7 * i
		if v.halt {
			r[o+4] &= 0xFE
			continue
		}
		r[o] = v.outFreq & 0xFF
		r[o+1] = (v.outFreq >> 8) & 0xFF
		r[o+2] = v.outPw & 0xFF
		r[o+3] = (v.outPw >> 8) & 0x0F
		r[o+5] = v.outAd & 0xFF
		r[o+6] = v.outSr & 0xFF
		r[o+4] = v.outCtrl & 0xFF
	}
	var cl, ch int
	if e.fsActive && e.fs != 0 {
		cl, ch = e.fcv&7, (e.fcv>>3)&0xFF
	} else {
		cl, ch = (e.fc>>8)&7, e.fc&0xFF
	}
	r[0x15], r[0x16] = cl, ch
	mask := 0
	for i, v := range e.voices {
		if v.flt != 0 {
			mask |= 1 << uint(i)
		}
	}
	r[0x17] = ((e.res & 15) << 4) | mask | ((e.fx & 1) << 3)
	r[0x18] = ((e.fmode & 7) << 4) | ((e.v3off & 1) << 7) | (e.vol & 15)
	return r
}
