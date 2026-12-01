package main

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestForwardContent(t *testing.T) {
	// Text goes out as extended text marked forwarded once.
	m, err := forwardContent("hi", nil, nil, 0)
	if err != nil || m.GetExtendedTextMessage().GetText() != "hi" {
		t.Fatalf("text: %v, %v", m, err)
	}
	if got := forwardingScoreOf(m); got != 1 {
		t.Errorf("score of a first forward = %d, want 1", got)
	}

	// A file keeps its caption and loses the original's reply and view-once.
	blob, _ := proto.Marshal(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption: proto.String("look"), ViewOnce: proto.Bool(true),
		ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("q"), ForwardingScore: proto.Uint32(4)},
	}})
	m, err = forwardContent("look", blob, nil, 4)
	if err != nil {
		t.Fatal(err)
	}
	img := m.GetImageMessage()
	if img.GetCaption() != "look" || img.ViewOnce != nil || img.GetContextInfo().GetStanzaID() != "" {
		t.Errorf("image = %v", img)
	}
	if got := forwardingScoreOf(m); got != 5 {
		t.Errorf("score after a fifth forward = %d, want 5", got)
	}
}
