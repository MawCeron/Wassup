package main

import (
	"bytes"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestValidWaveform(t *testing.T) {
	good := bytes.Repeat([]byte{50}, waveformBars)
	good[3] = 200
	got := validWaveform(good)
	if len(got) != waveformBars || got[3] != 100 || got[0] != 50 {
		t.Fatalf("waveform %v, want %d values capped at 100", got, waveformBars)
	}
	if good[3] != 200 {
		t.Error("the caller's waveform was changed")
	}
	for name, w := range map[string][]byte{"none": nil, "short": {1, 2, 3}, "long": make([]byte, waveformBars+1)} {
		if validWaveform(w) != nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestVoiceNoteWaveformReachesTheUI(t *testing.T) {
	ctx := t.Context()
	accounts, err := openAccounts(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAccounts(accounts)
	wave := bytes.Repeat([]byte{7}, waveformBars)
	blob, err := proto.Marshal(&waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true), Waveform: wave}})
	if err != nil {
		t.Fatal(err)
	}
	if m := accounts[0].ipcMedia(blob); !bytes.Equal(m.GetWaveform(), wave) {
		t.Fatalf("media waveform %v, want %v", m.GetWaveform(), wave)
	}
}
