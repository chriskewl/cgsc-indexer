package main

// Go port of the playback parts of SIDAmp for Android's MultiSidMixer.kt:
// one engine + SID chip per part, the player called 60 times a second
// (NTSC 17,045 cycles at 1,022,727 Hz, shifted by JIF), parts panned by MX
// (default odd left, even right), mono songs mirrored to both sides, and the
// song ending once its last note has died away (GAPLESS, "natural": +1 s).

import (
	"bytes"
	"encoding/binary"
	"math"
)

const (
	playRate     = 44100
	ntscClock    = 1022727.0
	ntscCia      = 17045.0
	stereoSep    = 0.75
	postTailSecs = 1.0
	maxPlaySecs  = 12 * 60
)

type part struct {
	num  int
	data []byte
}

// panFor gives a part's place: -1 left .. +1 right.
func panFor(num int, mx []byte) float32 {
	b := 0
	if num-1 < len(mx) {
		b = int(mx[num-1])
	}
	switch b {
	case 1:
		return -stereoSep
	case 2:
		return stereoSep
	case 3:
		return 0
	}
	if num%2 == 1 {
		return -stereoSep
	}
	return stereoSep
}

// renderSong plays a song into a 16-bit stereo WAV. musicEnd (player calls)
// ends it like the .SAX ME section; 0 means find the last note.
func renderSong(parts []part, mx []byte, model6581 bool, musicEnd int) []byte {
	if len(parts) == 0 {
		return nil
	}
	engines := make([]*sidEngine, len(parts))
	for i, p := range parts {
		engines[i] = newEngine(p.data)
	}
	nChips := len(parts)
	if nChips == 1 {
		nChips = 2 // mono: mirrored to a second SID
	}
	chips := make([]*sidChip, nChips)
	pans := make([]float32, nChips)
	for i := range chips {
		chips[i] = newSidChip(playRate, model6581, ntscClock)
	}
	if len(parts) == 1 {
		monoMx := len(mx) > 0 && mx[0] >= 1 && mx[0] <= 3
		if monoMx {
			pans[0], pans[1] = panFor(1, mx), panFor(1, mx)
		}
	} else {
		for i, p := range parts {
			pans[i] = panFor(p.num, mx)
		}
	}
	norm := float32(1 / math.Sqrt(float64(nChips)))

	allHalted := func() bool {
		for _, e := range engines {
			if !e.halted() {
				return false
			}
		}
		return true
	}
	allPast := func() bool {
		for _, e := range engines {
			if !e.pastLastNote() {
				return false
			}
		}
		return true
	}
	samplesPerTick := func() float64 {
		period := math.Min(math.Max(ntscCia+float64(engines[0].jif)*64, 4000), 65535)
		return playRate * period / ntscClock
	}

	var pcm []int16
	scratch := make([]float32, 4096)
	accL := make([]float32, 4096)
	accR := make([]float32, 4096)
	until := 0.0
	tick := 0
	tailActive, tailSilenced, done := false, false, false
	var tailSamples, quiet, post int
	maxSamples := playRate * maxPlaySecs

	for !done && len(pcm)/2 < maxSamples {
		if until <= 0 {
			if !allHalted() {
				if len(engines) == 1 {
					r := engines[0].step()
					chips[0].apply(r)
					chips[1].apply(r)
				} else {
					for i, e := range engines {
						chips[i].apply(e.step())
					}
				}
				tick++
			}
			until += samplesPerTick()
			scoreDone := allHalted()
			if !scoreDone {
				if musicEnd > 0 {
					scoreDone = tick >= musicEnd
				} else {
					scoreDone = allPast()
				}
			}
			if scoreDone {
				tailActive = true
			} else {
				tailActive, tailSilenced = false, false
				tailSamples, quiet, post = 0, 0, 0
			}
		}
		chunk := max(1, min(int(until), len(scratch)))
		for k := 0; k < chunk; k++ {
			accL[k], accR[k] = 0, 0
		}
		var maxEnv float32
		if !tailSilenced {
			for i, c := range chips {
				c.render(scratch[:chunk])
				if e := c.maxEnvelope(); e > maxEnv {
					maxEnv = e
				}
				gl := ((1-pans[i])*0.5 + 0.25) * norm
				gr := ((1+pans[i])*0.5 + 0.25) * norm
				for k := 0; k < chunk; k++ {
					accL[k] += scratch[k] * gl
					accR[k] += scratch[k] * gr
				}
			}
		}
		if tailActive {
			if !tailSilenced {
				var peak float32
				for k := 0; k < chunk; k++ {
					peak = max(peak, float32(math.Abs(float64(accL[k]))), float32(math.Abs(float64(accR[k]))))
				}
				tailSamples += chunk
				capped := tailSamples >= playRate*6
				if (maxEnv < 1.2 && peak < 0.0018) || capped {
					quiet += chunk
					if quiet >= playRate/22 || capped {
						for k := 0; k < chunk; k++ {
							f := 1 - float32(k)/float32(chunk)
							accL[k] *= f
							accR[k] *= f
						}
						tailSilenced = true
					}
				} else {
					quiet = 0
				}
			} else {
				post += chunk
				if post >= int(postTailSecs*playRate) {
					done = true
				}
			}
		}
		for k := 0; k < chunk; k++ {
			pcm = append(pcm, int16(clampF(accL[k], -1, 1)*32760), int16(clampF(accR[k], -1, 1)*32760))
		}
		until -= float64(chunk)
	}
	return wavBytes(pcm)
}

