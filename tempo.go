package main

import "math"

// songTempo works out a song's tempo in beats (quarter notes) a minute from
// its own Sidplayer tempo: a whole note lasts TEM player calls, so a quarter
// lasts TEM/4, and the player is called 1,022,727 / (17,045 + 64 x JIF) times
// a second. A song that changes tempo gets the one it plays longest. 0 if the
// song sets none it plays for long.
func songTempo(parts []part) int {
	if len(parts) == 0 {
		return 0
	}
	e := newEngine(parts[0].data)
	ticks := map[[2]int]int{} // (TEM, JIF) -> player calls spent at it
	for tick := 1; tick <= maxTimingTicks && !e.halted(); tick++ {
		e.step()
		ticks[[2]int{e.tem, e.jif}]++
		if tick > 60*60*20 && e.pastLastNote() {
			break
		}
	}
	best, most := [2]int{}, 0
	for k, n := range ticks {
		if n > most {
			best, most = k, n
		}
	}
	if most < 60*5 || best[0] <= 0 { // under 5 seconds: not the song's tempo
		return 0
	}
	period := math.Min(math.Max(ntscCia+float64(best[1])*64, 4000), 65535)
	rate := 1022727 / period
	bpm := 60 * rate / (float64(best[0]) / 4)
	// an arranger counting in very short or very long notes: fold the tempo
	// into the usual range (300 is 150 in double time)
	for bpm > 240 {
		bpm /= 2
	}
	for bpm < 50 {
		bpm *= 2
	}
	return int(math.Round(bpm))
}
