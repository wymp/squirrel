package syncthing

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/stidentity"
)

const hubID = "AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"

// An old hub's configuration, as Syncthing 1.x writes it.
const oldConfig = `<configuration version="37">
    <folder id="docs-x1" label="Docs" path="/mnt/disk/sync/Docs" type="sendreceive" rescanIntervalS="3600" fsWatcherEnabled="true">
        <filesystemType>basic</filesystemType>
        <device id="` + hubID + `" introducedBy=""><encryptionPassword></encryptionPassword></device>
        <device id="PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00" introducedBy=""></device>
        <versioning type="staggered"><param key="maxAge" val="2592000"></param></versioning>
    </folder>
    <folder id="pics" label="" path="~/Pictures &amp; Video/" type="receiveonly">
        <device id="` + hubID + `" introducedBy=""></device>
    </folder>
    <folder id="docs2" label="Docs again" path="/srv/other/Docs" type="sendreceive"></folder>
    <device id="` + hubID + `" name="old-hub" compression="metadata" introducer="false">
        <address>dynamic</address>
    </device>
    <device id="PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00" name="Phone" compression="metadata">
        <address>tcp://192.0.2.7:22000</address>
        <address>dynamic</address>
    </device>
    <gui enabled="true" tls="false"><address>0.0.0.0:8384</address><apikey>old-key</apikey></gui>
    <options><listenAddress>default</listenAddress><urAccepted>3</urAccepted></options>
</configuration>`

// What squirrel generated on the unit.
const newConfig = `<configuration version="47">
    <folder id="default" label="Default Folder" path="/srv/squirrel/data/sync/Default" type="sendreceive">
        <device id="NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT"></device>
    </folder>
    <device id="NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT-NEWUNIT" name="squirrel-1234"></device>
    <gui enabled="true" tls="false"><address>127.0.0.1:8384</address><apikey>squirrels-key</apikey></gui>
    <options><listenAddress>default</listenAddress><urAccepted>-1</urAccepted></options>
    <defaults><folder path="/srv/squirrel/data/sync"></folder></defaults>
</configuration>`

func TestMergeConfig(t *testing.T) {
	out, folders, err := MergeConfig([]byte(newConfig), []byte(oldConfig), "/srv/squirrel/data/sync", hubID)
	if err != nil {
		t.Fatal(err)
	}
	var got configuration
	if err := xml.Unmarshal(out, &got); err != nil {
		t.Fatalf("not XML: %v\n%s", err, out)
	}
	var names []string
	for _, c := range got.Children {
		names = append(names, c.XMLName.Local+":"+c.attr("id")+c.attr("path"))
	}
	want := []string{
		"folder:docs-x1/srv/squirrel/data/sync/Docs", "folder:pics/srv/squirrel/data/sync/Pictures - Video",
		"folder:docs2/srv/squirrel/data/sync/Docs-2",
		"device:" + hubID, "device:PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00-PHONE00",
		"gui:", "options:", "defaults:",
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("elements:\n got %v\nwant %v", names, want)
	}
	s := string(out)
	for _, keep := range []string{`<apikey>squirrels-key</apikey>`, `<urAccepted>-1</urAccepted>`, `version="47"`,
		`<versioning type="staggered">`, `<address>tcp://192.0.2.7:22000</address>`, `name="Phone"`, `rescanIntervalS="3600"`} {
		if !strings.Contains(s, keep) {
			t.Errorf("lost %s:\n%s", keep, s)
		}
	}
	for _, gone := range []string{"old-key", "0.0.0.0:8384", "NEWUNIT", "Default Folder"} {
		if strings.Contains(s, gone) {
			t.Errorf("kept %s:\n%s", gone, s)
		}
	}
	if len(folders) != 3 || folders[1].Old != "~/Pictures & Video/" || folders[0].Label != "Docs" {
		t.Errorf("folders %+v", folders)
	}

	if _, _, err := MergeConfig([]byte(newConfig), []byte(oldConfig), "/srv/squirrel/data/sync", "OTHER"); !errors.Is(err, ErrNotSameDevice) {
		t.Errorf("another device's configuration: %v", err)
	}
	if _, _, err := MergeConfig([]byte(newConfig), []byte("not xml"), "/srv/squirrel/data/sync", hubID); err == nil {
		t.Error("not a configuration")
	}
}

