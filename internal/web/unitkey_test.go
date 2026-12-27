package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type fakeUnitKey struct {
	onBoot           bool
	rotated, removed int
	rotateErr        error
}

func (f *fakeUnitKey) CardOnBoot(context.Context) (bool, error) { return f.onBoot, nil }
func (f *fakeUnitKey) RemoveCard(_ context.Context, s string) error {
	if s != "ABCD" {
		return errors.New("helper: boot.remove-card-files: those aren't the last characters of this unit's key")
	}
	f.removed++
	f.onBoot = false
	return nil
}
func (f *fakeUnitKey) RotateUnitKey(_ context.Context, s string) error {
	if s != "ABCD" {
		return errors.New("helper: identity.rotate: those aren't the last characters of this unit's key")
	}
	if f.rotateErr != nil {
		return f.rotateErr
	}
	f.rotated++
	f.onBoot = true
	return nil
}

func TestUnitKey(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	get := func() string {
		return tt.do(req{method: "GET", path: "/settings/unit-key", cookie: sess}).Body.String()
	}
	if w := tt.do(req{method: "GET", path: "/settings/unit-key", cookie: sess}); w.Code != http.StatusNotFound {
		t.Errorf("without the helper: %d", w.Code)
	}
	uk := &fakeUnitKey{onBoot: true}
	tt.srv.UnitKey = uk
	if b := get(); !strings.Contains(b, "Your card is still on the SD card") || !strings.Contains(b, "only the card changes") {
		t.Errorf("card on boot:\n%s", b)
	}

	// Removing the card needs the key's characters.
	if w := tt.do(post("/settings/unit-key/card", url.Values{"key_suffix": {"0000"}}, sess)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "The card is still on the SD card: those aren&#39;t the last characters") {
		t.Errorf("wrong characters: %d", w.Code)
	}
	if w := tt.do(post("/settings/unit-key/card", url.Values{"key_suffix": {"ABCD"}}, sess)); w.Code != http.StatusSeeOther || uk.removed != 1 {
		t.Errorf("remove: %d", w.Code)
	}
	if b := get(); strings.Contains(b, "still on the SD card") {
		t.Error("still says the card is there")
	}

	// Rotating needs the yes and the characters.
	if w := tt.do(post("/settings/unit-key/rotate", url.Values{"key_suffix": {"ABCD"}}, sess)); w.Code != http.StatusBadRequest || uk.rotated != 0 {
		t.Errorf("without the yes: %d", w.Code)
	}
	if w := tt.do(post("/settings/unit-key/rotate", url.Values{"key_suffix": {"0000"}, "confirm": {"yes"}}, sess)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "The key wasn&#39;t changed") {
		t.Errorf("wrong characters: %d", w.Code)
	}
	w := tt.do(post("/settings/unit-key/rotate", url.Values{"key_suffix": {"ABCD"}, "confirm": {"yes"}}, sess))
	if w.Code != http.StatusSeeOther || uk.rotated != 1 {
		t.Fatalf("rotate: %d", w.Code)
	}
	b := tt.do(req{method: "GET", path: w.Header().Get("Location"), cookie: sess}).Body.String()
	if !strings.Contains(b, "The unit has a new key") || !strings.Contains(b, "Your new card is on the SD card") {
		t.Errorf("after rotating:\n%s", b)
	}

	// Past the point of no return, the page says the new key is in use.
	uk.rotateErr = errors.New("helper: identity.rotate: the new key works, but the drives still open with the old one too: exit status 1")
	if w := tt.do(post("/settings/unit-key/rotate", url.Values{"key_suffix": {"ABCD"}, "confirm": {"yes"}}, sess)); w.Code != http.StatusInternalServerError ||
		!strings.Contains(w.Body.String(), "The unit has its new key") {
		t.Errorf("partial: %d", w.Code)
	}
}
