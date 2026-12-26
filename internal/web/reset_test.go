package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/storage"
)

func TestFactoryReset(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	var calls []string
	tt.srv.FactoryReset = func(_ context.Context, suffix string, erase bool) error {
		if suffix != "ABCD" {
			return errors.New("helper: those aren't the last characters of this unit's key")
		}
		calls = append(calls, map[bool]string{false: "keep", true: "erase"}[erase])
		return nil
	}
	page := tt.do(req{method: "GET", path: "/settings/reset", cookie: sess}).Body.String()
	if !strings.Contains(page, "Factory reset") || !strings.Contains(page, "Forgot the password?") || strings.Contains(page, `value="erase"`) {
		t.Errorf("page without a pool:\n%s", page)
	}
	tt.srv.Storage = &fakeStorage{status: storage.Status{Prepared: true, Mounted: true}}
	if page := tt.do(req{method: "GET", path: "/settings/reset", cookie: sess}).Body.String(); !strings.Contains(page, `value="erase"`) {
		t.Error("erasing isn't offered with a pool")
	}
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"key_suffix": {"ABCD"}}, "confirm that this unit"},
		{url.Values{"key_suffix": {"ABCD"}, "confirm": {"yes"}, "data": {"erase"}}, "confirm that the data on the drives may be erased"},
		{url.Values{"key_suffix": {"0000"}, "confirm": {"yes"}}, "Nothing was reset: those aren&#39;t the last characters"},
	} {
		if w := tt.do(post("/settings/reset", tc.form, sess)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%v: %d", tc.form, w.Code)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("reset: %v", calls)
	}
	if w := tt.do(post("/settings/reset", url.Values{"key_suffix": {" ABCD "}, "confirm": {"yes"}}, sess)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "The unit is resetting") {
		t.Errorf("reset: %d", w.Code)
	}
	tt.do(post("/settings/reset", url.Values{"key_suffix": {"ABCD"}, "confirm": {"yes"}, "data": {"erase"}, "erase": {"yes"}}, sess))
	if strings.Join(calls, " ") != "keep erase" {
		t.Errorf("calls: %v", calls)
	}
	if w := tt.do(req{method: "POST", path: "/settings/reset", form: url.Values{"key_suffix": {"ABCD"}, "confirm": {"yes"}}, site: "same-origin"}); w.Code != http.StatusSeeOther || len(calls) != 2 {
		t.Errorf("without logging in: %d", w.Code)
	}
}
