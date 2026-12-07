package main

// Go port of SIDAmp for Android's SidChip.kt: a MOS 6581 / 8580 SID
// synthesizer (phase accumulators, LFSR noise, ring modulation, hard sync,
// ADSR rate counters, combined waveforms and a resonant state-variable filter).

import "math"

var adsrCycles = [16]float32{9, 32, 63, 95, 149, 220, 267, 313, 392, 977, 1954, 3126, 3907, 11720, 19532, 31251}

const (
	envAttack = iota
	envDecay
	envSustain
	envRelease
)

type sidChannel struct {
	freqReg, pwReg, ctrlReg          int
	prevGate                         bool
	attack, decay, sustain, release  int
	phase                            float64
	lfsr                             int
	noiseOut                         float32
	envStage                         int
	envLevel                         float32
}

type sidChip struct {
	sampleRate                          int
	model6581                           bool
	cpuClock                            float64
	ch                                  [3]sidChannel
	fcRaw, filterRes, filterMask        int
	filterMode, masterVol               int
	voice3Off                           bool
	lowPass, bandPass, dcPrevX, dcPrevY float32
}

func newSidChip(sampleRate int, model6581 bool, clock float64) *sidChip {
	c := &sidChip{sampleRate: sampleRate, model6581: model6581, cpuClock: clock, masterVol: 15}
	for i := range c.ch {
		c.ch[i] = sidChannel{pwReg: 2048, lfsr: 0x7FFFF8, envStage: envRelease}
	}
	return c
}

func (c *sidChip) maxEnvelope() float32 {
	if c.masterVol == 0 {
		return 0
	}
	v3 := c.ch[2].envLevel
	if c.voice3Off && c.filterMask&4 == 0 {
		v3 = 0
	}
	m := max(c.ch[0].envLevel, c.ch[1].envLevel, v3)
	return m * float32(c.masterVol) / 15
}

func (c *sidChip) apply(r *[25]int) {
	for i := 0; i < 3; i++ {
		o := i * 7
		ch := &c.ch[i]
		ch.freqReg = (r[o] & 0xFF) | (r[o+1]&0xFF)<<8
		ch.pwReg = (r[o+2] & 0xFF) | (r[o+3]&0x0F)<<8
		ch.attack = (r[o+5] >> 4) & 15
		ch.decay = r[o+5] & 15
		ch.sustain = (r[o+6] >> 4) & 15
		ch.release = r[o+6] & 15
		ctrl := r[o+4] & 0xFF
		gate := ctrl&1 != 0
		if gate && !ch.prevGate {
			ch.envStage = envAttack
		} else if !gate && ch.prevGate {
			ch.envStage = envRelease
		}
		if ctrl&0x08 != 0 {
			ch.phase = 0
			ch.lfsr = 0x7FFFF8
		}
		ch.prevGate = gate
		ch.ctrlReg = ctrl
	}
	c.fcRaw = (r[0x16]&0xFF)<<3 | (r[0x15] & 7)
	c.filterMask = r[0x17] & 7
	c.filterRes = (r[0x17] >> 4) & 15
	c.masterVol = r[0x18] & 15
	c.filterMode = (r[0x18] >> 4) & 7
	c.voice3Off = r[0x18]&0x80 != 0
}