func TestImport(t *testing.T) {
	root := t.TempDir()
	bin, _ := fakeSyncthing(t)
	o := PrepareOptions{Home: filepath.Join(root, "syncthing"), IdentityDir: filepath.Join(root, "identity"), DataRoot: filepath.Join(root, "data"), Binary: bin}
	writeBundle(t, o.IdentityDir)
	old, err := provision.New(time.Now(), provision.Options{}) // stands in for the old hub's identity
	if err != nil {
		t.Fatal(err)
	}
	oldID, _ := old.SyncthingIdentity().DeviceID()
	cfg := strings.ReplaceAll(oldConfig, hubID, oldID)
	public := filepath.Join(root, "unit.json")

	if _, err := Import(o, []byte(old.Syncthing.Cert), []byte(old.Syncthing.Key), []byte(cfg), public); err == nil {
		t.Error("imported without a data volume")
	}
	os.Mkdir(o.DataRoot, 0o755)
	if _, err := Import(o, []byte(old.Syncthing.Cert), []byte("not a key"), []byte(cfg), public); err == nil {
		t.Error("imported a broken key")
	}
	os.MkdirAll(filepath.Join(o.Home, "index-v0.14.0.db"), 0o700)
	res, err := Import(o, []byte(old.Syncthing.Cert), []byte(old.Syncthing.Key), []byte(cfg), public)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeviceID != oldID || res.Devices != 2 || len(res.Folders) != 3 {
		t.Errorf("result %+v", res)
	}
	for _, f := range res.Folders {
		if fi, err := os.Stat(filepath.Join(f.New, ".stfolder")); err != nil || !fi.IsDir() {
			t.Errorf("%s: no folder marker: %v", f.New, err)
		}
	}
	b, _ := provision.Load(filepath.Join(o.IdentityDir, provision.StateFile))
	if b.Syncthing.Cert != old.Syncthing.Cert {
		t.Error("the bundle keeps the old identity")
	}
	if got, _ := os.ReadFile(filepath.Join(o.Home, "key.pem")); string(got) != old.Syncthing.Key {
		t.Error("key.pem not installed")
	}
	if _, err := os.Stat(filepath.Join(o.Home, "index-v0.14.0.db")); err == nil {
		t.Error("the database is still there")
	}
	if pub, _ := os.ReadFile(public); !strings.Contains(string(pub), oldID) {
		t.Errorf("unit.json: %s", pub)
	}
	// Prepare afterwards keeps the imported identity.
	if changed, err := Prepare(o); err != nil || changed {
		t.Errorf("prepare after import: %v %v", changed, err)
	}
}

// TestRealSyncthingImport imports a real Syncthing's configuration, and checks Syncthing runs with it.
func TestRealSyncthingImport(t *testing.T) {
	bin := os.Getenv("SQUIRREL_SYNCTHING")
	if bin == "" {
		t.Skip("set SQUIRREL_SYNCTHING to a syncthing binary")
	}
	root := t.TempDir()
	// The old hub: a Syncthing with a folder shared with a phone.
	oldHome := filepath.Join(root, "old")
	if out, err := exec.Command(bin, "generate", "--home="+oldHome, "--no-port-probing").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	cert, _ := os.ReadFile(filepath.Join(oldHome, "cert.pem"))
	key, _ := os.ReadFile(filepath.Join(oldHome, "key.pem"))
	oldID, err := (stidentity.Identity{CertPEM: cert, KeyPEM: key}).DeviceID()
	if err != nil {
		t.Fatal(err)
	}
	phone := "MFZWI3D-BONSGYC-YLTMRWG-C43ENR5-QXGZDMM-FZWI3DP-BONSGYY-LTMRWAD"
	oldCfg, _ := os.ReadFile(filepath.Join(oldHome, "config.xml"))
	cfg := strings.Replace(string(oldCfg), "</configuration>", `<folder id="docs-x1" label="Docs" path="/mnt/disk/Docs" type="sendreceive">
  <device id="`+oldID+`"></device><device id="`+phone+`"></device></folder>
  <device id="`+phone+`" name="Phone" compression="metadata"><address>dynamic</address></device>
</configuration>`, 1)

	o := PrepareOptions{Home: filepath.Join(root, "st"), IdentityDir: filepath.Join(root, "id"), DataRoot: filepath.Join(root, "data"), Binary: bin}
	writeBundle(t, o.IdentityDir)
	os.Mkdir(o.DataRoot, 0o755)
	res, err := Import(o, cert, key, []byte(cfg), "")
	if err != nil {
		t.Fatal(err)
	}
	apiKey, addr := "test-api-key-0123456789abcdefghij", "127.0.0.1:18385"
	cmd := exec.Command(bin, "serve", "--home="+o.Home, "--no-browser", "--no-restart", "--no-upgrade", "--gui-address="+addr, "--gui-apikey="+apiKey)
	cmd.Env = []string{"HOME=" + root, "STNOUPGRADE=1"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	c := &Client{URL: "http://" + addr, APIKey: apiKey}
	ctx := context.Background()
	var id string
	for i := 0; i < 60; i++ {
		if id, err = c.DeviceID(ctx); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if id != oldID {
		t.Fatalf("device ID %q (%v), want the old hub's %s", id, err, oldID)
	}
	req, _ := http.NewRequest("GET", "http://"+addr+"/rest/config", nil)
	req.Header.Set("X-API-Key", apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct {
		Folders []struct{ ID, Path string }
		Devices []struct{ DeviceID, Name string }
	}
	json.NewDecoder(resp.Body).Decode(&got)
	if len(got.Folders) != 1 || got.Folders[0].ID != "docs-x1" || got.Folders[0].Path != res.Folders[0].New || len(got.Devices) != 2 {
		t.Errorf("Syncthing's configuration: %+v", got)
	}
}
