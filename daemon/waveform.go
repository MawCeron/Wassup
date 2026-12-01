package main

// waveformBars is how many values a voice note's waveform has, as the phone
// makes it.
const waveformBars = 64

// validWaveform returns w if it is a waveform as WhatsApp expects, with its
// values capped at 100, or nil.
func validWaveform(w []byte) []byte {
	if len(w) != waveformBars {
		return nil
	}
	out := make([]byte, len(w))
	for i, v := range w {
		out[i] = min(v, 100)
	}
	return out
}