func wavBytes(pcm []int16) []byte {
	var b bytes.Buffer
	n := uint32(len(pcm) * 2)
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, 36+n)
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(2), uint32(playRate), uint32(playRate * 4), uint16(4), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, n)
	binary.Write(&b, binary.LittleEndian, pcm)
	return b.Bytes()
}

// songParts gathers a song's music parts from loose files or a .SAX.
func songParts(dir string, sf *songFiles, source string) ([]part, []byte, int, error) {
	if source == "SAX" {
		d, err := readFile(dir, sf.files[".sax"])
		if err != nil {
			return nil, nil, 0, err
		}
		si := parseSax(d)
		var ps []part
		for n := 1; n <= 8; n++ {
			if p, ok := si.parts[n]; ok {
				ps = append(ps, part{n, p})
			}
		}
		me, _ := three(si.sections["ME"])
		return ps, si.sections["MX"], me, nil
	}
	var ps []part
	for n := 1; n <= 8; n++ {
		ext := ".mus"
		switch {
		case n == 2:
			ext = ".str"
		case n > 2:
			ext = ".sa" + string(rune('0'+n))
		}
		fn, ok := sf.files[ext]
		if !ok {
			break
		}
		d, err := readFile(dir, fn)
		if err != nil {
			return nil, nil, 0, err
		}
		ps = append(ps, part{n, d})
	}
	return ps, nil, 0, nil
}

// maxTimingTicks is how long songTiming plays a song before calling it endless:
// an hour. The CGSC holds pieces up to 54 minutes long (Super Mario World), so
// the Android pre-scan's 15 minutes would call 36 real songs endless; only 7
// songs in CGSC 1.47 truly loop forever.
const maxTimingTicks = 60 * 60 * 60

// songTiming plays a song silently, as SIDAmp for Android does when a song has
// no stored length, and returns:
//   ln: player calls until every voice has reached HLT (the song's length),
//   me: the call where the music ended for good - every voice halted or resting
//       after its last note (where GAPLESS stops),
//   endless: true if it was still playing after an hour (a song that loops).
func songTiming(parts []part) (ln, me int, endless bool) {
	if len(parts) == 0 {
		return 0, 0, false
	}
	engines := make([]*sidEngine, len(parts))
	for i, p := range parts {
		engines[i] = newEngine(p.data)
	}
	done := func() bool {
		halted, past := true, true
		for _, e := range engines {
			if !e.halted() {
				halted = false
			}
			if !e.pastLastNote() {
				past = false
			}
		}
		return halted || past
	}
	allHalted := func() bool {
		for _, e := range engines {
			if !e.halted() {
				return false
			}
		}
		return true
	}
	endStart := 0
	for tick := 1; tick <= maxTimingTicks; tick++ {
		for _, e := range engines {
			e.step()
		}
		if done() {
			if endStart == 0 {
				endStart = tick
			}
		} else {
			endStart = 0 // a repeat or phrase call brought the music back
		}
		if allHalted() {
			if endStart == 0 {
				endStart = tick
			}
			return tick, endStart, false
		}
	}
	return 0, 0, true
}
