package wecomnotify

import (
	"errors"
	"testing"
)

func mediaOf(kinds ...string) []Media {
	items := make([]Media, len(kinds))
	for i, kind := range kinds {
		items[i] = Media{ID: int64(i + 1), Position: i, Kind: kind}
	}
	return items
}

func TestValidMediaSequence(t *testing.T) {
	cases := []struct {
		name      string
		eventType string
		media     []Media
		want      bool
	}{
		{"first card only", EventFirstWeigh, mediaOf(MediaWeightCard), true},
		{"first card photos", EventFirstWeigh, mediaOf(MediaWeightCard, MediaPhoto, MediaPhoto), true},
		{"first without card", EventFirstWeigh, mediaOf(MediaPhoto), false},
		{"first ticket included", EventFirstWeigh, mediaOf(MediaWeightCard, MediaTicket), false},
		{"second minimal", EventSecondWeigh, mediaOf(MediaWeightCard, MediaTicket), true},
		{"second with photos", EventSecondWeigh, mediaOf(MediaWeightCard, MediaPhoto, MediaPhoto, MediaTicket), true},
		{"second ticket before photo", EventSecondWeigh, mediaOf(MediaWeightCard, MediaTicket, MediaPhoto), false},
		{"second missing ticket", EventSecondWeigh, mediaOf(MediaWeightCard, MediaPhoto), false},
		{"ticket issue", EventTicketIssue, mediaOf(MediaTicket), true},
		{"ticket reopen", EventTicketReopen, mediaOf(MediaTicket), true},
		{"ticket extra", EventTicketIssue, mediaOf(MediaTicket, MediaPhoto), false},
		{"void notice", EventTicketVoid, mediaOf(MediaNotice), true},
		{"terminate notice", EventTaskTerminate, mediaOf(MediaNotice), true},
		{"notice wrong kind", EventTaskTerminate, mediaOf(MediaTicket), false},
		{"empty media", EventFirstWeigh, nil, false},
		{"unknown event", "unknown", mediaOf(MediaNotice), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validMediaSequence(tc.eventType, tc.media); got != tc.want {
				t.Fatalf("validMediaSequence(%s, %v) = %v, want %v", tc.eventType, tc.media, got, tc.want)
			}
		})
	}
	// A gap in position must fail even when kinds look right.
	broken := mediaOf(MediaWeightCard, MediaPhoto, MediaTicket)
	broken[1].Position = 2
	broken[2].Position = 1
	if validMediaSequence(EventSecondWeigh, broken) {
		t.Fatal("non-sequential positions must be rejected")
	}
}

func TestNormalizeChatIDAndVerifyCode(t *testing.T) {
	if got, err := normalizeChatID(" chat-1 "); err != nil || got != "chat-1" {
		t.Fatalf("normalizeChatID = %q, %v", got, err)
	}
	if _, err := normalizeChatID("chat\nbad"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("newline chat id err = %v", err)
	}
	if _, err := normalizeChatID(string(make([]byte, 201))); !errors.Is(err, ErrInvalid) {
		t.Fatalf("long chat id err = %v", err)
	}
	for i := 0; i < 20; i++ {
		code, err := newVerifyCode()
		if err != nil || len(code) != 6 {
			t.Fatalf("verify code = %q, %v", code, err)
		}
		for _, r := range code {
			if r < '0' || r > '9' {
				t.Fatalf("verify code contains non-digit: %q", code)
			}
		}
	}
}
