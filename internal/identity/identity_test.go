package identity

import "testing"

func TestNewUnitID(t *testing.T) {
	seen := map[UnitID]bool{}
	for i := 0; i < 100; i++ {
		id, err := NewUnitID()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseUnitID(string(id)); err != nil {
			t.Fatal(err)
		}
		if seen[id] {
			t.Fatalf("duplicate %s", id)
		}
		seen[id] = true
	}
}

func TestParseUnitID(t *testing.T) {
	for _, bad := range []string{"", "squirrel-", "squirrel-1234567", "squirrel-1234567G", "Squirrel-12345678", "squirrel-12345678x"} {
		if _, err := ParseUnitID(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := ParseUnitID("squirrel-0a1b2c3d"); err != nil {
		t.Error(err)
	}
}
