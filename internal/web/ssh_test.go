package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/sshkeys"
)

type fakeSSH struct{ keys []sshkeys.Key }

func (f *fakeSSH) SSHKeys(context.Context) (SSHState, error) {
	return SSHState{User: "owner", Active: true, Keys: f.keys}, nil
}
func (f *fakeSSH) AddSSHKey(_ context.Context, key string) (bool, string, error) {
	k, err := sshkeys.Parse(key)
	if err != nil {
		return false, "", errors.New("helper: ssh.add-key: invalid arguments: " + err.Error())
	}
	f.keys = append(f.keys, *k)
	return true, "owner", nil
}

const testPub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOSxTIqgIcaHYb3T+L6h4jS2695YHn9fAXXyYn81N5su owner@laptop"

func TestSSHPage(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	ssh := &fakeSSH{}
	tt.srv.SSH = ssh
	page := tt.do(req{method: "GET", path: "/settings/ssh", cookie: sess}).Body.String()
	if !strings.Contains(page, "SSH is on") || !strings.Contains(page, "ssh owner@"+tt.srv.UnitID+".local") {
		t.Errorf("page:\n%s", page)
	}
	if w := tt.do(post("/settings/ssh/keys", url.Values{"key": {"-----BEGIN OPENSSH PRIVATE KEY-----"}}, sess)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "The key wasn&#39;t added: invalid arguments: that&#39;s a private key") {
		t.Errorf("a private key: %d\n%s", w.Code, w.Body.String())
	}
	if w := tt.do(post("/settings/ssh/keys", url.Values{"key": {testPub}}, sess)); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/ssh?added=1" {
		t.Fatalf("add: %d %s", w.Code, w.Header().Get("Location"))
	}
	if page := tt.do(req{method: "GET", path: "/settings/ssh?added=1", cookie: sess}).Body.String(); !strings.Contains(page, "owner@laptop") || !strings.Contains(page, "Key added") {
		t.Errorf("after adding:\n%s", page)
	}
	// From the setup wizard, it goes on to the drive.
	if page := tt.do(req{method: "GET", path: "/setup?step=ssh", cookie: sess}).Body.String(); !strings.Contains(page, `name="next" value="setup"`) || !strings.Contains(page, `href="/setup?step=drive"`) {
		t.Errorf("wizard step:\n%s", page)
	}
	if w := tt.do(post("/settings/ssh/keys", url.Values{"key": {testPub}, "next": {"setup"}}, sess)); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup?step=drive" {
		t.Errorf("wizard add: %d %s", w.Code, w.Header().Get("Location"))
	}
}
