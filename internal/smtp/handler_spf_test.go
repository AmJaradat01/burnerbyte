package smtp

import (
	"context"
	"testing"
	"time"
)

func TestCalcSpamScoreUsesSPFChecker(t *testing.T) {
	r := &countingResolver{fn: func(context.Context, string) ([]string, error) {
		return []string{"v=spf1 ip4:198.51.100.1 -all"}, nil
	}}
	c := NewSPFChecker(r, time.Second, 10, time.Minute)
	e := &InboundEmail{MessageID: "<x>", From: "a@spf.test", Subject: "s", ConnectingIP: "203.0.113.7",
		Headers: map[string]string{"Received-SPF": "pass", "Date": "d", "From": "a@spf.test"}}
	if got := calcSpamScore(context.Background(), e, c); got != 2.0 {
		t.Fatalf("score = %v, want 2.0 for a -all record that does not list the IP", got)
	}
}
