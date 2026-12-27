package web

import (
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/pwreset"
)

// The reset page tells an owner who lost the card how to reset the password from the SD card, with the file name the
// helper looks for.
func TestLostCardHint(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	w := tt.do(req{method: "GET", path: "/login?reset=1"})
	if b := w.Body.String(); !strings.Contains(b, "<code>"+pwreset.BootFile+"</code>") || !strings.Contains(b, "at least 12 characters") {
		t.Errorf("no lost-card hint:\n%s", b)
	}
}