func clampF(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (c *sidChip) cutoffHz() float64 {
	x := float64(min(max(c.fcRaw, 0), 2047)) / 2047.0
	if c.model6581 {
		s := 1.0 / (1.0 + math.Exp(-8.5*(x-0.48)))
		return 210.0 + 16200.0*s
	}
	return 30.0 + 12500.0*math.Pow(x, 1.25)
}

func (c *sidChip) render(out []float32) {
	sr := float64(c.sampleRate)
	cyclesPerSample := c.cpuClock / sr
	phaseScale := cyclesPerSample / 16777216.0
	cut := math.Min(math.Max(c.cutoffHz(), 30.0), sr*0.42)
	fCoeff := float32(2.0 * math.Sin(math.Pi*cut/(sr*2.0)))
	var qDamp, dcOff float32
	if c.model6581 {
		qDamp = 1.0 / (0.55 + float32(c.filterRes)/15*2.4)
		dcOff = 0.035
	} else {
		qDamp = 1.0 / (0.50 + float32(c.filterRes)/15*3.4)
	}
	volGain := float32(c.masterVol) / 15
	cps := float32(cyclesPerSample)

	for s := range out {
		for i := 0; i < 3; i++ {
			ch := &c.ch[i]
			if ch.ctrlReg&0x08 != 0 {
				continue
			}
			prev := ch.phase
			ch.phase += float64(ch.freqReg) * phaseScale
			if ch.phase >= 1.0 {
				ch.phase -= 1.0
			}
			if int(prev*16) != int(ch.phase*16) {
				bit0 := ((ch.lfsr >> 22) ^ (ch.lfsr >> 17)) & 1
				ch.lfsr = ((ch.lfsr << 1) | bit0) & 0x7FFFFF
				ch.noiseOut = float32((ch.lfsr>>11)&0xFFF)/2047.5 - 1
			}
		}
		for i := 0; i < 3; i++ {
			ch := &c.ch[i]
			if ch.ctrlReg&0x02 != 0 {
				mod := &c.ch[(i+2)%3]
				if mod.phase < float64(mod.freqReg)*phaseScale {
					ch.phase = 0
				}
			}
		}
		var filtIn, direct float32
		for i := 0; i < 3; i++ {
			ch := &c.ch[i]
			c.stepEnvelope(ch, cps)
			w := c.wave(ch, c.ch[(i+2)%3].phase)
			voiced := w * (ch.envLevel / 255)
			if ch.envLevel > 1 {
				voiced += dcOff
			}
			if c.filterMask&(1<<uint(i)) != 0 {
				filtIn += voiced
			} else if !(i == 2 && c.voice3Off) {
				direct += voiced
			}
		}
		if c.model6581 {
			filtIn = float32(math.Tanh(float64(filtIn*0.85))) * 1.15
		} else {
			filtIn *= 0.90
		}
		var hp float32
		for k := 0; k < 2; k++ {
			hp = filtIn - c.lowPass - qDamp*c.bandPass
			c.bandPass = clampF(c.bandPass+fCoeff*hp, -4, 4)
			c.lowPass = clampF(c.lowPass+fCoeff*c.bandPass, -4, 4)
		}
		var fo float32
		if c.filterMode&1 != 0 {
			fo += c.lowPass
		}
		if c.filterMode&2 != 0 {
			fo += c.bandPass
		}
		if c.filterMode&4 != 0 {
			fo += hp
		}
		mixed := (direct + fo) * volGain * 0.36
		if c.model6581 {
			mixed = float32(math.Tanh(float64(mixed * 1.15)))
		}
		y := mixed - c.dcPrevX + 0.9982*c.dcPrevY
		c.dcPrevX, c.dcPrevY = mixed, y
		out[s] = clampF(y, -0.98, 0.98)
	}
}

func (c *sidChip) stepEnvelope(ch *sidChannel, cps float32) {
	sus := float32(ch.sustain<<4 | ch.sustain)
	var exp float32
	switch {
	case ch.envLevel >= 0x5D:
		exp = 1
	case ch.envLevel >= 0x36:
		exp = 0.5
	case ch.envLevel >= 0x1A:
		exp = 0.25
	case ch.envLevel >= 0x0E:
		exp = 0.125
	case ch.envLevel >= 0x06:
		exp = 0.0625
	default:
		exp = 0.03125
	}
	switch ch.envStage {
	case envAttack:
		ch.envLevel += cps / adsrCycles[ch.attack]
		if ch.envLevel >= 255 {
			ch.envLevel = 255
			ch.envStage = envDecay
		}
	case envDecay:
		if ch.envLevel <= sus {
			ch.envLevel = sus
			ch.envStage = envSustain
		} else {
			ch.envLevel = max(ch.envLevel-cps/adsrCycles[ch.decay]*exp, sus)
		}
	case envSustain:
		ch.envLevel = sus
	case envRelease:
		if ch.envLevel > 0 {
			ch.envLevel = max(ch.envLevel-cps/adsrCycles[ch.release]*exp, 0)
		}
	}
}

func (c *sidChip) wave(ch *sidChannel, modPhase float64) float32 {
	bits := (ch.ctrlReg >> 4) & 15
	if bits == 0 {
		return 0
	}
	if bits&8 != 0 {
		if bits == 8 {
			return ch.noiseOut
		}
		return ch.noiseOut * 0.25
	}
	p := float32(ch.phase)
	var tri float32
	if p < 0.5 {
		tri = p*4 - 1
	} else {
		tri = 3 - p*4
	}
	if ch.ctrlReg&0x04 != 0 && modPhase >= 0.5 {
		tri = -tri
	}
	saw := p*2 - 1
	duty := float32(min(max(ch.pwReg, 0), 4095)) / 4096
	pul := float32(-1)
	if p >= duty {
		pul = 1
	}
	switch bits {
	case 1:
		return tri
	case 2:
		return saw
	case 4:
		return pul
	}
	acc := 0xFFF
	if bits&1 != 0 {
		acc &= min(max(int((tri+1)*2047.5), 0), 4095)
	}
	if bits&2 != 0 {
		acc &= min(max(int((saw+1)*2047.5), 0), 4095)
	}
	if bits&4 != 0 {
		if pul <= 0 {
			acc = 0
		}
	}
	if c.model6581 {
		pulled := acc & ((acc << 1) | 1) & ((acc >> 1) | 0x800)
		return (float32(pulled)/2047.5 - 1) * 1.15
	}
	return float32(acc)/2047.5 - 1
}
